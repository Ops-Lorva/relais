package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/sys/unix"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/pin"
)

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if err := lancer([]string{"version"}, &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), agent.Version) {
		t.Fatalf("%q", out.String())
	}
}

func TestCommandeInconnue(t *testing.T) {
	if err := lancer([]string{"danser"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("commande inconnue acceptée")
	}
}

func TestCommandesDuJalon3(t *testing.T) {
	err := lancer([]string{"danser"}, &bytes.Buffer{}, t.TempDir())
	for _, c := range []string{"cles-ssh", "etiquette", "menu", "systeme"} {
		if err == nil || !strings.Contains(err.Error(), c) {
			t.Errorf("%s absent de l'aide : %v", c, err)
		}
	}
	if err := lancer([]string{"systeme"}, &bytes.Buffer{}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "appliquer") {
		t.Errorf("systeme sans sous-commande : %v", err)
	}
}

// executeurFaux remplace les commandes système : rien n'est lancé.
type executeurFaux struct {
	mu     sync.Mutex
	appels []string
}

func (x *executeurFaux) Lancer(ctx context.Context, nom string, args ...string) ([]byte, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.appels = append(x.appels, nom+" "+strings.Join(args, " "))
	return nil, errors.New("pas de système en test")
}

// bancService isole servir : commandes système, socket, installation et
// ports de service dans le dossier du test.
func bancService(t *testing.T) string {
	t.Helper()
	dossier := t.TempDir()
	remplacer(t, &executeur, systeme.Executeur(&executeurFaux{}))
	remplacer(t, &cheminSocket, filepath.Join(dossier, "agent.sock"))
	remplacer(t, &cheminSocketScripts, filepath.Join(dossier, "scripts.sock"))
	remplacer(t, &dossierExecutions, filepath.Join(dossier, "executions-scripts"))
	remplacer(t, &cheminInstallation, filepath.Join(dossier, "installation.json"))
	remplacer(t, &adresseTFTP, "127.0.0.1:0")
	remplacer(t, &adresseHTTP, "127.0.0.1:0")
	remplacer(t, &periodeAppairage, 20*time.Millisecond)
	remplacerLien(t, &lienFaux{})
	return dossier
}

func remplacer[T any](t *testing.T, v *T, nouveau T) {
	t.Helper()
	avant := *v
	*v = nouveau
	t.Cleanup(func() { *v = avant })
}

// TestServiceNonAppaire : sans appairage, le service tourne (page web,
// socket, Wi‑Fi local) au lieu de s'arrêter, et n'écrit pas agent.json.
func TestServiceNonAppaire(t *testing.T) {
	dossier := bancService(t)
	ctx, annuler := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer annuler()
	if err := servir(ctx, dossier); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("servir rend la main avant l'arrêt")
	}
	if _, err := os.Lstat(filepath.Join(dossier, "agent.json")); !os.IsNotExist(err) {
		t.Fatalf("agent.json : %v", err)
	}
}

