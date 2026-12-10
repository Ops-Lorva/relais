package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fauxNM imitates NetworkManager: one active connection per interface.
type fauxNM struct {
	mu         sync.Mutex
	specs      map[string]nm.Spec
	actives    map[string]bool
	porteuse   map[string]bool // interface → cable
	joignables map[string]bool // address → answers
	clients    int
	sansWifi   bool // no wlan0 Wi‑Fi interface
	echecPoser error
	// echecActiver: connections whose activation fails (no DHCP lease, cable
	// unplugged), by name.
	echecActiver map[string]error
	avantPoser   func(nm.Spec) // called before each setup
	journal      []string
	// etrangeres: non-relais-* connections (installer), by UUID; active like
	// the others, one per interface.
	etrangeres map[string]nm.Connexion
	// radioEteinte: EteindreRadio called, and no access point activated since
	// (Activer turns the radio back on, like nmcli).
	radioEteinte bool
}

func nouveauFauxNM() *fauxNM {
	return &fauxNM{specs: map[string]nm.Spec{}, actives: map[string]bool{}, etrangeres: map[string]nm.Connexion{},
		porteuse: map[string]bool{"eth0": true, "eth1": true}, joignables: map[string]bool{}}
}

func (f *fauxNM) Connexions(context.Context) ([]nm.Connexion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nm.Connexion
	for nom, s := range f.specs {
		l = append(l, nm.Connexion{Nom: nom, Type: s.Type, Interface: s.Interface, Active: f.actives[nom]})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Nom < l[j].Nom })
	return l, nil
}

func (f *fauxNM) Poser(_ context.Context, s nm.Spec) error {
	if f.avantPoser != nil {
		f.avantPoser(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.echecPoser != nil {
		return f.echecPoser
	}
	f.specs[s.Nom] = s
	f.journal = append(f.journal, "poser "+s.Nom)
	return nil
}

func (f *fauxNM) Activer(_ context.Context, nom string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.specs[nom]
	if !ok {
		return errors.New("connexion inconnue " + nom)
	}
	if err := f.echecActiver[nom]; err != nil {
		return err
	}
	f.liberer(s.Interface)
	f.actives[nom] = true
	if s.Type == "wifi-ap" {
		f.radioEteinte = false
	}
	f.journal = append(f.journal, "activer "+nom)
	return nil
}

// liberer deactivates what holds iface; lock held.
func (f *fauxNM) liberer(iface string) {
	for autre, a := range f.specs {
		if a.Interface == iface {
			delete(f.actives, autre)
		}
	}
	for uuid, c := range f.etrangeres {
		if c.Interface == iface {
			delete(f.actives, uuid)
		}
	}
}

// etrangere sets up an active non-relais-* connection.
func (f *fauxNM) etrangere(nom, uuid, iface string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.liberer(iface)
	f.etrangeres[uuid] = nm.Connexion{Nom: nom, UUID: uuid, Type: "802-3-ethernet", Interface: iface}
	f.actives[uuid] = true
}

func (f *fauxNM) Etrangeres(context.Context) ([]nm.Connexion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nm.Connexion
	for uuid, c := range f.etrangeres {
		if f.actives[uuid] {
			c.Active = true
			l = append(l, c)
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].UUID < l[j].UUID })
	return l, nil
}

func (f *fauxNM) Reprendre(_ context.Context, uuid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.etrangeres[uuid]
	if !ok {
		return errors.New("connexion inconnue " + uuid)
	}
	f.liberer(c.Interface)
	f.actives[uuid] = true
	f.journal = append(f.journal, "reprendre "+uuid)
	return nil
}

func (f *fauxNM) Desactiver(_ context.Context, nom string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.actives, nom)
	f.journal = append(f.journal, "desactiver "+nom)
	return nil
}

func (f *fauxNM) Automatique(_ context.Context, nom string, auto bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.specs[nom]; !ok {
		return errors.New("connexion inconnue " + nom)
	}
	s := f.specs[nom]
	s.Auto = auto
	f.specs[nom] = s
	f.journal = append(f.journal, fmt.Sprintf("automatique %s %v", nom, auto))
	return nil
}

