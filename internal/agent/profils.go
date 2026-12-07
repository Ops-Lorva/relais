package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fichierProfils garde les profils reçus du hub ou édités sur le boîtier,
// le profil confirmé et le dernier état.
const fichierProfils = "profils.json"

// ConfirmationDirecte : profil appliqué tout de suite, sans essai ni
// retour au précédent, même si le réseau ne répond pas encore (pas de
// bail DHCP, câble débranché) : NetworkManager le reprend au lien suivant.
const ConfirmationDirecte = "directe"

// Erreurs des profils.
var (
	ErrProfilInconnu = errors.New("profil inconnu")
	ErrEssaiEnCours  = errors.New("un profil est déjà en essai")
	ErrAucunEssai    = errors.New("aucun profil en essai")
)

// etatProfils est le contenu de profils.json.
type etatProfils struct {
	agentproto.Profils
	// Actif est le dernier profil confirmé, "" si aucun.
	Actif string                `json:"actif"`
	Etat  agentproto.ProfilEtat `json:"etat"`
	// PrevuFait : le profil prévu a déjà été essayé.
	PrevuFait bool `json:"prevu_fait"`
}

// Profils tient les profils réseau du boîtier (profils.json), le profil
// actif et l'essai en cours (profil_essai.json).
type Profils struct {
	dossier string
	nm      nm.NM
	envoyer func(agentproto.Message) error

	maintenant func() time.Time // remplacée en test

	mu    sync.Mutex
	etat  etatProfils
	essai *essai
	debut time.Time // démarrage, pour le profil prévu
	// connexions compte les connexions au hub ; connexionsEssai, leur
	// nombre à l'activation de l'essai en cours.
	connexions      int
	connexionsEssai int
	ctx             context.Context
	reveil          chan struct{}
	sortants        []agentproto.Message // envoyés hors du verrou
}

// NouveauxProfils rend les profils enregistrés sous dossier. envoyer
// remonte profils.ok, profil.etat et profil.local au hub, ou les garde en
// file hors ligne.
func NouveauxProfils(dossier string, n nm.NM, envoyer func(agentproto.Message) error) *Profils {
	p := &Profils{dossier: dossier, nm: n, envoyer: envoyer, maintenant: time.Now,
		ctx: context.Background(), reveil: make(chan struct{}, 1)}
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierProfils))
	if err == nil {
		err = json.Unmarshal(b, &p.etat)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("profils (%s) : %v", fichierProfils, err)
	}
	if p.essai, err = lireEssai(dossier); err != nil {
		log.Printf("profils (%s) : %v", fichierEssai, err)
		// Illisible : traité comme un essai interrompu, sans retour
		// possible faute de savoir quoi remonter.
		p.essai = nil
	}
	return p
}

// Demarrer reprend un essai interrompu (compté comme un échec), active le
// profil prévu s'il le faut et tient le retour automatique, jusqu'à la fin
// de ctx.
func (p *Profils) Demarrer(ctx context.Context) {
	p.mu.Lock()
	p.ctx = ctx
	p.mu.Unlock()
	p.reprendre(ctx)
	tic := time.NewTicker(pasGardien)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic.C:
		case <-p.reveil:
		}
		p.verifier(ctx)
	}
}

// Gerer traite profils, profil.activer et profil.confirmer. Un profil
// activé à confirmer par le hub rend agentclient.ErrReconnecter.
func (p *Profils) Gerer(m agentproto.Message) error {
	switch m.Type {
	case agentproto.TProfils:
		var l agentproto.Profils
		if err := m.Lire(&l); err != nil {
			return err
		}
		return p.faire(func() error {
			p.etat.Profils = l
			if err := p.sauver(); err != nil {
				return err
			}
			for _, pr := range l.Liste {
				p.journaliser("profil "+pr.Nom, p.poser(p.contexte(), pr))
			}
			return p.sortir(agentproto.TProfilsOK, agentproto.ProfilsOK{Version: l.Version})
		})
	case agentproto.TProfilActiver:
		var a agentproto.ProfilActiver
		if err := m.Lire(&a); err != nil {
			return err
		}
		if a.Confirmation != "hub" && a.Confirmation != "locale" {
			return fmt.Errorf("confirmation %q", a.Confirmation)
		}
		return p.faire(func() error {
			if err := p.activer(p.contexte(), a.Nom, a.Confirmation, a.Demande); err != nil {
				return err
			}
			// Le WebSocket peut survivre au changement de profil : la
			// confirmation par le hub vient de la reconnexion demandée ici.
			if a.Confirmation == "hub" && p.essai.enCours() {
				return agentclient.ErrReconnecter
			}
			return nil
		})
	case agentproto.TProfilConfirmer:
		var c agentproto.ProfilConfirmer
		if err := m.Lire(&c); err != nil {
			return err
		}
		return p.faire(func() error {
			if !p.essai.enCours() || p.essai.Nom != c.Nom || p.essai.Demande != c.Demande {
				return ErrAucunEssai
			}
			p.reussir(p.contexte())
			return nil
		})
	}
	return fmt.Errorf("message %q", m.Type)
}

