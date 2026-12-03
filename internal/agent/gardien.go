package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// DelaiRetour : un profil activé sans lien ni passerelle joignable dans ce
// délai cède la place au précédent.
const DelaiRetour = 90 * time.Second

// Rythme du gardien.
const (
	// pasGardien sépare deux vérifications d'un essai.
	pasGardien = 3 * time.Second
	// delaiPrevu : au démarrage, temps laissé au hub pour répondre avant
	// d'activer le profil prévu.
	delaiPrevu = 60 * time.Second
)

// fichierEssai garde l'essai en cours ; écrit avant tout changement, il
// survit à une coupure de courant.
const fichierEssai = "profil_essai.json"

// Raisons d'un retour (profil.etat).
const (
	raisonPasDeLien   = "pas de lien"
	raisonPasserelle  = "passerelle injoignable"
	raisonNonConfirme = "non confirmé"
	raisonRedemarrage = "redémarrage pendant l'essai"
	raisonActivation  = "activation impossible"
)

// essai est un profil en cours d'essai. Fin non nulle : essai terminé (le
// fichier est gardé, jamais supprimé).
type essai struct {
	Nom          string `json:"nom"`
	Precedent    string `json:"precedent"`    // profil confirmé avant, "" si aucun
	Confirmation string `json:"confirmation"` // "" | "locale" | "hub"
	Demande      int64  `json:"demande"`      // profil.activer du hub, 0 sinon
	Debut        int64  `json:"debut"`
	Fin          int64  `json:"fin"`
	// Connexions du profil essayé, et celles actives avant lui, à
	// remonter en cas de retour.
	Connexions []string `json:"connexions"`
	Anciennes  []string `json:"anciennes"`
	// Etrangeres : connexions hors relais-* actives avant l'essai sur les
	// interfaces du profil (installateur, adresses fixes), remises telles
	// quelles par leur UUID.
	Etrangeres []etrangere `json:"etrangeres"`
	// Repli : interface de la connexion DHCP de repli quand rien n'était
	// actif avant.
	Repli string `json:"repli"`
}

// etrangere est une connexion hors relais-*, jamais modifiée.
type etrangere struct {
	Nom       string `json:"nom"`
	UUID      string `json:"uuid"`
	Interface string `json:"interface"`
}

func (e *essai) enCours() bool { return e != nil && e.Fin == 0 }

func lireEssai(dossier string) (*essai, error) {
	b, err := agentclient.LireFichier(filepath.Join(dossier, fichierEssai))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e essai
	return &e, json.Unmarshal(b, &e)
}

func ecrireEssai(dossier string, e *essai) error {
	b, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(dossier, fichierEssai), append(b, '\n'))
}

// verifier est un pas du gardien : il tranche l'essai en cours (succès,
// confirmation par le hub, retour à 90 s) et lance le profil prévu.
func (p *Profils) verifier(ctx context.Context) {
	p.faire(func() error {
		p.verifierEssai(ctx)
		p.verifierPrevu(ctx)
		return nil
	})
}

func (p *Profils) verifierEssai(ctx context.Context) {
	e := p.essai
	if !e.enCours() {
		return
	}
	maintenant := p.maintenant()
	debut := time.Unix(e.Debut, 0)
	raison := raisonNonConfirme
	switch e.Confirmation {
	case "":
		if raison = p.tester(ctx, e.Nom); raison == "" {
			p.reussir(ctx)
			return
		}
	case "hub":
		if p.connexions > p.connexionsEssai {
			p.reussir(ctx)
			return
		}
	}
	if !maintenant.Before(debut.Add(DelaiRetour)) {
		p.revenir(ctx, raison)
	}
}