func (f *fauxNM) Liens(context.Context) ([]nm.Lien, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nm.Lien
	if !f.sansWifi {
		l = append(l, nm.Lien{Interface: "wlan0", Type: "wifi", Porteuse: true})
	}
	for _, i := range []string{"eth0", "eth1"} {
		l = append(l, nm.Lien{Interface: i, Type: "ethernet", Porteuse: f.porteuse[i]})
	}
	return l, nil
}

func (f *fauxNM) Joindre(_ context.Context, iface, adresse string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.joignables[adresse], nil
}

func (f *fauxNM) Clients(context.Context, string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clients, nil
}

func (f *fauxNM) EteindreRadio(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.radioEteinte = true
	f.journal = append(f.journal, "radio off")
	return nil
}

// activesTriees returns the active connections, sorted.
func (f *fauxNM) activesTriees() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []string
	for nom := range f.actives {
		l = append(l, nom)
	}
	sort.Strings(l)
	return l
}

func (f *fauxNM) auto(nom string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.specs[nom].Auto
}

// fake clock, advanced by the test.
type horloge struct {
	mu sync.Mutex
	t  time.Time
}

func (h *horloge) maintenant() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.t }
func (h *horloge) avancer(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.t = h.t.Add(d)
}

// bancProfils is a set of profiles on a fake NetworkManager.
type bancProfils struct {
	t       *testing.T
	dossier string
	nm      *fauxNM
	h       *horloge
	p       *Profils

	mu      sync.Mutex
	envoyes []agentproto.Message
}

func nouveauBancProfils(t *testing.T) *bancProfils {
	b := &bancProfils{t: t, dossier: t.TempDir(), nm: nouveauFauxNM(), h: &horloge{t: time.Unix(1796227200, 0)}}
	b.redemarrer()
	return b
}

// redemarrer recreates the profiles from the folder, like a restarted agent.
func (b *bancProfils) redemarrer() {
	b.p = NouveauxProfils(b.dossier, b.nm, func(m agentproto.Message) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.envoyes = append(b.envoyes, m)
		return nil
	})
	b.p.maintenant = b.h.maintenant
}

// etats returns the profil.etat sent, in the form nom:etat.
func (b *bancProfils) etats() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var l []string
	for _, m := range b.envoyes {
		if m.Type == agentproto.TProfilEtat {
			var e agentproto.ProfilEtat
			m.Lire(&e)
			l = append(l, e.Nom+":"+e.Etat)
		}
	}
	return l
}

func (b *bancProfils) recevoir(l agentproto.Profils) {
	b.t.Helper()
	m, _ := agentproto.Nouveau(agentproto.TProfils, l)
	if err := b.p.Gerer(m); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bancProfils) etat() agentproto.ProfilEtat {
	b.t.Helper()
	e := b.p.Etat()
	if e == nil {
		b.t.Fatal("aucun état de profil")
	}
	return *e
}

func (b *bancProfils) verifier() { b.p.verifier(context.Background()) }

// profilFixe: eth0 with a static address, gateway gw.
func profilFixe(nom, adresse, gw string) agentproto.Profil {
	return agentproto.Profil{Nom: nom, Version: 1,
		Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{adresse}}},
		VLANs:      []agentproto.VLANProfil{{ID: 20, Parent: "eth0", Mode: "dhcp"}},
		Passerelle: &agentproto.Passerelle{Adresse: gw, Interface: "eth0"}}
}

