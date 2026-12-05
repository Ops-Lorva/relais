package agent

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestLireReglages(t *testing.T) {
	dossier := t.TempDir()
	if r, err := LireReglages(dossier); err != nil || r.Version != 0 {
		t.Fatalf("sans réglages : %+v %v", r, err)
	}
	if err := StockerReglages(dossier, agentproto.Reglages{Version: 7, Fuseau: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if r, err := LireReglages(dossier); err != nil || r.Version != 7 || r.Fuseau != "UTC" {
		t.Fatalf("%+v %v", r, err)
	}
}

func lireDemande(t *testing.T, dossier string) systeme.Demande {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dossier, systeme.FichierDemande))
	if err != nil {
		t.Fatal(err)
	}
	var d systeme.Demande
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func ecrireResultat(t *testing.T, dossier string, r systeme.Resultat) {
	t.Helper()
	b, _ := json.Marshal(r)
	if err := os.WriteFile(filepath.Join(dossier, systeme.FichierResultat), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// sansInterfaces : pas d'adresse locale, sauf celles que le test donne.
func sansInterfaces(t *testing.T, pp ...netip.Prefix) {
	avant := adressesLocales
	adressesLocales = func() []netip.Prefix { return pp }
	t.Cleanup(func() { adressesLocales = avant })
}

var instType = Installation{WifiSSID: "Relais-AB12", WifiMdp: "x", Fuseau: "Europe/Paris", SSHMotDePasse: true, WebReseauClient: "technicien"}

func TestAvantRattachement(t *testing.T) {
	sansInterfaces(t)
	dossier := t.TempDir()
	e, err := AppliquerReglages(dossier, agentproto.Reglages{}, instType)
	if err != nil || e != (agentproto.EtatReglages{Version: 0}) {
		t.Fatalf("%+v %v", e, err)
	}
	d := lireDemande(t, dossier)
	attendu := systeme.Demande{Version: 0, WebReseauClient: "technicien", SSHMotDePasse: true, Fuseau: "Europe/Paris"}
	if !reflect.DeepEqual(d, attendu) {
		t.Fatalf("%+v", d)
	}
	inst := instType
	inst.WebReseauClient = "non"
	AppliquerReglages(dossier, agentproto.Reglages{}, inst)
	if d := lireDemande(t, dossier); d.WebReseauClient != "non" {
		t.Fatalf("%+v", d)
	}
}

// TestReglagesDuHubPrioritaires : des réglages du hub reçus (passés, ou
// seulement enregistrés) l'emportent sur ceux d'install.sh.
func TestReglagesDuHubPrioritaires(t *testing.T) {
	sansInterfaces(t)
	hub := agentproto.Reglages{Version: 7, SSHMotDePasse: false, WebReseauClient: "tous", Fuseau: "UTC",
		NTP: "ntp.example.test", WifiNom: "Relais", WifiMotDePasse: "y"}
	attendu := systeme.Demande{Version: 7, WebReseauClient: "technicien", Fuseau: "UTC", NTP: []string{"ntp.example.test"}}

	dossier := t.TempDir()
	if e, err := AppliquerReglages(dossier, hub, instType); err != nil || e.Version != 7 {
		t.Fatalf("%+v %v", e, err)
	}
	if d := lireDemande(t, dossier); !reflect.DeepEqual(d, attendu) {
		t.Fatalf("%+v", d)
	}

	dossier = t.TempDir()
	StockerReglages(dossier, hub)
	AppliquerReglages(dossier, agentproto.Reglages{}, instType)
	if d := lireDemande(t, dossier); !reflect.DeepEqual(d, attendu) {
		t.Fatalf("réglages enregistrés ignorés : %+v", d)
	}

	hub.WebReseauClient = "non"
	hub.NTP = ""
	hub.SSHMotDePasse = true
	AppliquerReglages(dossier, hub, instType)
	if d := lireDemande(t, dossier); d.WebReseauClient != "non" || d.NTP != nil || !d.SSHMotDePasse {
		t.Fatalf("%+v", d)
	}
}

// TestReseauxPrives : les réseaux des adresses locales non publiques
// (Wi‑Fi de gestion et tunnel exclus par adressesLocales).
func TestReseauxPrives(t *testing.T) {
	sansInterfaces(t, netip.MustParsePrefix("10.1.2.3/24"), netip.MustParsePrefix("100.64.5.6/24"),
		netip.MustParsePrefix("198.51.100.7/24"), netip.MustParsePrefix("fe80::1/64"), netip.MustParsePrefix("10.1.2.9/24"))
	dossier := t.TempDir()
	AppliquerReglages(dossier, agentproto.Reglages{}, instType)
	d := lireDemande(t, dossier)
	if !reflect.DeepEqual(d.ReseauxPrives, []string{"10.1.2.0/24", "100.64.5.0/24", "fe80::/64"}) {
		t.Fatalf("%q", d.ReseauxPrives)
	}
}

// TestAdressesClient : ni boucle locale, ni Wi‑Fi de gestion, ni tunnel
// (relais0, wg*, tun*, tap*) dans les réseaux privés de la demande.
func TestAdressesClient(t *testing.T) {
	ip := func(s string) []net.Addr {
		p := netip.MustParsePrefix(s)
		return []net.Addr{&net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())}}
	}
	ifs := []Interface{
		{Nom: "lo", Flags: net.FlagUp | net.FlagLoopback, Adresses: ip("127.0.0.1/8")},
		{Nom: "eth0", Flags: net.FlagUp, Adresses: ip("10.1.10.3/24")},
		{Nom: "eth0.20", Flags: net.FlagUp, Adresses: ip("10.20.1.3/16")},
		{Nom: "wlan0", Flags: net.FlagUp, Adresses: ip("10.42.0.1/24")},
		{Nom: "relais0", Flags: net.FlagUp, Adresses: ip("10.77.0.2/24")},
		{Nom: "wg0", Flags: net.FlagUp, Adresses: ip("10.99.0.5/32")},
		{Nom: "tun0", Flags: net.FlagUp, Adresses: ip("10.8.0.2/24")},
		{Nom: "tap0", Flags: net.FlagUp, Adresses: ip("10.9.0.2/24")},
	}
	attendu := []netip.Prefix{netip.MustParsePrefix("10.1.10.3/24"), netip.MustParsePrefix("10.20.1.3/16")}
	if got := adressesClient(ifs); !reflect.DeepEqual(got, attendu) {
		t.Fatalf("%v", got)
	}
}

func TestResultatAttendu(t *testing.T) {
	sansInterfaces(t)
	dossier := t.TempDir()
	if e := LireEtatReglages(dossier); e != nil {
		t.Fatalf("rien demandé : %+v", e)
	}
	AppliquerReglages(dossier, agentproto.Reglages{Version: 7, Fuseau: "UTC", WebReseauClient: "non"}, instType)
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7}) {
		t.Fatalf("en attente : %+v", e)
	}
	// Résultat d'une demande précédente : toujours en attente.
	ecrireResultat(t, dossier, systeme.Resultat{Version: 6, OK: true, Quand: time.Now().Add(-time.Hour).Unix()})
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7}) {
		t.Fatalf("ancien résultat pris : %+v", e)
	}
	ecrireResultat(t, dossier, systeme.Resultat{Version: 7, OK: true, Quand: time.Now().Unix()})
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7, Applique: true}) {
		t.Fatalf("appliqué : %+v", e)
	}
	// NTP absent : appliqué, avertissement à part, pas d'erreur.
	ecrireResultat(t, dossier, systeme.Resultat{Version: 7, OK: true, Erreur: systeme.ErreurNTPAbsent, Quand: time.Now().Unix()})
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7, Applique: true, Avertissement: agentproto.AvertissementNTPAbsent}) {
		t.Fatalf("NTP absent : %+v", e)
	}
	ecrireResultat(t, dossier, systeme.Resultat{Version: 7, Erreur: "fuseau inconnu", Quand: time.Now().Unix()})
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7, Erreur: "fuseau inconnu"}) {
		t.Fatalf("refusé : %+v", e)
	}
	// Demande illisible pour l'aide (version 0 au résultat) : son erreur.
	ecrireResultat(t, dossier, systeme.Resultat{Version: 0, Erreur: "demande illisible", Quand: time.Now().Unix()})
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7, Erreur: "demande illisible"}) {
		t.Fatalf("illisible : %+v", e)
	}
}

func TestAideAbsente(t *testing.T) {
	sansInterfaces(t)
	dossier := t.TempDir()
	AppliquerReglages(dossier, agentproto.Reglages{Version: 7, Fuseau: "UTC"}, instType)
	vieux := time.Now().Add(-31 * time.Second)
	os.Chtimes(filepath.Join(dossier, systeme.FichierDemande), vieux, vieux)
	if e := LireEtatReglages(dossier); e == nil || *e != (agentproto.EtatReglages{Version: 7, Erreur: "aide système absente"}) {
		t.Fatalf("%+v", e)
	}
}