// TestServiceAppaireEnRoute : un appairage fait pendant l'attente (page
// web, menu, ligne de commande) lance la connexion au hub.
func TestServiceAppaireEnRoute(t *testing.T) {
	dossier := bancService(t)
	bonjour := make(chan agentproto.Bonjour, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, b, err := c.Read(r.Context())
		var m agentproto.Message
		var bj agentproto.Bonjour
		if err == nil && json.Unmarshal(b, &m) == nil && m.Lire(&bj) == nil {
			select {
			case bonjour <- bj:
			default:
			}
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- servir(ctx, dossier) }()
	time.Sleep(100 * time.Millisecond)
	if err := agentclient.EcrireEtat(filepath.Join(dossier, "agent.json"), agentclient.EtatLocal{
		BoitierID: 6, Nom: "Relais-06", Jeton: "j", URLAgent: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/v1",
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case bj := <-bonjour:
		if bj.VersionProto != agentproto.VersionProto {
			t.Fatalf("bonjour %+v", bj)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("aucune connexion au hub après l'appairage")
	}
	annuler()
	select {
	case err := <-fini:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("servir ne s'arrête pas")
	}
}

func TestAppairerGardeLesPorts(t *testing.T) {
	var recu agentproto.DemandeAppairage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&recu)
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", URLAgent: "wss://hub.example.test/agent/v1"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	chemin := filepath.Join(dir, "agent.json")
	if err := agentclient.EcrireEtat(chemin, agentclient.EtatLocal{Jeton: "ancien", Ports: map[string]string{"/dev/ttyACM0": "console2"}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &out, dir); err != nil {
		t.Fatal(err)
	}
	if recu.Code != "K7Q4-9MZT" || recu.NomHote != "relais-06" || recu.CleWGPublique == "" || recu.Arch == "" {
		t.Fatalf("demande %+v", recu)
	}
	e, ok, err := agentclient.LireEtat(chemin)
	if err != nil || !ok || e.Jeton != "neuf" || e.BoitierID != 6 || e.URLAgent != "wss://hub.example.test/agent/v1" || e.CleWGPrivee == "" || e.Ports["/dev/ttyACM0"] != "console2" {
		t.Fatalf("%+v ok=%v err=%v", e, ok, err)
	}
	if !strings.Contains(out.String(), "Relais-06") {
		t.Fatalf("%q", out.String())
	}
}

// TestAppairerHTTP : sans --insecure-http ni RELAIS_INSECURE_HTTP=1, un
// hub en http:// est refusé avant d'envoyer le code ; avec, l'option est
// gardée dans agent.json pour les connexions suivantes.
func TestAppairerHTTP(t *testing.T) {
	t.Setenv("RELAIS_INSECURE_HTTP", "")
	appels := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appels++
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", URLAgent: "http://hub.example.test/agent/v1"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	err := lancer([]string{"appairer", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &bytes.Buffer{}, dir)
	if !errors.Is(err, agentclient.ErrHTTP) || appels != 0 {
		t.Fatalf("hub http : %v, %d requêtes", err, appels)
	}
	if _, ok, _ := agentclient.LireEtat(filepath.Join(dir, "agent.json")); ok {
		t.Fatal("agent.json écrit")
	}
	for _, c := range []struct {
		args []string
		env  string
	}{
		{[]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, ""},
		{[]string{"appairer", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, "1"},
	} {
		t.Setenv("RELAIS_INSECURE_HTTP", c.env)
		dir := t.TempDir()
		if err := lancer(c.args, &bytes.Buffer{}, dir); err != nil {
			t.Fatal(err)
		}
		if e, ok, _ := agentclient.LireEtat(filepath.Join(dir, "agent.json")); !ok || !e.HTTPAutorise {
			t.Fatalf("%v : %+v", c.args, e)
		}
	}
}

func TestAppairerSansCode(t *testing.T) {
	t.Setenv("RELAIS_PAIRING_CODE", "")
	if err := lancer([]string{"appairer", "--hub", "https://hub.example.test"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("appairage sans code accepté")
	}
}

// lienFaux remplace l'interface WireGuard du noyau.
type lienFaux struct {
	err     error
	configs []agent.ConfigInterface
}

func (l *lienFaux) Configurer(cfg agent.ConfigInterface) error {
	l.configs = append(l.configs, cfg)
	return l.err
}
func (l *lienFaux) Etat() (agentproto.EtatTunnel, error) { return agentproto.EtatTunnel{}, nil }

func remplacerLien(t *testing.T, l agent.LienWG) {
	t.Helper()
	avant := nouveauLien
	nouveauLien = func() agent.LienWG { return l }
	t.Cleanup(func() { nouveauLien = avant })
}

func hubAppairage(t *testing.T, wg *agentproto.ConfigWG) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{
			BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", IPTunnel: "10.77.0.6", ReseauTunnel: "10.77.0.0/24",
			URLAgent: "http://10.77.0.1:8444/agent/v1", URLSecours: "https://relais.example.com/agent/v1", WireGuard: wg,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAppairerMonteLeTunnel(t *testing.T) {
	lien := &lienFaux{}
	remplacerLien(t, lien)
	srv := hubAppairage(t, &agentproto.ConfigWG{ClePublique: "Y2xl", PointAcces: "hub.example.test", Port: 51820})
	dir := t.TempDir()
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &bytes.Buffer{}, dir); err != nil {
		t.Fatal(err)
	}
	if len(lien.configs) != 1 || lien.configs[0].Adresse.String() != "10.77.0.6/24" {
		t.Fatalf("tunnel : %+v", lien.configs)
	}
	e, _, _ := agentclient.LireEtat(filepath.Join(dir, "agent.json"))
	if e.Tunnel == nil || e.URLSecours != "https://relais.example.com/agent/v1" || e.CleWGPrivee == "" {
		t.Fatalf("état : %+v", e)
	}
}

func TestAppairerTunnelEnEchec(t *testing.T) {
	remplacerLien(t, &lienFaux{err: agent.ErrNoyau})
	srv := hubAppairage(t, &agentproto.ConfigWG{ClePublique: "Y2xl", PointAcces: "hub.example.test", Port: 51820})
	dir := t.TempDir()
	var out bytes.Buffer
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &out, dir); err != nil {
		t.Fatalf("appairage refusé par un tunnel en échec : %v", err)
	}
	if !strings.Contains(out.String(), "secours") || !strings.Contains(out.String(), "Relais-06") {
		t.Fatalf("%q", out.String())
	}
	if e, ok, _ := agentclient.LireEtat(filepath.Join(dir, "agent.json")); !ok || e.Jeton != "neuf" {
		t.Fatalf("état : %+v", e)
	}
}

// ouvrirPTY rend le maître et l'esclave d'un pseudo-terminal.
func ouvrirPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("pas de pseudo-terminal : %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	maitre := os.NewFile(uintptr(fd), "/dev/ptmx")
	esclave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { esclave.Close(); maitre.Close() })
	return maitre, esclave
}

// lireJusqua lit le maître jusqu'à voir motif et rend tout ce qui a été lu.
func lireJusqua(t *testing.T, maitre *os.File, lu *strings.Builder, motif string) {
	t.Helper()
	buf := make([]byte, 256)
	limite := time.Now().Add(10 * time.Second)
	for !strings.Contains(lu.String(), motif) {
		if time.Now().After(limite) {
			t.Fatalf("%q jamais affiché ; lu : %q", motif, lu.String())
		}
		maitre.SetReadDeadline(limite)
		n, err := maitre.Read(buf)
		lu.Write(buf[:n])
		if err != nil {
			t.Fatalf("lecture : %v ; lu : %q", err, lu.String())
		}
	}
}

func preparerTechniciens(t *testing.T, dir string) {
	t.Helper()
	kdf, _ := pin.Nouveaux()
	e, _ := pin.Empreinte("583920", kdf)
	tt, err := agent.ChargerTechniciens(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.Stocker(agentproto.Techniciens{Version: 1, Liste: []agentproto.Technicien{
		{UtilisateurID: 7, Identifiant: "lea", Nom: "Léa Martin", KDF: kdf, Empreinte: base64.StdEncoding.EncodeToString(e)},
	}}); err != nil {
		t.Fatal(err)
	}
}

// technicienParPTY lance « relais-agent technicien » sur un
// pseudo-terminal, tape identifiant puis PIN, et rend l'affichage et
// l'erreur rendue.
func technicienParPTY(t *testing.T, dir, identifiant, p string) (string, error) {
	t.Helper()
	maitre, esclave := ouvrirPTY(t)
	avant := entree
	entree = esclave
	t.Cleanup(func() { entree = avant })
	fini := make(chan error, 1)
	go func() { fini <- lancer([]string{"technicien"}, esclave, dir) }()

	var lu strings.Builder
	lireJusqua(t, maitre, &lu, "Identifiant : ")
	maitre.Write([]byte(identifiant + "\n"))
	lireJusqua(t, maitre, &lu, "PIN : ")
	maitre.Write([]byte(p + "\n"))
	var err error
	select {
	case err = <-fini:
	case <-time.After(10 * time.Second):
		t.Fatal("la commande ne rend pas la main")
	}
	// Ce qui reste à lire (nom ou refus) ; le maître n'a plus rien après.
	maitre.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 1024)
	for {
		n, e := maitre.Read(buf)
		lu.Write(buf[:n])
		if e != nil {
			break
		}
	}
	return lu.String(), err
}

func TestCommandeTechnicien(t *testing.T) {
	dir := t.TempDir()
	preparerTechniciens(t, dir)
	t.Setenv("SSH_CONNECTION", "192.0.2.10 50000 192.0.2.20 22")

	affiche, err := technicienParPTY(t, dir, "lea", "583920")
	if err != nil {
		t.Fatalf("%v ; affiché : %q", err, affiche)
	}
	if strings.Contains(affiche, "583920") {
		t.Fatalf("PIN affiché en écho : %q", affiche)
	}
	if !strings.Contains(affiche, "lea") || !strings.Contains(affiche, "Léa Martin") {
		t.Fatalf("affiché : %q", affiche)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "evenements.jsonl"))
	if !strings.Contains(string(b), `"entree"`) || !strings.Contains(string(b), `"ssh"`) || strings.Contains(string(b), "583920") {
		t.Fatalf("file : %s", b)
	}

	affiche, err = technicienParPTY(t, dir, "lea", "111222")
	if err == nil || !strings.Contains(err.Error(), "refusé") || strings.Contains(affiche, "Léa") {
		t.Fatalf("refus : %v ; affiché : %q", err, affiche)
	}
}

// sondeEcho note, à chaque écriture de l'invite, si l'écho du terminal
// est encore actif.
type sondeEcho struct {
	t      *testing.T
	tty    *os.File
	echoue []bool
}

func (s *sondeEcho) Write(b []byte) (int, error) {
	tio, err := unix.IoctlGetTermios(int(s.tty.Fd()), unix.TCGETS)
	if err != nil {
		s.t.Fatal(err)
	}
	s.echoue = append(s.echoue, tio.Lflag&unix.ECHO != 0)
	return len(b), nil
}

// TestInviteApresEcho : l'invite du PIN ne s'affiche qu'une fois l'écho
// coupé, sinon un PIN tapé vite peut s'afficher.
func TestInviteApresEcho(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	sonde := &sondeEcho{t: t, tty: esclave}
	maitre.Write([]byte("583920\n"))
	p, err := lireSansEcho(esclave, bufio.NewReader(esclave), sonde, "PIN : ")
	if err != nil || p != "583920" {
		t.Fatalf("%q %v", p, err)
	}
	if len(sonde.echoue) == 0 || slices.Contains(sonde.echoue, true) {
		t.Fatalf("invite écrite avec l'écho actif : %v", sonde.echoue)
	}
	tio, _ := unix.IoctlGetTermios(int(esclave.Fd()), unix.TCGETS)
	if tio.Lflag&unix.ECHO == 0 {
		t.Fatal("écho non rétabli")
	}
}

func TestCommandeTechnicienListe(t *testing.T) {
	dir := t.TempDir()
	preparerTechniciens(t, dir)
	var out bytes.Buffer
	if err := lancer([]string{"technicien", "--liste"}, &out, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "lea") || !strings.Contains(out.String(), "Léa Martin") || strings.Contains(out.String(), "argon2") {
		t.Fatalf("%q", out.String())
	}
}

func TestCommandeTechnicienBloque(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	dir := t.TempDir()
	preparerTechniciens(t, dir)
	for range 5 {
		agent.EntrerTechnicien(dir, "lea", "000111", "local", "", time.Now())
	}
	_, err := technicienParPTY(t, dir, "lea", "583920")
	if !errors.Is(err, agent.ErrTropDEssais) {
		t.Fatalf("%v", err)
	}
}

func TestURLFichiers(t *testing.T) {
	tunnel, secours := "ws://10.77.0.1:8444/agent/v1", "wss://relais.example.com/agent/v1"
	for _, c := range []struct {
		urls []string
		et   *agentproto.EtatTunnel
		veut string
	}{
		{[]string{tunnel, secours}, &agentproto.EtatTunnel{Actif: true}, tunnel},
		{[]string{tunnel, secours}, &agentproto.EtatTunnel{Cause: agent.CauseUDPBloque}, secours},
		{[]string{secours}, nil, secours},
		{[]string{secours}, &agentproto.EtatTunnel{Cause: agent.CauseNoyau}, secours},
		{nil, nil, ""},
	} {
		if got := urlFichiers(c.urls, c.et); got != c.veut {
			t.Errorf("%v %+v : %q, %q attendu", c.urls, c.et, got, c.veut)
		}
	}
}

// hubCode rend un faux hub qui note le code reçu.
func hubCode(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	recu := new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d agentproto.DemandeAppairage
		json.NewDecoder(r.Body).Decode(&d)
		*recu = d.Code
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", URLAgent: "wss://hub.example.test/agent/v1"})
	}))
	t.Cleanup(srv.Close)
	return srv, recu
}