// bancActif returns a bancProfils where "bureau" is active and confirmed,
// "site" ready to try (gateway unreachable as long as the test says
// nothing).
func bancActif(t *testing.T) *bancProfils {
	b := nouveauBancProfils(t)
	b.nm.joignables["192.0.2.1"] = true
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{
		profilFixe("bureau", "192.0.2.10/24", "192.0.2.1"),
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	if err := b.p.Activer("bureau", ""); err != nil {
		t.Fatal(err)
	}
	b.verifier()
	if e := b.etat(); e.Nom != "bureau" || e.Etat != "actif" {
		t.Fatalf("bureau : %+v", e)
	}
	return b
}

var actifsBureau = []string{"relais-bureau-eth0", "relais-bureau-vlan20"}
var actifsSite = []string{"relais-site-eth0", "relais-site-vlan20"}

// TestActivationDirecte: from the local page, the profile is applied
// right away, without a trial: no confirmation awaited, no rollback at 90
// s, even when the gateway does not answer or the activation fails (no
// DHCP lease); it then comes up at boot and NetworkManager picks it up.
func TestActivationDirecte(t *testing.T) {
	b := bancActif(t)
	if err := b.p.Activer("site", ConfirmationDirecte); err != nil {
		t.Fatal(err)
	}
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" || e.Precedent != "bureau" {
		t.Fatalf("aussitôt : %+v", e)
	}
	b.h.avancer(DelaiRetour + time.Minute)
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("après le délai de retour : %+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsSite) {
		t.Fatalf("actives %v", got)
	}
	if !b.nm.auto("relais-site-eth0") || b.nm.auto("relais-bureau-eth0") {
		t.Fatal("démarrage : le profil appliqué doit monter seul, l'ancien non")
	}
	// Activation that fails: the profile stays the one requested.
	b.nm.echecActiver = map[string]error{"relais-bureau-eth0": errors.New("pas de bail")}
	if err := b.p.Activer("bureau", ConfirmationDirecte); err != nil {
		t.Fatal(err)
	}
	if e := b.etat(); e.Nom != "bureau" || e.Etat != "actif" {
		t.Fatalf("activation en échec : %+v", e)
	}
	if !b.nm.auto("relais-bureau-eth0") || b.nm.auto("relais-site-eth0") {
		t.Fatal("activation en échec : le profil demandé doit monter au démarrage")
	}
	if b.nm.actives["relais-site-eth0"] {
		t.Fatal("ancien profil encore actif")
	}
}

func TestRetourA90s(t *testing.T) {
	b := bancActif(t)
	if !b.nm.auto("relais-bureau-eth0") || !b.nm.auto("relais-bureau-vlan20") {
		t.Fatal("bureau confirmé sans montage automatique")
	}
	// The previous one is recorded before any change.
	b.nm.avantPoser = func(s nm.Spec) {
		var e essai
		lu, err := os.ReadFile(filepath.Join(b.dossier, fichierEssai))
		if err != nil || json.Unmarshal(lu, &e) != nil || e.Nom != "site" || e.Precedent != "bureau" {
			t.Errorf("pose de %s avant profil_essai.json : %s %v", s.Nom, lu, err)
		}
	}
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	b.nm.avantPoser = nil
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsSite) {
		t.Fatalf("actives %v", got)
	}
	if b.nm.auto("relais-site-eth0") {
		t.Fatal("profil en essai monté au démarrage")
	}
	if e := b.etat(); e.Etat != "essai" || e.Precedent != "bureau" {
		t.Fatalf("%+v", e)
	}
	b.h.avancer(DelaiRetour - time.Second)
	b.verifier()
	if e := b.etat(); e.Etat != "essai" {
		t.Fatalf("retour avant 90 s : %+v", e)
	}
	b.h.avancer(time.Second)
	b.verifier()
	e := b.etat()
	if e.Nom != "site" || e.Etat != "retour" || e.Raison != "passerelle injoignable" || e.Precedent != "bureau" {
		t.Fatalf("%+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsBureau) {
		t.Fatalf("actives après retour %v", got)
	}
	if got := b.etats(); !slices.Equal(got, []string{"bureau:essai", "bureau:actif", "site:essai", "site:retour"}) {
		t.Fatalf("profil.etat envoyés %v", got)
	}
	// Without a cable, the reason says so.
	b.nm.porteuse["eth0"] = false
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if e := b.etat(); e.Etat != "retour" || e.Raison != "pas de lien" {
		t.Fatalf("%+v", e)
	}
}

