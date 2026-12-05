package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// banc prépare une racine où dev/ttyUSB0 pointe vers l'esclave d'un PTY.
func banc(t *testing.T) (*Fournisseur, *os.File, string) {
	t.Helper()
	maitre, esclave := ouvrirPTY(t)
	racine := t.TempDir()
	arbo(t, racine, map[string]string{"dev/ttyUSB0": esclave})
	etatDir := t.TempDir()
	etat := &agentclient.EtatLocal{BoitierID: 4, Nom: "Relais-04"}
	f := NouveauFournisseur(Config{Racine: racine, DossierEtat: etatDir, Vitesse: 9600}, etat)
	return f, maitre, etatDir
}

func portDe(t *testing.T, e agentproto.Etat, id string) agentproto.Port {
	t.Helper()
	for _, p := range e.Ports {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("port %s absent de %+v", id, e.Ports)
	return agentproto.Port{}
}

func TestFournisseurEtat(t *testing.T) {
	f, _, etatDir := banc(t)
	e := f.Etat()
	p := portDe(t, e, "console1")
	if !p.Adaptateur || p.Repond || p.Vitesse != 9600 || p.Nom != "ttyUSB0" {
		t.Fatalf("port %+v", p)
	}
	if e.Equipements == nil || len(e.Equipements) != 0 {
		t.Fatalf("équipements %v", e.Equipements)
	}
	b := f.Bonjour("relais-04")
	if b.VersionProto != agentproto.VersionProto || b.NomHote != "relais-04" || b.VersionAgent != Version || len(b.Etat.Ports) != 1 {
		t.Fatalf("bonjour %+v", b)
	}
	// L'ID attribué est conservé dans agent.json.
	lu, ok, err := agentclient.LireEtat(filepath.Join(etatDir, "agent.json"))
	if err != nil || !ok || lu.Ports["/dev/ttyUSB0"] != "console1" || lu.BoitierID != 4 {
		t.Fatalf("agent.json : %+v ok=%v err=%v", lu, ok, err)
	}
}

func TestPortOccupe(t *testing.T) {
	f, _, _ := banc(t)
	ctx := context.Background()
	fl, err := f.Ouvrir(ctx, agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Ouvrir(ctx, agentproto.OuvrirFlux{Canal: 2, Type: "console", Port: "console1"}); err == nil || err.Error() != "port occupé" {
		t.Fatalf("second flux : %v", err)
	}
	fl.Close()
	fl2, err := f.Ouvrir(ctx, agentproto.OuvrirFlux{Canal: 3, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatalf("après fermeture : %v", err)
	}
	fl2.Close()
}

func TestPortInconnu(t *testing.T) {
	f, _, _ := banc(t)
	_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console9"})
	if !errors.Is(err, ErrPortInconnu) || err.Error() != "port inconnu" {
		t.Fatalf("err %v", err)
	}
}

// TestTypeNonServi : un type de flux inconnu est refusé proprement :
// « type de flux non servi ».
func TestTypeNonServi(t *testing.T) {
	f, _, _ := banc(t)
	_, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 1, Type: "vnc"})
	if !errors.Is(err, ErrTypeNonServi) || err.Error() != "type de flux non servi" {
		t.Fatalf("err %v", err)
	}
}

func TestAdaptateurRetire(t *testing.T) {
	f, maitre, _ := banc(t)
	changements := make(chan struct{}, 1)
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	go f.Surveiller(ctx, changements)

	fl, err := f.Ouvrir(ctx, agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	// Vider le changement éventuel de la première sonde.
	select {
	case <-changements:
	case <-time.After(100 * time.Millisecond):
	}

	fin := make(chan error, 1)
	go func() {
		buf := make([]byte, 64)
		for {
			if _, err := fl.Read(buf); err != nil {
				fin <- err
				return
			}
		}
	}()
	maitre.Close()

	select {
	case err := <-fin:
		if err != io.EOF {
			t.Fatalf("Read rend %v, io.EOF attendu", err)
		}
	case <-time.After(echeance(t)):
		t.Fatal("Read ne rend pas après retrait")
	}
	r, ok := fl.(interface{ Raison() string })
	if !ok || r.Raison() != "adaptateur retiré" {
		t.Fatalf("raison absente ou fausse")
	}
	p := portDe(t, f.Etat(), "console1")
	if p.Adaptateur || p.Repond {
		t.Fatalf("port toujours présent : %+v", p)
	}
	select {
	case <-changements:
	case <-time.After(echeance(t)):
		t.Fatal("aucun changement signalé")
	}
}

func TestPortConnuAbsent(t *testing.T) {
	racine := t.TempDir()
	etat := &agentclient.EtatLocal{Ports: map[string]string{"usb-FTDI_FT232R_USB_UART_A50285BI-if00-port0": "console1"}}
	f := NouveauFournisseur(Config{Racine: racine, Vitesse: 9600}, etat)
	p := portDe(t, f.Etat(), "console1")
	if p.Adaptateur || p.Repond || p.Nom != "FTDI FT232R USB UART" {
		t.Fatalf("port %+v", p)
	}
}

func TestStockerReglages(t *testing.T) {
	dir := t.TempDir()
	r := agentproto.Reglages{Version: 7, WifiNom: "Relais", DNSSecours: []string{"1.1.1.1"}}
	if err := StockerReglages(dir, r); err != nil {
		t.Fatal(err)
	}
	chemin := filepath.Join(dir, "reglages.json")
	st, err := os.Stat(chemin)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(chemin)
	var lu agentproto.Reglages
	if err := json.Unmarshal(b, &lu); err != nil || lu.Version != 7 || lu.WifiNom != "Relais" {
		t.Fatalf("%+v %v", lu, err)
	}
}

func TestEtatFichiers(t *testing.T) {
	f, _, _ := banc(t)
	if e := f.Etat(); e.Fichiers != nil {
		t.Fatalf("fichiers sans cache : %+v", e.Fichiers)
	}
	fichiers, _ := fichiersVides(t)
	cacheDirect(t, fichiers, "c9200.bin", []byte("image"), time.Now().Add(time.Hour))
	f.cfg.Fichiers = fichiers
	e := f.Etat()
	if len(e.Fichiers) != 1 || e.Fichiers[0].Nom != "c9200.bin" || e.Fichiers[0].Taille != 5 {
		t.Fatalf("%+v", e.Fichiers)
	}
}

// TestCrochetsEtat : profil, Wi‑Fi et réglages viennent des crochets ;
// sans crochet, l'état reste celui du jalon 2.
func TestCrochetsEtat(t *testing.T) {
	f := NouveauFournisseur(Config{Racine: t.TempDir()}, &agentclient.EtatLocal{})
	if e := f.Etat(); e.Profil != nil || e.Wifi != nil || e.Reglages != nil {
		t.Fatalf("état sans crochet : %+v", e)
	}
	f = NouveauFournisseur(Config{
		Racine:       t.TempDir(),
		EtatProfil:   func() *agentproto.ProfilEtat { return &agentproto.ProfilEtat{Nom: "atelier", Etat: "essai"} },
		EtatWifi:     func() *agentproto.EtatWifi { return &agentproto.EtatWifi{SSID: "Relais-04", Source: "local"} },
		EtatReglages: func() *agentproto.EtatReglages { return &agentproto.EtatReglages{Version: 7, Applique: true} },
		ServeursDNS:  func() []string { return []string{"192.0.2.53"} },
	}, &agentclient.EtatLocal{})
	e := f.Etat()
	if e.Profil == nil || e.Profil.Nom != "atelier" || e.Wifi == nil || e.Wifi.SSID != "Relais-04" || e.Reglages == nil || e.Reglages.Version != 7 {
		t.Fatalf("état : %+v", e)
	}
	if len(e.Reseau.DNS) != 1 || e.Reseau.DNS[0] != "192.0.2.53" {
		t.Fatalf("DNS remontés : %v", e.Reseau.DNS)
	}
}

// repondre fait répondre la console du PTY à chaque retour chariot.
func repondre(t *testing.T, maitre *os.File) {
	t.Helper()
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := maitre.Read(buf)
			if err != nil {
				return
			}
			if bytes.Contains(buf[:n], []byte("\r")) {
				maitre.Write([]byte("\r\nSW#"))
			}
		}
	}()
}

