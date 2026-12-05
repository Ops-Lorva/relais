package agent

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// delaiAide : sans résultat de l'aide root passé ce délai, elle est tenue
// pour absente (relais-systeme.path non installé ou arrêté).
const delaiAide = 30 * time.Second

// ErreurAideAbsente est l'erreur remontée quand l'aide ne répond pas.
const ErreurAideAbsente = "aide système absente"

// AppliquerReglages traduit les réglages en demande à l'aide root
// (systeme.EcrireDemande) : ceux du hub, ou ceux d'inst si r.Version vaut
// 0 et qu'aucun réglage du hub n'est enregistré. Rend l'état connu
// aussitôt ; le résultat de l'aide arrive ensuite, lu par
// LireEtatReglages.
func AppliquerReglages(dossier string, r agentproto.Reglages, inst Installation) (agentproto.EtatReglages, error) {
	if r.Version == 0 {
		if enregistres, err := LireReglages(dossier); err == nil && enregistres.Version > 0 {
			r = enregistres
		}
	}
	d := demandeSysteme(r, inst)
	if err := systeme.EcrireDemande(dossier, d); err != nil {
		return agentproto.EtatReglages{Version: d.Version, Erreur: err.Error()}, err
	}
	return agentproto.EtatReglages{Version: d.Version}, nil
}

// demandeSysteme : réglages du hub (version > 0) ou d'installation.
func demandeSysteme(r agentproto.Reglages, inst Installation) systeme.Demande {
	var d systeme.Demande
	if r.Version > 0 {
		d = systeme.Demande{Version: r.Version, SSHMotDePasse: r.SSHMotDePasse, Fuseau: r.Fuseau}
		if ntp := strings.Fields(r.NTP); len(ntp) > 0 {
			d.NTP = ntp
		}
		// « tous » ouvre aussi la page au mode client : même pare-feu.
		d.WebReseauClient = "non"
		if r.WebReseauClient == "technicien" || r.WebReseauClient == "tous" {
			d.WebReseauClient = "technicien"
		}
		if d.Fuseau == "" {
			d.Fuseau = fuseauParDefaut
		}
	} else {
		inst = inst.sure()
		d = systeme.Demande{WebReseauClient: inst.WebReseauClient, SSHMotDePasse: inst.SSHMotDePasse, Fuseau: inst.Fuseau}
	}
	d.ReseauxPrives = reseauxPrives()
	return d
}

// adressesLocales rend les adresses du réseau client ; remplacée en test.
var adressesLocales = func() []netip.Prefix {
	ifs, err := InterfacesSysteme()
	if err != nil {
		return nil
	}
	return adressesClient(ifs)
}

// adressesClient rend les adresses de ifs hors boucle locale, Wi‑Fi de
// gestion et tunnels.
func adressesClient(ifs []Interface) []netip.Prefix {
	var pp []netip.Prefix
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 || i.Nom == "wlan0" || InterfaceTunnel(i.Nom) {
			continue
		}
		for _, a := range i.Adresses {
			if n, ok := a.(*net.IPNet); ok {
				if p, err := netip.ParsePrefix(n.String()); err == nil {
					pp = append(pp, p)
				}
			}
		}
	}
	return pp
}

// Plages jamais routées sur Internet : l'aide root refuse tout autre réseau.
var plagesNonPubliques = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10")}

// reseauxPrives : les réseaux non publics du profil actif, tirés des
// adresses du réseau client.
func reseauxPrives() []string {
	var rr []string
	for _, p := range adressesLocales() {
		a := p.Addr().Unmap()
		prive := a.IsPrivate()
		for _, r := range plagesNonPubliques {
			prive = prive || (r.Contains(a) && r.Bits() <= p.Bits())
		}
		if s := p.Masked().String(); prive && !slices.Contains(rr, s) {
			rr = append(rr, s)
		}
	}
	return rr
}

// LireEtatReglages rend l'état d'application des derniers réglages
// (etat.reglages) ; nil tant que rien n'a été demandé. Un résultat de
// l'aide postérieur à la demande la concerne ; sans lui, passé delaiAide,
// l'aide est absente.
func LireEtatReglages(dossier string) *agentproto.EtatReglages {
	chemin := filepath.Join(dossier, systeme.FichierDemande)
	info, err := os.Lstat(chemin)
	if err != nil {
		return nil
	}
	b, err := agentclient.LireFichier(chemin)
	if err != nil {
		return nil
	}
	var d systeme.Demande
	if json.Unmarshal(b, &d) != nil {
		return nil
	}
	e := &agentproto.EtatReglages{Version: d.Version}
	if r, ok, err := systeme.LireResultat(dossier); err == nil && ok && r.Quand >= info.ModTime().Unix() {
		e.Applique = r.OK && r.Version == d.Version
		e.Erreur = r.Erreur
		if r.OK && r.Erreur == systeme.ErreurNTPAbsent {
			e.Erreur, e.Avertissement = "", agentproto.AvertissementNTPAbsent
		}
		return e
	}
	if time.Since(info.ModTime()) > delaiAide {
		e.Erreur = ErreurAideAbsente
	}
	return e
}