// tester dit pourquoi le profil nom ne marche pas : lien de l'interface de
// la passerelle puis passerelle (ping ou ARP) ; sans passerelle, un lien
// sur une interface du profil. "" s'il marche.
func (p *Profils) tester(ctx context.Context, nom string) string {
	pr, ok := p.profil(nom)
	if !ok {
		return raisonActivation
	}
	liens, err := p.nm.Liens(ctx)
	if err != nil {
		return raisonPasDeLien
	}
	porteuse := func(iface string) bool {
		return slices.ContainsFunc(liens, func(l nm.Lien) bool { return l.Interface == iface && l.Porteuse })
	}
	if g := pr.Passerelle; g != nil {
		physique, _, _ := strings.Cut(g.Interface, ".")
		if !porteuse(physique) {
			return raisonPasDeLien
		}
		if ok, _ := p.nm.Joindre(ctx, g.Interface, g.Adresse); !ok {
			return raisonPasserelle
		}
		return ""
	}
	if slices.ContainsFunc(pr.Interfaces, func(i agentproto.InterfaceProfil) bool { return porteuse(i.Nom) }) {
		return ""
	}
	return raisonPasDeLien
}

// reussir confirme l'essai : le nouveau profil monte au démarrage,
// l'ancien plus.
func (p *Profils) reussir(ctx context.Context) {
	e := p.essai
	e.Fin = p.maintenant().Unix()
	if err := ecrireEssai(p.dossier, e); err != nil {
		p.journaliser("essai", err)
	}
	for _, c := range e.Connexions {
		p.journaliser(c, p.nm.Automatique(ctx, c, true))
	}
	for _, c := range e.Anciennes {
		if !slices.Contains(e.Connexions, c) {
			p.journaliser(c, p.nm.Automatique(ctx, c, false))
		}
	}
	p.etat.Actif = e.Nom
	p.changerEtat(agentproto.ProfilEtat{Nom: e.Nom, Etat: "actif", Depuis: e.Fin, Precedent: e.Precedent})
}

// revenir remonte les connexions d'avant l'essai, relais-* et étrangères,
// ou la connexion DHCP de repli s'il n'y en avait pas, et défait celles de
// l'essai.
func (p *Profils) revenir(ctx context.Context, raison string) {
	e := p.essai
	e.Fin = p.maintenant().Unix()
	if err := ecrireEssai(p.dossier, e); err != nil {
		p.journaliser("essai", err)
	}
	anciennes := e.Anciennes
	var echec error
	if len(anciennes) == 0 && len(e.Etrangeres) == 0 && e.Repli != "" {
		repli := nm.DHCP(e.Repli)
		repli.Auto = true
		if echec = p.nm.Poser(ctx, repli); echec == nil {
			anciennes = []string{repli.Nom}
		}
	}
	for _, c := range anciennes {
		if err := p.nm.Activer(ctx, c); err != nil && echec == nil {
			echec = err
		}
	}
	for _, c := range e.Etrangeres {
		if err := p.nm.Reprendre(ctx, c.UUID); err != nil && echec == nil {
			echec = fmt.Errorf("%s : %w", c.Nom, err)
		}
	}
	for _, c := range e.Connexions {
		if !slices.Contains(anciennes, c) {
			p.journaliser(c, p.nm.Desactiver(ctx, c))
		}
	}
	etat := agentproto.ProfilEtat{Nom: e.Nom, Etat: "retour", Raison: raison, Depuis: e.Fin, Precedent: e.Precedent}
	if echec != nil {
		etat.Etat, etat.Raison = "echec", raison+" ; retour : "+echec.Error()
	}
	p.changerEtat(etat)
}

// verifierPrevu active le profil prévu une fois, au premier démarrage
// sans hub ni profil confirmé, passé delaiPrevu.
func (p *Profils) verifierPrevu(ctx context.Context) {
	if p.debut.IsZero() || p.etat.PrevuFait || p.etat.Prevu == "" || p.etat.Actif != "" || p.essai.enCours() ||
		p.connexions > 0 || p.maintenant().Before(p.debut.Add(delaiPrevu)) {
		return
	}
	p.etat.PrevuFait = true
	p.journaliser("profil prévu "+p.etat.Prevu, p.activer(ctx, p.etat.Prevu, "", 0))
	p.journaliser("profils", p.sauver())
}

// reprendre traite, au démarrage, un essai interrompu comme un échec.
func (p *Profils) reprendre(ctx context.Context) {
	p.faire(func() error {
		p.debut = p.maintenant()
		if p.essai.enCours() {
			p.revenir(ctx, raisonRedemarrage)
		}
		return nil
	})
}