// SurConnecte signale une nouvelle connexion au hub, avant tout message
// qu'elle apporte : un profil activé depuis le hub avant cette connexion
// est confirmé.
func (p *Profils) SurConnecte() {
	p.mu.Lock()
	p.connexions++
	p.mu.Unlock()
	select {
	case p.reveil <- struct{}{}:
	default:
	}
}

// Liste rend les profils connus et l'état du profil courant.
func (p *Profils) Liste() (agentproto.Profils, agentproto.ProfilEtat) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.etat.Profils
	l.Liste = slices.Clone(l.Liste)
	return l, p.etat.Etat
}

// Enregistrer crée ou remplace un profil sur le boîtier et le remonte
// (profil.local) ; Version devient celle du profil remplacé, 0 s'il est
// nouveau. Un profil invalide n'est ni gardé ni posé.
func (p *Profils) Enregistrer(pr agentproto.Profil) error {
	if _, err := nm.Traduire(pr, nil); err != nil {
		return err
	}
	return p.faire(func() error {
		pr.Version = 0
		i := slices.IndexFunc(p.etat.Liste, func(q agentproto.Profil) bool { return q.Nom == pr.Nom })
		if i >= 0 {
			pr.Version = p.etat.Liste[i].Version
			p.etat.Liste[i] = pr
		} else {
			p.etat.Liste = append(p.etat.Liste, pr)
		}
		if err := p.sauver(); err != nil {
			return err
		}
		if err := p.poser(p.contexte(), pr); err != nil {
			return err
		}
		return p.sortir(agentproto.TProfilLocal, pr)
	})
}

// Activer active le profil nom avec retour à 90 s ; confirmation vaut
// "locale" ou "hub", "" pour un profil confirmé dès qu'il marche.
// ConfirmationDirecte l'applique sans essai ni retour : la personne est
// devant le boîtier, et une adresse qui change (DHCP) lui ôterait la page
// où confirmer.
func (p *Profils) Activer(nom, confirmation string) error {
	switch confirmation {
	case "", "locale", "hub", ConfirmationDirecte:
	default:
		return fmt.Errorf("confirmation %q", confirmation)
	}
	return p.faire(func() error { return p.activer(p.contexte(), nom, confirmation, 0) })
}

// Confirmer confirme le profil en essai.
func (p *Profils) Confirmer() error {
	return p.faire(func() error {
		if !p.essai.enCours() {
			return ErrAucunEssai
		}
		p.reussir(p.contexte())
		return nil
	})
}

// Etat rend l'état du profil pour etat.profil ; nil si aucun.
func (p *Profils) Etat() *agentproto.ProfilEtat {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.etat.Etat.Nom == "" {
		return nil
	}
	e := p.etat.Etat
	return &e
}

// Interfaces rend les interfaces physiques du boîtier, VLANs les VLAN des
// profils connus : listes pour choisir plutôt qu'écrire.
func (p *Profils) Interfaces() []string {
	p.mu.Lock()
	ctx := p.contexte()
	p.mu.Unlock()
	var l []string
	if liens, err := p.nm.Liens(ctx); err == nil {
		for _, li := range liens {
			if li.Type == "ethernet" {
				l = append(l, li.Interface)
			}
		}
	}
	p.mu.Lock()
	for _, pr := range p.etat.Liste {
		for _, i := range pr.Interfaces {
			if !slices.Contains(l, i.Nom) {
				l = append(l, i.Nom)
			}
		}
	}
	p.mu.Unlock()
	sort.Strings(l)
	return l
}

func (p *Profils) VLANs() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var l []int
	for _, pr := range p.etat.Liste {
		for _, v := range pr.VLANs {
			if !slices.Contains(l, v.ID) {
				l = append(l, v.ID)
			}
		}
	}
	sort.Ints(l)
	return l
}

