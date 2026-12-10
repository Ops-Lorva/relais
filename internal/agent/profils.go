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

// fichierProfils keeps the profiles received from the hub or edited on
// the box, the confirmed profile and the last state.
const fichierProfils = "profils.json"

// ConfirmationDirecte: profile applied right away, without a trial or a
// rollback to the previous one, even if the network does not answer yet
// (no DHCP lease, cable unplugged): NetworkManager picks it up at the
// next link.
const ConfirmationDirecte = "directe"

// Profile errors.
var (
	ErrProfilInconnu = errors.New("profil inconnu")
	ErrEssaiEnCours  = errors.New("un profil est déjà en essai")
	ErrAucunEssai    = errors.New("aucun profil en essai")
)

// etatProfils is the content of profils.json.
type etatProfils struct {
	agentproto.Profils
	// Actif is the last confirmed profile, "" if none.
	Actif string                `json:"actif"`
	Etat  agentproto.ProfilEtat `json:"etat"`
	// PrevuFait: the planned profile has already been tried.
	PrevuFait bool `json:"prevu_fait"`
}

// Profils holds the box's network profiles (profils.json), the active
// profile and the trial in progress (profil_essai.json).
type Profils struct {
	dossier string
	nm      nm.NM
	envoyer func(agentproto.Message) error

	maintenant func() time.Time // replaced in tests

	mu    sync.Mutex
	etat  etatProfils
	essai *essai
	debut time.Time // startup, for the planned profile
	// connexions counts the connections to the hub; connexionsEssai, their
	// number at the activation of the trial in progress.
	connexions      int
	connexionsEssai int
	ctx             context.Context
	reveil          chan struct{}
	sortants        []agentproto.Message // sent outside the lock
}

// NouveauxProfils returns the profiles recorded under dossier. envoyer
// reports profils.ok, profil.etat and profil.local to the hub, or keeps
// them in the offline queue.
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
		// Unreadable: treated as an interrupted trial, without a possible
		// rollback for lack of knowing what to bring back.
		p.essai = nil
	}
	return p
}

// Demarrer resumes an interrupted trial (counted as a failure), activates
// the planned profile if needed and handles the automatic rollback, until
// the end of ctx.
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

// Gerer handles profils, profil.activer and profil.confirmer. A profile
// activated to be confirmed by the hub returns agentclient.ErrReconnecter.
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
			// The WebSocket may survive the profile change: the confirmation by the
			// hub comes from the reconnection requested here.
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

// SurConnecte signals a new connection to the hub, before any message it
// brings: a profile activated from the hub before this connection is
// confirmed.
func (p *Profils) SurConnecte() {
	p.mu.Lock()
	p.connexions++
	p.mu.Unlock()
	select {
	case p.reveil <- struct{}{}:
	default:
	}
}

// Liste returns the known profiles and the state of the current profile.
func (p *Profils) Liste() (agentproto.Profils, agentproto.ProfilEtat) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.etat.Profils
	l.Liste = slices.Clone(l.Liste)
	return l, p.etat.Etat
}

// Enregistrer creates or replaces a profile on the box and reports it
// (profil.local); Version becomes that of the replaced profile, 0 if it
// is new. An invalid profile is neither kept nor applied.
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

// Activer activates profile nom with rollback at 90 s; confirmation is
// "locale" or "hub", "" for a profile confirmed as soon as it works.
// ConfirmationDirecte applies it without a trial or rollback: the person
// is in front of the box, and an address that changes (DHCP) would take
// away the page on which to confirm.
func (p *Profils) Activer(nom, confirmation string) error {
	switch confirmation {
	case "", "locale", "hub", ConfirmationDirecte:
	default:
		return fmt.Errorf("confirmation %q", confirmation)
	}
	return p.faire(func() error { return p.activer(p.contexte(), nom, confirmation, 0) })
}

// Confirmer confirms the profile being tried.
func (p *Profils) Confirmer() error {
	return p.faire(func() error {
		if !p.essai.enCours() {
			return ErrAucunEssai
		}
		p.reussir(p.contexte())
		return nil
	})
}

// Etat returns the profile state for etat.profil; nil if none.
func (p *Profils) Etat() *agentproto.ProfilEtat {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.etat.Etat.Nom == "" {
		return nil
	}
	e := p.etat.Etat
	return &e
}

// Interfaces returns the box's physical interfaces, VLANs the VLANs of
// the known profiles: lists to choose from rather than type.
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

// activer starts the trial of profile nom; lock held. The previous one is
// recorded in profil_essai.json before any change.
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
	// A foreign connection is only restored on the interface that the profile
	// takes from it: restarting it elsewhere would cut the administration
	// access.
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

// poser writes the connections of profile pr; those of the confirmed
// profile come up at boot. Lock held.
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

// dnsSecours returns the fallback DNS servers from the hub's settings.
func (p *Profils) dnsSecours() []string {
	r, err := LireReglages(p.dossier)
	if err != nil {
		return nil
	}
	return r.DNSSecours
}

// changerEtat records the profile state and reports it (profil.etat).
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

// sortir queues a message to be sent, when leaving the lock.
func (p *Profils) sortir(t string, v any) error {
	m, err := agentproto.Nouveau(t, v)
	if err != nil {
		return err
	}
	p.sortants = append(p.sortants, m)
	return nil
}

// faire runs f under the lock, then sends the messages it produced.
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

// contexte returns Demarrer's; lock held.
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