func TestAppairerCodeParEnvironnement(t *testing.T) {
	srv, recu := hubCode(t)
	t.Setenv("RELAIS_PAIRING_CODE", "K7Q4-9MZT")
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--nom-hote", "relais-06"}, &bytes.Buffer{}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if *recu != "K7Q4-9MZT" {
		t.Fatalf("code reçu %q", *recu)
	}
}

func TestAppairerCodeParEntree(t *testing.T) {
	srv, recu := hubCode(t)
	t.Setenv("RELAIS_PAIRING_CODE", "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	w.WriteString("K7Q4-9MZT\n")
	w.Close()
	avant := entree
	entree = r
	t.Cleanup(func() { entree = avant })
	var out bytes.Buffer
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code-stdin", "--nom-hote", "relais-06"}, &out, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if *recu != "K7Q4-9MZT" || strings.Contains(out.String(), "K7Q4") {
		t.Fatalf("code reçu %q ; affiché %q", *recu, out.String())
	}
}

func TestAppairerCodeEntreeVide(t *testing.T) {
	t.Setenv("RELAIS_PAIRING_CODE", "")
	r, w, _ := os.Pipe()
	w.Close()
	t.Cleanup(func() { r.Close() })
	avant := entree
	entree = r
	t.Cleanup(func() { entree = avant })
	if err := lancer([]string{"appairer", "--hub", "https://hub.example.test", "--code-stdin"}, &bytes.Buffer{}, t.TempDir()); err == nil {
		t.Fatal("code vide accepté")
	}
}

