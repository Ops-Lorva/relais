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

// DelaiRetour: a profile activated without a link or a reachable gateway
// within this delay gives way to the previous one.
const DelaiRetour = 90 * time.Second

// Pace of the watchdog.
const (
	// pasGardien separates two checks of a trial.
	pasGardien = 3 * time.Second
	// delaiPrevu: at startup, time left to the hub to answer before
	// activating the planned profile.
	delaiPrevu = 60 * time.Second
)

// fichierEssai keeps the trial in progress; written before any change, it
// survives a power cut.
const fichierEssai = "profil_essai.json"

// Reasons for a rollback (profil.etat).
const (
	raisonPasDeLien   = "pas de lien"
	raisonPasserelle  = "passerelle injoignable"
	raisonNonConfirme = "non confirmé"
	raisonRedemarrage = "redémarrage pendant l'essai"
	raisonActivation  = "activation impossible"
)

// essai is a profile being tried. Non-zero Fin: trial finished (the file
// is kept, never deleted).
type essai struct {
	Nom          string `json:"nom"`
	Precedent    string `json:"precedent"`    // profile confirmed before, "" if none
	Confirmation string `json:"confirmation"` // "" | "locale" | "hub"
	Demande      int64  `json:"demande"`      // the hub's profil.activer, 0 otherwise
	Debut        int64  `json:"debut"`
	Fin          int64  `json:"fin"`
	// Connections of the profile tried, and those active before it, to bring
	// back up in case of rollback.
	Connexions []string `json:"connexions"`
	Anciennes  []string `json:"anciennes"`
	// Etrangeres: non-relais-* connections active before the trial on the
	// profile's interfaces (installer, static addresses), restored as is by
	// their UUID.
	Etrangeres []etrangere `json:"etrangeres"`
	// Repli: interface of the fallback DHCP connection when nothing was
	// active before.
	Repli string `json:"repli"`
}

// etrangere is a non-relais-* connection, never modified.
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

// verifier is a step of the watchdog: it settles the trial in progress
// (success, confirmation by the hub, rollback at 90 s) and starts the
// planned profile.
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

// tester says why profile nom does not work: link of the gateway's
// interface then gateway (ping or ARP); without a gateway, a link on an
// interface of the profile. "" if it works.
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

// reussir confirms the trial: the new profile comes up at boot, the old
// one no longer.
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

// revenir brings back up the connections from before the trial, relais-*
// and foreign, or the fallback DHCP connection if there were none, and
// undoes those of the trial.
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

// verifierPrevu activates the planned profile once, at the first boot
// without hub or confirmed profile, after delaiPrevu.
func (p *Profils) verifierPrevu(ctx context.Context) {
	if p.debut.IsZero() || p.etat.PrevuFait || p.etat.Prevu == "" || p.etat.Actif != "" || p.essai.enCours() ||
		p.connexions > 0 || p.maintenant().Before(p.debut.Add(delaiPrevu)) {
		return
	}
	p.etat.PrevuFait = true
	p.journaliser("profil prévu "+p.etat.Prevu, p.activer(ctx, p.etat.Prevu, "", 0))
	p.journaliser("profils", p.sauver())
}

// reprendre treats, at startup, an interrupted trial as a failure.
func (p *Profils) reprendre(ctx context.Context) {
	p.faire(func() error {
		p.debut = p.maintenant()
		if p.essai.enCours() {
			p.revenir(ctx, raisonRedemarrage)
		}
		return nil
	})
}