// activer lance l'essai du profil nom ; verrou tenu. Le précédent est
// noté dans profil_essai.json avant tout changement.
func (p *Profils) activer(ctx context.Context, nom, confirmation string, demande int64) error {
	pr, ok := p.profil(nom)
	if !ok {
		return fmt.Errorf("%w : %s", ErrProfilInconnu, nom)
	}
	if p.essai.enCours() {
		return ErrEssaiEnCours
	}
	specs, err := nm.Traduire(pr, p.dnsSecours())
	if err != nil {
		return err
	}
	connexions, err := p.nm.Connexions(ctx)
	if err != nil {
		return err
	}
	etrangeres, err := p.nm.Etrangeres(ctx)
	if err != nil {
		return err
	}
	e := &essai{Nom: nom, Precedent: p.etat.Actif, Confirmation: confirmation, Demande: demande,
		Debut: p.maintenant().Unix()}
	var ifaces []string
	for _, s := range specs {
		e.Connexions = append(e.Connexions, s.Nom)
		ifaces = append(ifaces, s.Interface)
	}
	for _, c := range connexions {
		if c.Active && c.Nom != nm.NomWifi {
			e.Anciennes = append(e.Anciennes, c.Nom)
		}
	}
	// Une connexion étrangère n'est remise qu'à l'interface que le profil
	// lui prend : la relancer ailleurs couperait l'accès d'administration.
	for _, c := range etrangeres {
		if slices.Contains(ifaces, c.Interface) {
			e.Etrangeres = append(e.Etrangeres, etrangere{Nom: c.Nom, UUID: c.UUID, Interface: c.Interface})
		}
	}
	if len(e.Anciennes) == 0 && len(e.Etrangeres) == 0 {
		e.Repli = pr.Interfaces[0].Nom
	}
	if err := ecrireEssai(p.dossier, e); err != nil {
		return err
	}
	p.essai = e
	p.connexionsEssai = p.connexions
	p.changerEtat(agentproto.ProfilEtat{Nom: nom, Etat: "essai", Depuis: e.Debut, Precedent: e.Precedent})

	echec := p.poserSpecs(ctx, specs, false)
	if echec != nil {
		p.revenir(ctx, raisonActivation+" : "+echec.Error())
		return nil
	}
	for _, s := range specs {
		if echec = p.nm.Activer(ctx, s.Nom); echec != nil {
			break
		}
	}
	if echec != nil && confirmation != ConfirmationDirecte {
		p.revenir(ctx, raisonActivation+" : "+echec.Error())
		return nil
	}
	p.journaliser("activation "+nom, echec)
	for _, c := range e.Anciennes {
		if !slices.Contains(e.Connexions, c) {
			p.journaliser(c, p.nm.Desactiver(ctx, c))
		}
	}
	if confirmation == ConfirmationDirecte {
		p.reussir(ctx)
		return nil
	}
	select {
	case p.reveil <- struct{}{}:
	default:
	}
	return nil
}

// poser écrit les connexions du profil pr ; celles du profil confirmé
// montent au démarrage. Verrou tenu.
func (p *Profils) poser(ctx context.Context, pr agentproto.Profil) error {
	specs, err := nm.Traduire(pr, p.dnsSecours())
	if err != nil {
		return err
	}
	auto := pr.Nom == p.etat.Actif && !(p.essai.enCours() && p.essai.Nom == pr.Nom)
	return p.poserSpecs(ctx, specs, auto)
}

func (p *Profils) poserSpecs(ctx context.Context, specs []nm.Spec, auto bool) error {
	for _, s := range specs {
		s.Auto = auto
		if err := p.nm.Poser(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (p *Profils) profil(nom string) (agentproto.Profil, bool) {
	i := slices.IndexFunc(p.etat.Liste, func(q agentproto.Profil) bool { return q.Nom == nom })
	if i < 0 {
		return agentproto.Profil{}, false
	}
	return p.etat.Liste[i], true
}

// dnsSecours rend les DNS de secours des réglages du hub.
func (p *Profils) dnsSecours() []string {
	r, err := LireReglages(p.dossier)
	if err != nil {
		return nil
	}
	return r.DNSSecours
}

// changerEtat note l'état du profil et le remonte (profil.etat).
func (p *Profils) changerEtat(e agentproto.ProfilEtat) {
	p.etat.Etat = e
	p.journaliser("profils", p.sauver())
	p.journaliser("profil.etat", p.sortir(agentproto.TProfilEtat, e))
}

func (p *Profils) sauver() error {
	b, err := json.MarshalIndent(p.etat, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(p.dossier, fichierProfils), append(b, '\n'))
}

// sortir met un message en attente d'envoi, à la sortie du verrou.
func (p *Profils) sortir(t string, v any) error {
	m, err := agentproto.Nouveau(t, v)
	if err != nil {
		return err
	}
	p.sortants = append(p.sortants, m)
	return nil
}

// faire exécute f sous le verrou, puis envoie les messages qu'il a
// produits.
func (p *Profils) faire(f func() error) error {
	p.mu.Lock()
	err := f()
	sortants := p.sortants
	p.sortants = nil
	p.mu.Unlock()
	for _, m := range sortants {
		p.journaliser(m.Type, p.envoyer(m))
	}
	return err
}

// contexte rend celui de Demarrer ; verrou tenu.
func (p *Profils) contexte() context.Context {
	if p.ctx == nil {
		return context.Background()
	}
	return p.ctx
}

func (p *Profils) journaliser(quoi string, err error) {
	if err != nil && !errors.Is(err, errors.ErrUnsupported) {
		log.Printf("profils, %s : %v", quoi, err)
	}
}
