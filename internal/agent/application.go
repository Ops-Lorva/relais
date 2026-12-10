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

// delaiAide: with no result from the root helper after this delay, it is
// considered absent (relais-systeme.path not installed or stopped).
const delaiAide = 30 * time.Second

// ErreurAideAbsente is the error reported when the helper does not answer.
const ErreurAideAbsente = "aide système absente"

// AppliquerReglages translates the settings into a request to the root
// helper (systeme.EcrireDemande): the hub's, or inst's if r.Version is 0
// and no hub settings are recorded. Returns the state known right away;
// the helper's result comes afterwards, read by LireEtatReglages.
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

// demandeSysteme: hub settings (version > 0) or installation settings.
func demandeSysteme(r agentproto.Reglages, inst Installation) systeme.Demande {
	var d systeme.Demande
	if r.Version > 0 {
		d = systeme.Demande{Version: r.Version, SSHMotDePasse: r.SSHMotDePasse, Fuseau: r.Fuseau}
		if ntp := strings.Fields(r.NTP); len(ntp) > 0 {
			d.NTP = ntp
		}
		// "tous" also opens the page in client mode: same firewall.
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

// adressesLocales returns the client network's addresses; replaced in tests.
var adressesLocales = func() []netip.Prefix {
	ifs, err := InterfacesSysteme()
	if err != nil {
		return nil
	}
	return adressesClient(ifs)
}

// adressesClient returns the addresses of ifs except loopback, management
// Wi‑Fi and tunnels.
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

// Ranges never routed on the Internet: the root helper refuses any other
// network.
var plagesNonPubliques = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10")}

// reseauxPrives: the non-public networks of the active profile, taken from
// the client network's addresses.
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

// LireEtatReglages returns the application state of the last settings
// (etat.reglages); nil as long as nothing has been requested. A helper
// result later than the request concerns it; without one, after
// delaiAide, the helper is absent.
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