// TestRetourVersConnexionEtrangere: eth0 carried a connection set up by
// the installer (static addresses). The trial cuts it; the rollback
// restores it as is, by its UUID, without DHCP fallback, even after a
// restart during the trial.
func TestRetourVersConnexionEtrangere(t *testing.T) {
	b := nouveauBancProfils(t)
	b.nm.etrangere("galleria-static", "uuid-eth0", "eth0")
	b.nm.etrangere("admin-eth1", "uuid-eth1", "eth1")
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, append(slices.Clone(actifsSite), "uuid-eth1")) {
		t.Fatalf("actives pendant l'essai %v", got)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if e := b.etat(); e.Etat != "retour" {
		t.Fatalf("%+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, []string{"uuid-eth0", "uuid-eth1"}) {
		t.Fatalf("actives après retour %v", got)
	}
	if _, ok := b.nm.specs["relais-dhcp-eth0"]; ok {
		t.Fatal("repli DHCP posé alors qu'eth0 avait une connexion")
	}
	// eth1, outside the profile, is not restarted.
	if slices.Contains(b.nm.journal, "reprendre uuid-eth1") {
		t.Fatalf("connexion d'eth1 relancée : %v", b.nm.journal)
	}

	// Power cut during the trial: the UUID is kept in profil_essai.json.
	if err := b.p.Activer("site", "locale"); err != nil {
		t.Fatal(err)
	}
	b.redemarrer()
	b.p.reprendre(context.Background())
	if got := b.nm.activesTriees(); !slices.Equal(got, []string{"uuid-eth0", "uuid-eth1"}) {
		t.Fatalf("actives après redémarrage %v", got)
	}
	if _, ok := b.nm.specs["relais-dhcp-eth0"]; ok {
		t.Fatal("repli DHCP posé après redémarrage")
	}
}

// TestRetourSansConnexionPrecedente: nothing held eth0 before the trial
// (a foreign connection on eth1 does not count): the rollback goes
// through the DHCP fallback.
// TestConfirmationSurConnexionEtrangere: the confirmed profile comes up
// at boot (relais-* priority, see nm.PrioriteAuto); the foreign
// connection of eth0 is never touched, nor cut in automatic mode.
func TestConfirmationSurConnexionEtrangere(t *testing.T) {
	b := nouveauBancProfils(t)
	b.nm.etrangere("galleria-static", "uuid-eth0", "eth0")
	b.nm.joignables["198.51.100.1"] = true
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(5 * time.Second)
	b.verifier()
	if e := b.etat(); e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	if !b.nm.auto("relais-site-eth0") {
		t.Fatal("profil confirmé non monté au démarrage")
	}
	for _, l := range b.nm.journal {
		if strings.Contains(l, "galleria-static") || strings.Contains(l, "uuid-eth0") {
			t.Fatalf("connexion étrangère touchée : %v", b.nm.journal)
		}
		if strings.HasPrefix(l, "automatique ") && !strings.HasPrefix(l, "automatique "+nm.Prefixe) {
			t.Fatalf("montage automatique hors relais-* : %v", b.nm.journal)
		}
	}
}

func TestRetourSansConnexionPrecedente(t *testing.T) {
	b := nouveauBancProfils(t)
	b.nm.etrangere("admin-eth1", "uuid-eth1", "eth1")
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if got := b.nm.activesTriees(); !slices.Equal(got, []string{"relais-dhcp-eth0", "uuid-eth1"}) {
		t.Fatalf("actives après retour %v", got)
	}
	if slices.Contains(b.nm.journal, "reprendre uuid-eth1") {
		t.Fatalf("connexion d'eth1 relancée : %v", b.nm.journal)
	}
}

func TestSuccesSansConfirmation(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	if err := b.p.Activer("site", ""); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(5 * time.Second)
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" || e.Precedent != "bureau" {
		t.Fatalf("%+v", e)
	}
	if !b.nm.auto("relais-site-eth0") || b.nm.auto("relais-bureau-eth0") || b.nm.auto("relais-bureau-vlan20") {
		t.Fatal("montage automatique non basculé")
	}
	// Nothing moves afterwards.
	b.h.avancer(DelaiRetour)
	b.verifier()
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsSite) {
		t.Fatalf("actives %v", got)
	}
}