func TestAppairerAideMetEnGarde(t *testing.T) {
	var out bytes.Buffer
	lancer([]string{"appairer", "-h"}, &out, t.TempDir())
	for _, attendu := range []string{"RELAIS_PAIRING_CODE", "--code-stdin", "ps"} {
		if !strings.Contains(out.String(), attendu) {
			t.Fatalf("%q absent de l'aide : %s", attendu, out.String())
		}
	}
}

func TestAbandonPrivilegesSansRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("lancé en root : voir TestAbandonPrivilegesEnRoot")
	}
	if err := abandonnerPrivileges(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

// En root, « relais-agent technicien » prend l'identité du propriétaire
// du dossier d'état avant toute lecture ou écriture.
func TestAbandonPrivilegesEnRoot(t *testing.T) {
	if os.Getenv("RELAIS_TEST_ABANDON") != "" {
		if err := abandonnerPrivileges(os.Getenv("RELAIS_TEST_ABANDON")); err != nil {
			fmt.Println("erreur", err)
			os.Exit(1)
		}
		g, _ := os.Getgroups()
		fmt.Println(os.Geteuid(), os.Getuid(), os.Getegid(), os.Getgid(), len(g))
		os.Exit(0)
	}
	if os.Geteuid() != 0 {
		t.Skip("demande root")
	}
	dir := t.TempDir()
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAbandonPrivilegesEnRoot$")
	cmd.Env = append(os.Environ(), "RELAIS_TEST_ABANDON="+dir)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "65534 65534 65534 65534 0" {
		t.Fatalf("%q %v", out, err)
	}
	// Un dossier d'état en lien symbolique est refusé.
	lien := filepath.Join(t.TempDir(), "lien")
	os.Symlink(dir, lien)
	if err := abandonnerPrivileges(lien); err == nil {
		t.Fatal("dossier en lien symbolique accepté")
	}
}

// TestAppairerEnRootDonneLEtatAuService : « relais-agent appairer » lancé
// en root laisse agent.json au propriétaire du dossier d'état (relais pour
// le service), en 0600, comme install.sh --reappairer : sinon le service
// s'arrête sur « permission denied ».
func TestAppairerEnRootDonneLEtatAuService(t *testing.T) {
	if hub := os.Getenv("RELAIS_TEST_APPAIRER_HUB"); hub != "" {
		err := lancer([]string{"appairer", "--insecure-http", "--hub", hub, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"},
			&bytes.Buffer{}, os.Getenv("RELAIS_TEST_APPAIRER_DOSSIER"))
		if err != nil {
			fmt.Println("erreur", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Geteuid() != 0 {
		t.Skip("demande root")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf", URLAgent: "wss://hub.example.test/agent/v1"})
	}))
	defer srv.Close()
	dir := t.TempDir()
	// Le parent de t.TempDir est en 0700 : nobody doit pouvoir le traverser.
	if err := os.Chmod(filepath.Dir(dir), 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAppairerEnRootDonneLEtatAuService$")
	cmd.Env = append(os.Environ(), "RELAIS_TEST_APPAIRER_HUB="+srv.URL, "RELAIS_TEST_APPAIRER_DOSSIER="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, "agent.json"), &st); err != nil {
		t.Fatal(err)
	}
	if st.Uid != 65534 || st.Gid != 65534 || st.Mode&0o7777 != 0o600 {
		t.Fatalf("agent.json %d:%d %o, attendu 65534:65534 600", st.Uid, st.Gid, st.Mode&0o7777)
	}
}

// TestServiceRevoqueRevientAuxReglagesInstallation : révoqué, le boîtier
// renomme reglages.json et redemande au système les valeurs
// d'installation, sans attendre un redémarrage.
func TestServiceRevoqueRevientAuxReglagesInstallation(t *testing.T) {
	dossier := bancService(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"erreur":"revoque"}`))
	}))
	defer srv.Close()
	if err := agent.StockerReglages(dossier, agentproto.Reglages{Version: 3, Fuseau: "Asia/Tokyo"}); err != nil {
		t.Fatal(err)
	}
	if err := agentclient.EcrireEtat(filepath.Join(dossier, "agent.json"), agentclient.EtatLocal{
		BoitierID: 6, Nom: "Relais-06", Jeton: "j", URLAgent: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/v1",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, annuler := context.WithCancel(context.Background())
	fini := make(chan error, 1)
	go func() { fini <- servir(ctx, dossier) }()
	demande := func() systeme.Demande {
		var d systeme.Demande
		b, _ := os.ReadFile(filepath.Join(dossier, systeme.FichierDemande))
		json.Unmarshal(b, &d)
		return d
	}
	limite := time.Now().Add(10 * time.Second)
	for {
		l, _ := filepath.Glob(filepath.Join(dossier, "reglages.json.revoque-*"))
		if len(l) == 1 && demande().Version == 0 && demande().Fuseau != "Asia/Tokyo" {
			break
		}
		if time.Now().After(limite) {
			t.Fatalf("réglages du hub encore en place : %v %+v", l, demande())
		}
		time.Sleep(20 * time.Millisecond)
	}
	annuler()
	if err := <-fini; err != nil {
		t.Fatal(err)
	}
}

// TestAppairerEtatNonInscriptible : sans droit d'écrire l'état, le code
// d'appairage n'est pas consommé (aucune demande au hub) et l'erreur dit
// quel dossier est en cause.
func TestAppairerEtatNonInscriptible(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root écrit partout")
	}
	demandes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		demandes++
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{BoitierID: 6, Nom: "Relais-06", JetonAgent: "neuf"})
	}))
	defer srv.Close()
	// Lecture seule (0500), ou rien du tout (0000, dossier de root vu
	// d'un autre compte).
	for _, mode := range []os.FileMode{0o500, 0o000} {
		dir := t.TempDir()
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "relais-06"}, &bytes.Buffer{}, dir)
		if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "code n'a pas été utilisé") {
			t.Fatalf("%o : erreur %v", mode, err)
		}
	}
	if demandes != 0 {
		t.Fatalf("%d demande(s) d'appairage : code consommé", demandes)
	}
}