// vitesseEsclave rend la vitesse réglée sur le port du PTY.
func vitesseEsclave(t *testing.T, f *Fournisseur) uint32 {
	t.Helper()
	f.mu.Lock()
	chemin := f.ports["console1"].det.Chemin
	f.mu.Unlock()
	fd, err := unix.Open(chemin, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	tio, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return tio.Cflag & unix.CBAUD
}

// TestVitesseDetectee : la sonde trouve la vitesse de la console, la garde
// (vitesses.json), la remonte en vitesse_auto, et la console s'ouvre à
// cette vitesse ; une vitesse gardée est essayée d'abord.
func TestVitesseDetectee(t *testing.T) {
	remplacerAttente(t)
	f, maitre, etatDir := banc(t)
	repondre(t, maitre)
	f.sonder(context.Background())
	p := portDe(t, f.Etat(), "console1")
	if !p.Repond || p.Vitesse != 9600 || !p.VitesseAuto {
		t.Fatalf("port %+v", p)
	}
	v, err := ChargerVitesses(etatDir)
	if err != nil || v.Vitesse("/dev/ttyUSB0") != 9600 {
		t.Fatalf("vitesses.json : %v %v", v, err)
	}

	// Vitesse gardée d'une session précédente.
	f2, maitre2, etatDir2 := banc(t)
	if err := os.WriteFile(filepath.Join(etatDir2, FichierVitesses), []byte(`{"/dev/ttyUSB0": 115200}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f2 = NouveauFournisseur(f2.cfg, f2.etat)
	if p := portDe(t, f2.Etat(), "console1"); p.Vitesse != 115200 || !p.VitesseAuto {
		t.Fatalf("vitesse gardée non remontée : %+v", p)
	}
	repondre(t, maitre2)
	f2.sonder(context.Background())
	if p := portDe(t, f2.Etat(), "console1"); !p.Repond || p.Vitesse != 115200 {
		t.Fatalf("port %+v", p)
	}
	fl, err := f2.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	if b := vitesseEsclave(t, f2); b != unix.B115200 {
		t.Fatalf("console ouverte à %#o, B115200 attendu", b)
	}
}

// TestVitesseInconnue : sans vitesse trouvée, la vitesse par défaut est
// remontée, sans vitesse_auto.
func TestVitesseInconnue(t *testing.T) {
	remplacerAttente(t)
	f, _, _ := banc(t)
	f.sonder(context.Background())
	if p := portDe(t, f.Etat(), "console1"); p.Repond || p.Vitesse != 9600 || p.VitesseAuto {
		t.Fatalf("port %+v", p)
	}
}

func remplacerAttente(t *testing.T) {
	avant := attenteVitesse
	attenteVitesse = 50 * time.Millisecond
	t.Cleanup(func() { attenteVitesse = avant })
}

// sonderDeuxFois sonde deux fois : un nom n'est remonté qu'une fois lu par
// deux sondes de suite.
func sonderDeuxFois(f *Fournisseur) {
	f.sonder(context.Background())
	f.sonder(context.Background())
}

// TestEtatPortHostname : le nom lu par la sonde part dans l'état
// (ports[].hostname) ; absent tant qu'aucun nom n'est lu.
func TestEtatPortHostname(t *testing.T) {
	remplacerAttente(t)
	f, maitre, _ := banc(t)
	m, err := agentproto.Nouveau(agentproto.TEtat, f.Etat())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(m.Data, []byte("hostname")) {
		t.Fatalf("hostname avant toute lecture : %s", m.Data)
	}
	repondreTexte(t, maitre, "\r\nsw-acces-01#")
	sonderDeuxFois(f)
	if m, err = agentproto.Nouveau(agentproto.TEtat, f.Etat()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(m.Data, []byte(`"hostname":"sw-acces-01"`)) {
		t.Fatalf("état sans le nom lu : %s", m.Data)
	}
}

// TestNomOublieQuandAdaptateurRetire : l'adaptateur débranché, le nom lu
// est oublié ; rebranché, il faut le relire.
func TestNomOublieQuandAdaptateurRetire(t *testing.T) {
	remplacerAttente(t)
	f, maitre, _ := banc(t)
	repondreTexte(t, maitre, "\r\nsw-acces-01>")
	sonderDeuxFois(f)
	if p := portDe(t, f.Etat(), "console1"); p.Hostname != "sw-acces-01" {
		t.Fatalf("port %+v", p)
	}
	lien := filepath.Join(f.cfg.Racine, "dev", "ttyUSB0")
	if err := os.Rename(lien, lien+".debranche"); err != nil {
		t.Fatal(err)
	}
	if !f.detecter() {
		t.Fatal("retrait non vu")
	}
	if p := portDe(t, f.Etat(), "console1"); p.Adaptateur || p.Hostname != "" {
		t.Fatalf("nom gardé après retrait : %+v", p)
	}
	if err := os.Rename(lien+".debranche", lien); err != nil {
		t.Fatal(err)
	}
	f.detecter()
	f.sonder(context.Background())
	if p := portDe(t, f.Etat(), "console1"); !p.Adaptateur || p.Hostname != "" {
		t.Fatalf("nom revenu sans deux lectures : %+v", p)
	}
}

// TestPasDeSondePendantSession : une console ouverte n'est pas sondée :
// rien n'est écrit sur la ligne, aucun nom n'est lu.
func TestPasDeSondePendantSession(t *testing.T) {
	remplacerAttente(t)
	f, maitre, _ := banc(t)
	fl, err := f.Ouvrir(context.Background(), agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatal(err)
	}
	defer fl.Close()
	ecrit := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := maitre.Read(buf)
			if err != nil {
				return
			}
			ecrit <- append([]byte(nil), buf[:n]...)
			maitre.Write([]byte("\r\nsw-acces-01>"))
		}
	}()
	sonderDeuxFois(f)
	select {
	case b := <-ecrit:
		t.Fatalf("sonde pendant la session : %q", b)
	case <-time.After(100 * time.Millisecond):
	}
	if p := portDe(t, f.Etat(), "console1"); p.Hostname != "" {
		t.Fatalf("nom lu pendant la session : %+v", p)
	}
}

// TestSondeArreteeParContexte : contexte annulé pendant la sonde, Surveiller
// rend la main sans attendre la fin de l'écoute et sans garder la vitesse
// trouvée : rien n'est plus écrit dans le dossier d'état après l'arrêt.
func TestSondeArreteeParContexte(t *testing.T) {
	avant := attenteVitesse
	attenteVitesse = 10 * time.Second
	t.Cleanup(func() { attenteVitesse = avant })
	f, maitre, etatDir := banc(t)
	repondre(t, maitre)
	ctx, annuler := context.WithCancel(context.Background())
	defer annuler()
	time.AfterFunc(100*time.Millisecond, annuler)
	fini := make(chan struct{})
	go func() { f.Surveiller(ctx, make(chan struct{}, 1)); close(fini) }()
	select {
	case <-fini:
	case <-time.After(attenteVitesse / 2):
		t.Fatal("Surveiller attend la fin de l'écoute après l'annulation")
	}
	if _, err := os.Stat(filepath.Join(etatDir, FichierVitesses)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("vitesses.json écrit après l'annulation : %v", err)
	}
}