func TestRetourApresRedemarrage(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	if err := b.p.Activer("site", "locale"); err != nil {
		t.Fatal(err)
	}
	// Power cut: the agent restarts, the interrupted trial counts as a
	// failure, even if the new profile was working.
	b.redemarrer()
	b.p.reprendre(context.Background())
	e := b.etat()
	if e.Nom != "site" || e.Etat != "retour" || e.Precedent != "bureau" || e.Raison != "redémarrage pendant l'essai" {
		t.Fatalf("%+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsBureau) {
		t.Fatalf("actives %v", got)
	}
	// A new restart does nothing again.
	b.redemarrer()
	n := len(b.etats())
	b.p.reprendre(context.Background())
	if len(b.etats()) != n {
		t.Fatalf("retour rejoué : %v", b.etats())
	}
}

func TestConfirmationParLeTunnel(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	// The connection to the hub, opened before the activation, does not
	// confirm.
	b.p.SurConnecte()
	b.h.avancer(time.Second)
	activer, _ := agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub", Demande: b.h.maintenant().Unix()})
	if err := b.p.Gerer(activer); !errors.Is(err, agentclient.ErrReconnecter) {
		t.Fatal(err)
	}
	b.h.avancer(10 * time.Second)
	b.verifier()
	if e := b.etat(); e.Etat != "essai" {
		t.Fatalf("confirmé sans nouvelle connexion : %+v", e)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if e := b.etat(); e.Etat != "retour" || e.Raison != "non confirmé" {
		t.Fatalf("%+v", e)
	}

	// A connection opened after the activation confirms.
	b.h.avancer(time.Second)
	activer, _ = agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub", Demande: b.h.maintenant().Unix()})
	if err := b.p.Gerer(activer); !errors.Is(err, agentclient.ErrReconnecter) {
		t.Fatal(err)
	}
	b.h.avancer(20 * time.Second)
	b.p.SurConnecte()
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
}

// TestConnexionDeLaMemeSecondeNeConfirmePas: the connection to the hub
// signalled just before the activation, in the same second, precedes it.
func TestConnexionDeLaMemeSecondeNeConfirmePas(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	b.h.avancer(300 * time.Millisecond)
	b.p.SurConnecte()
	activer, _ := agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub", Demande: 1})
	b.p.Gerer(activer)
	b.verifier()
	if e := b.etat(); e.Etat != "essai" {
		t.Fatalf("confirmé par la connexion d'avant l'activation : %+v", e)
	}
	b.p.SurConnecte()
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
}

// TestActivationParLeHubReconnecte: the WebSocket may survive the profile
// change; after an activation to be confirmed by the hub, the client
// reconnects and it is this reconnection that confirms.
func TestActivationParLeHubReconnecte(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	b.p.SurConnecte()
	activer, _ := agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub", Demande: 1})
	if err := b.p.Gerer(activer); !errors.Is(err, agentclient.ErrReconnecter) {
		t.Fatalf("reconnexion non demandée : %v", err)
	}
	b.p.SurConnecte() // the reconnection
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	// Local confirmation: the hub has nothing to do with it, no reconnection.
	activer, _ = agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "bureau", Confirmation: "locale", Demande: 2})
	if err := b.p.Gerer(activer); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	// Activation impossible: immediate rollback, no reconnection.
	b.nm.echecPoser = errors.New("nmcli en panne")
	activer, _ = agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "bureau", Confirmation: "hub", Demande: 3})
	if err := b.p.Gerer(activer); err != nil {
		t.Fatal(err)
	}
	if e := b.etat(); e.Etat != "echec" && e.Etat != "retour" {
		t.Fatalf("%+v", e)
	}
}

func TestConfirmationLocale(t *testing.T) {
	b := bancActif(t)
	b.nm.joignables["198.51.100.1"] = true
	if err := b.p.Activer("site", "locale"); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(10 * time.Second)
	b.p.SurConnecte() // the hub does not confirm a local request
	b.verifier()
	if e := b.etat(); e.Etat != "essai" {
		t.Fatalf("%+v", e)
	}
	// profil.confirmer of another request: ignored.
	m, _ := agentproto.Nouveau(agentproto.TProfilConfirmer, agentproto.ProfilConfirmer{Nom: "site", Demande: 42})
	if err := b.p.Gerer(m); err == nil {
		t.Fatal("confirmation d'une autre demande acceptée")
	}
	if err := b.p.Confirmer(); err != nil {
		t.Fatal(err)
	}
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	if !b.nm.auto("relais-site-eth0") || b.nm.auto("relais-bureau-eth0") {
		t.Fatal("montage automatique non basculé")
	}
	if err := b.p.Confirmer(); !errors.Is(err, ErrAucunEssai) {
		t.Fatalf("seconde confirmation : %v", err)
	}
	// Without the button, rollback at 90 s.
	if err := b.p.Activer("bureau", "locale"); err != nil {
		t.Fatal(err)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if e := b.etat(); e.Nom != "bureau" || e.Etat != "retour" || e.Precedent != "site" {
		t.Fatalf("%+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, actifsSite) {
		t.Fatalf("actives %v", got)
	}
}

func TestProfilConfirmerParLeHub(t *testing.T) {
	b := bancActif(t)
	activer, _ := agentproto.Nouveau(agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "locale", Demande: 1796227300})
	if err := b.p.Gerer(activer); err != nil {
		t.Fatal(err)
	}
	m, _ := agentproto.Nouveau(agentproto.TProfilConfirmer, agentproto.ProfilConfirmer{Nom: "site", Demande: 1796227300})
	if err := b.p.Gerer(m); err != nil {
		t.Fatal(err)
	}
	if e := b.etat(); e.Nom != "site" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
}

func TestEssaiEnCoursRefuseUneAutreActivation(t *testing.T) {
	b := bancActif(t)
	if err := b.p.Activer("site", "locale"); err != nil {
		t.Fatal(err)
	}
	if err := b.p.Activer("bureau", ""); !errors.Is(err, ErrEssaiEnCours) {
		t.Fatalf("%v", err)
	}
	if err := b.p.Activer("inconnu", ""); !errors.Is(err, ErrProfilInconnu) {
		t.Fatalf("%v", err)
	}
}

func TestProfilPrevuPuisDHCP(t *testing.T) {
	b := nouveauBancProfils(t)
	b.recevoir(agentproto.Profils{Version: 2, Prevu: "site", Liste: []agentproto.Profil{
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	b.redemarrer() // first boot on the site
	b.p.reprendre(context.Background())
	b.h.avancer(delaiPrevu - time.Second)
	b.verifier()
	if e := b.p.Etat(); e != nil {
		t.Fatalf("prévu activé trop tôt : %+v", e)
	}
	b.h.avancer(time.Second)
	b.verifier()
	if e := b.etat(); e.Nom != "site" || e.Etat != "essai" {
		t.Fatalf("%+v", e)
	}
	b.h.avancer(DelaiRetour)
	b.verifier()
	if e := b.etat(); e.Etat != "retour" {
		t.Fatalf("%+v", e)
	}
	if got := b.nm.activesTriees(); !slices.Equal(got, []string{"relais-dhcp-eth0"}) {
		t.Fatalf("repli DHCP absent : %v", got)
	}
	if !b.nm.auto("relais-dhcp-eth0") {
		t.Fatal("repli DHCP non monté au démarrage")
	}
	// The planned profile is only tried once.
	b.redemarrer()
	b.p.reprendre(context.Background())
	b.h.avancer(delaiPrevu)
	b.verifier()
	if e := b.etat(); e.Etat != "retour" {
		t.Fatalf("prévu réessayé : %+v", e)
	}
}

func TestProfilPrevuPasSiLeHubRepond(t *testing.T) {
	b := nouveauBancProfils(t)
	b.recevoir(agentproto.Profils{Version: 2, Prevu: "site", Liste: []agentproto.Profil{
		profilFixe("site", "198.51.100.10/24", "198.51.100.1"),
	}})
	b.redemarrer()
	b.p.reprendre(context.Background())
	b.p.SurConnecte()
	b.h.avancer(delaiPrevu)
	b.verifier()
	if e := b.p.Etat(); e != nil {
		t.Fatalf("prévu activé avec le hub joint : %+v", e)
	}
}
