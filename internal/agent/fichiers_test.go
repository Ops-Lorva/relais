package agent

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fauxHubFichiers sert /agent/v1/files/{id} comme le hub, avec un jeton.
type fauxHubFichiers struct {
	srv     *httptest.Server
	contenu []byte

	mu      sync.Mutex
	ranges  []string // en-têtes Range reçus
	couper  int      // > 0 : la prochaine réponse s'arrête après couper octets
	appels  int
	jetonOK bool
}

func nouveauHubFichiers(t *testing.T, contenu []byte) *fauxHubFichiers {
	t.Helper()
	h := &fauxHubFichiers{contenu: contenu}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.appels++
		h.ranges = append(h.ranges, r.Header.Get("Range"))
		h.jetonOK = r.Header.Get("Authorization") == "Bearer jeton-04"
		couper := h.couper
		h.couper = 0
		h.mu.Unlock()
		if r.URL.Path != "/agent/v1/files/12" || r.Header.Get("Authorization") != "Bearer jeton-04" {
			http.NotFound(w, r)
			return
		}
		if couper > 0 {
			// Annonce tout, envoie le début, puis coupe la connexion.
			w.Header().Set("Content-Length", strconv.Itoa(len(contenu)))
			w.WriteHeader(http.StatusOK)
			w.Write(contenu[:couper])
			w.(http.Flusher).Flush()
			c, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				c.Close()
			}
			return
		}
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(contenu)))
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// urlAgent rend l'URL /agent/v1 du faux hub, en ws:// comme url_agent.
func (h *fauxHubFichiers) urlAgent() string {
	return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/agent/v1"
}

func preparation(contenu []byte, jusqua time.Time) agentproto.FichierPreparer {
	s := sha512.Sum512(contenu)
	m := md5.Sum(contenu)
	return agentproto.FichierPreparer{
		ID: 12, Nom: "c9200.bin", Taille: int64(len(contenu)),
		SHA512: hex.EncodeToString(s[:]), MD5: hex.EncodeToString(m[:]), Jusqua: jusqua.Unix(),
	}
}

func contenuTest(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func ouvrirFichiersTest(t *testing.T, h *fauxHubFichiers) (*Fichiers, string) {
	t.Helper()
	dir := t.TempDir()
	f, err := OuvrirFichiers(dir, h.srv.Client(), h.urlAgent, "jeton-04")
	if err != nil {
		t.Fatal(err)
	}
	return f, dir
}

func TestPreparerVerifie(t *testing.T) {
	contenu := contenuTest(300_000)
	h := nouveauHubFichiers(t, contenu)
	f, dir := ouvrirFichiersTest(t, h)
	jusqua := time.Now().Add(2 * time.Hour)
	if err := f.Preparer(context.Background(), preparation(contenu, jusqua)); err != nil {
		t.Fatal(err)
	}
	chemin, ok := f.Servi("c9200.bin", time.Now())
	if !ok {
		t.Fatal("fichier vérifié non servi")
	}
	if !strings.HasPrefix(chemin, filepath.Join(dir, "fichiers")+string(filepath.Separator)) {
		t.Fatalf("chemin %s hors du cache", chemin)
	}
	b, err := os.ReadFile(chemin)
	if err != nil || string(b) != string(contenu) {
		t.Fatalf("contenu différent (%d octets, %v)", len(b), err)
	}
	l := f.Liste()
	p := preparation(contenu, jusqua)
	if len(l) != 1 || l[0].ID != 12 || l[0].Nom != "c9200.bin" || l[0].Taille != int64(len(contenu)) || l[0].SHA512 != p.SHA512 || l[0].Jusqua != jusqua.Unix() {
		t.Fatalf("liste %+v", l)
	}
	// Un redémarrage de l'agent retrouve le cache et sa fenêtre.
	f2, err := OuvrirFichiers(dir, h.srv.Client(), h.urlAgent, "jeton-04")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := f2.Servi("c9200.bin", time.Now()); !ok || len(f2.Liste()) != 1 {
		t.Fatalf("cache perdu au redémarrage : %+v", f2.Liste())
	}
	// Une prolongation ne retélécharge pas.
	h.mu.Lock()
	avant := h.appels
	h.mu.Unlock()
	if err := f.Preparer(context.Background(), preparation(contenu, jusqua.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	apres := h.appels
	h.mu.Unlock()
	if apres != avant || f.Liste()[0].Jusqua != jusqua.Add(time.Hour).Unix() {
		t.Fatalf("prolongation : %d appels, %+v", apres-avant, f.Liste())
	}
}

func TestEmpreinteFausseJamaisServie(t *testing.T) {
	contenu := contenuTest(70_000)
	h := nouveauHubFichiers(t, contenu)
	for _, cas := range []struct {
		nom      string
		modifier func(*agentproto.FichierPreparer)
	}{
		{"sha512", func(p *agentproto.FichierPreparer) { p.SHA512 = strings.Repeat("0", 128) }},
		{"md5", func(p *agentproto.FichierPreparer) { p.MD5 = strings.Repeat("0", 32) }},
		{"taille", func(p *agentproto.FichierPreparer) { p.Taille-- }},
	} {
		t.Run(cas.nom, func(t *testing.T) {
			f, dir := ouvrirFichiersTest(t, h)
			p := preparation(contenu, time.Now().Add(time.Hour))
			cas.modifier(&p)
			err := f.Preparer(context.Background(), p)
			if !errors.Is(err, ErrEmpreinte) || err.Error() != "empreinte" {
				t.Fatalf("%v", err)
			}
			if _, ok := f.Servi("c9200.bin", time.Now()); ok {
				t.Fatal("fichier faux servi")
			}
			if len(f.Liste()) != 0 {
				t.Fatalf("liste %+v", f.Liste())
			}
			rejetes, _ := filepath.Glob(filepath.Join(dir, "fichiers", "*.rejete"))
			if len(rejetes) != 1 {
				t.Fatalf("fichier rejeté non gardé : %v", rejetes)
			}
		})
	}
}

func TestRepriseApresCoupure(t *testing.T) {
	contenu := contenuTest(200_000)
	h := nouveauHubFichiers(t, contenu)
	f, _ := ouvrirFichiersTest(t, h)
	h.mu.Lock()
	h.couper = 80_000
	h.mu.Unlock()
	p := preparation(contenu, time.Now().Add(time.Hour))
	if err := f.Preparer(context.Background(), p); !errors.Is(err, ErrTelechargement) {
		t.Fatalf("coupure : %v", err)
	}
	if _, ok := f.Servi("c9200.bin", time.Now()); ok {
		t.Fatal("fichier partiel servi")
	}
	if err := f.Preparer(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	ranges := h.ranges
	h.mu.Unlock()
	if len(ranges) != 2 || ranges[0] != "" || ranges[1] != "bytes=80000-" {
		t.Fatalf("Range reçus %q", ranges)
	}
	chemin, ok := f.Servi("c9200.bin", time.Now())
	b, _ := os.ReadFile(chemin)
	if !ok || string(b) != string(contenu) {
		t.Fatalf("reprise : servi=%v, %d octets", ok, len(b))
	}
}

func TestPlaceInsuffisante(t *testing.T) {
	contenu := contenuTest(100_000)
	h := nouveauHubFichiers(t, contenu)
	f, _ := ouvrirFichiersTest(t, h)
	// 100 000 + 5 % = 105 000 octets nécessaires.
	f.placeLibre = func(string) (uint64, error) { return 104_999, nil }
	err := f.Preparer(context.Background(), preparation(contenu, time.Now().Add(time.Hour)))
	if !errors.Is(err, ErrPlaceInsuffisante) || err.Error() != "place insuffisante" {
		t.Fatalf("%v", err)
	}
	h.mu.Lock()
	appels := h.appels
	h.mu.Unlock()
	if appels != 0 {
		t.Fatal("téléchargement lancé sans place")
	}
	f.placeLibre = func(string) (uint64, error) { return 105_000, nil }
	if err := f.Preparer(context.Background(), preparation(contenu, time.Now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
}

func TestHorsFenetre(t *testing.T) {
	contenu := contenuTest(1000)
	h := nouveauHubFichiers(t, contenu)
	f, _ := ouvrirFichiersTest(t, h)
	jusqua := time.Now().Add(time.Hour)
	if err := f.Preparer(context.Background(), preparation(contenu, jusqua)); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Servi("c9200.bin", jusqua.Add(-time.Second)); !ok {
		t.Fatal("non servi dans la fenêtre")
	}
	if _, ok := f.Servi("c9200.bin", jusqua); ok {
		t.Fatal("servi à la fin de la fenêtre")
	}
	if _, ok := f.Servi("c9200.bin", jusqua.Add(time.Hour)); ok {
		t.Fatal("servi hors fenêtre")
	}
	// Hors fenêtre, le fichier reste en cache et listé.
	if len(f.Liste()) != 1 {
		t.Fatalf("liste %+v", f.Liste())
	}
}

func TestPreparerNomInvalide(t *testing.T) {
	contenu := contenuTest(1000)
	h := nouveauHubFichiers(t, contenu)
	f, _ := ouvrirFichiersTest(t, h)
	for _, nom := range []string{"", ".", "..", "../agent.json", "a/b", `a\b`, "a\x00b", "/etc/passwd"} {
		p := preparation(contenu, time.Now().Add(time.Hour))
		p.Nom = nom
		if err := f.Preparer(context.Background(), p); !errors.Is(err, ErrNomInvalide) {
			t.Fatalf("%q : %v", nom, err)
		}
	}
}

func TestGererFichierPreparer(t *testing.T) {
	contenu := contenuTest(5000)
	h := nouveauHubFichiers(t, contenu)
	f, _ := ouvrirFichiersTest(t, h)
	envoyes := make(chan agentproto.Message, 4)
	envoyer := func(m agentproto.Message) error { envoyes <- m; return nil }
	changes := make(chan struct{}, 4)
	change := func() { changes <- struct{}{} }

	m, _ := agentproto.Nouveau(agentproto.TFichierPreparer, preparation(contenu, time.Now().Add(time.Hour)))
	if err := f.Gerer(context.Background(), m, envoyer, change); err != nil {
		t.Fatal(err)
	}
	var pret agentproto.FichierPret
	r := <-envoyes
	if r.Type != agentproto.TFichierPret || r.Lire(&pret) != nil || pret.ID != 12 || pret.Nom != "c9200.bin" {
		t.Fatalf("%+v", r)
	}
	<-changes

	p := preparation(contenu, time.Now().Add(time.Hour))
	p.MD5 = strings.Repeat("0", 32)
	m, _ = agentproto.Nouveau(agentproto.TFichierPreparer, p)
	f.Gerer(context.Background(), m, envoyer, change)
	var e agentproto.FichierErreur
	r = <-envoyes
	if r.Type != agentproto.TFichierErreur || r.Lire(&e) != nil || e.ID != 12 || e.Raison != "empreinte" {
		t.Fatalf("%+v", r)
	}
	<-changes

	if err := f.Gerer(context.Background(), agentproto.Message{Type: agentproto.TFichierPreparer}, envoyer, change); err == nil {
		t.Fatal("message sans données accepté")
	}
}

// TestPreparerRevoque : un 401 « revoque » au téléchargement est signalé
// (SurRevoque) et rendu comme agentclient.ErrRevoque.
func TestPreparerRevoque(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { agentproto.RefuserRevoque(w) }))
	defer srv.Close()
	f, err := OuvrirFichiers(t.TempDir(), srv.Client(), func() string { return srv.URL + "/agent/v1" }, "jeton-04")
	if err != nil {
		t.Fatal(err)
	}
	signale := 0
	f.SurRevoque = func() { signale++ }
	contenu := contenuTest(1000)
	if err := f.Preparer(context.Background(), preparation(contenu, time.Now().Add(time.Hour))); !errors.Is(err, agentclient.ErrRevoque) {
		t.Fatalf("%v", err)
	}
	if signale != 1 {
		t.Fatalf("révocation signalée %d fois", signale)
	}
}

// fauxHubDepots reçoit les dépôts TFTP comme le hub :
// POST /agent/v1/depots?origine=tftp, réponse code.
type fauxHubDepots struct {
	srv *httptest.Server

	mu    sync.Mutex
	code  int
	recus []depotRecu
}

type depotRecu struct {
	nom, sha256, origine, jeton, execution string
	corps                                  []byte
}

func nouveauHubDepots(t *testing.T) *fauxHubDepots {
	t.Helper()
	h := &fauxHubDepots{code: http.StatusCreated}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/agent/v1/depots" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		nom, _ := url.PathUnescape(r.Header.Get(agentproto.EnteteNom))
		h.mu.Lock()
		h.recus = append(h.recus, depotRecu{nom: nom, sha256: r.Header.Get(agentproto.EnteteSHA256),
			origine: r.URL.Query().Get(agentproto.ParamOrigineDepot), jeton: r.Header.Get("Authorization"), corps: b,
			execution: r.URL.Query().Get(agentproto.ParamExecutionDepot)})
		code := h.code
		h.mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fauxHubDepots) urlAgent() string {
	return "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/agent/v1"
}

func (h *fauxHubDepots) regler(code int) {
	h.mu.Lock()
	h.code, h.recus = code, nil
	h.mu.Unlock()
}

func (h *fauxHubDepots) lus() []depotRecu {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]depotRecu(nil), h.recus...)
}

// annonces garde les fichier.depose remontés (par la file du boîtier en
// vrai).
type annonces struct {
	mu sync.Mutex
	l  []agentproto.FichierDepose
}

func (a *annonces) annoncer(m agentproto.Message) error {
	if m.Type != agentproto.TFichierDepose {
		return errors.New("type " + m.Type)
	}
	var d agentproto.FichierDepose
	if err := m.Lire(&d); err != nil {
		return err
	}
	a.mu.Lock()
	a.l = append(a.l, d)
	a.mu.Unlock()
	return nil
}

func (a *annonces) lues() []agentproto.FichierDepose {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]agentproto.FichierDepose(nil), a.l...)
}

// TestDepotTFTPRemonte : un fichier écrit en TFTP par un équipement est
// annoncé (fichier.depose) puis téléversé au hub, une seule fois, avec
// reprise après une coupure ou un redémarrage, et renommé en .envoye.
func TestDepotTFTPRemonte(t *testing.T) {
	h := nouveauHubDepots(t)
	dir := t.TempDir()
	depots := filepath.Join(dir, DossierDepots)
	var enLigne atomic.Bool
	urlHub := func() string {
		if !enLigne.Load() {
			return ""
		}
		return h.urlAgent()
	}
	f, err := OuvrirFichiers(dir, h.srv.Client(), urlHub, "jeton-04")
	if err != nil {
		t.Fatal(err)
	}
	a := &annonces{}
	f.Annoncer = a.annoncer
	serveur := lancerTFTP(t, f, depots)
	config := []byte(strings.Repeat("hostname sw-etage2\n!\n", 300))
	if err := ecrireTFTP(t, serveur, "sw-etage2-confg", config); err != nil {
		t.Fatal(err)
	}
	somme := sha256.Sum256(config)
	attendu := hex.EncodeToString(somme[:])
	for i := 0; len(a.lues()) == 0 && i < 200; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	l := a.lues()
	if len(l) != 1 || l[0].Nom != "sw-etage2-confg" || l[0].Taille != int64(len(config)) || l[0].SHA256 != attendu ||
		l[0].Origine != "127.0.0.1" || l[0].Quand == 0 || l[0].Execution != "h-test" {
		t.Fatalf("annonces %+v", l)
	}

	// Hub injoignable : rien ne part, le fichier attend.
	f.RemonterDepots(context.Background())
	if len(h.lus()) != 0 {
		t.Fatal("téléversé hors ligne")
	}
	// Hub en erreur : le fichier attend encore.
	enLigne.Store(true)
	h.regler(http.StatusServiceUnavailable)
	f.RemonterDepots(context.Background())
	if len(h.lus()) != 1 {
		t.Fatalf("%d essais", len(h.lus()))
	}
	if _, err := os.Stat(filepath.Join(depots, "sw-etage2-confg")); err != nil {
		t.Fatalf("dépôt perdu après un 503 : %v", err)
	}

	// Redémarrage de l'agent : reprise sans nouvelle annonce.
	f2, err := OuvrirFichiers(dir, h.srv.Client(), urlHub, "jeton-04")
	if err != nil {
		t.Fatal(err)
	}
	f2.Annoncer = a.annoncer
	h.regler(http.StatusCreated)
	f2.RemonterDepots(context.Background())
	r := h.lus()
	if len(r) != 1 || r[0].nom != "sw-etage2-confg" || r[0].sha256 != attendu || r[0].origine != agentproto.OrigineDepotTFTP ||
		r[0].jeton != "Bearer jeton-04" || !bytes.Equal(r[0].corps, config) || r[0].execution != "h-test" {
		t.Fatalf("reçus %+v", r)
	}
	if b, err := os.ReadFile(filepath.Join(depots, "sw-etage2-confg.envoye")); err != nil || !bytes.Equal(b, config) {
		t.Fatalf("non renommé en .envoye : %v", err)
	}
	if _, err := os.Stat(filepath.Join(depots, "sw-etage2-confg")); err == nil {
		t.Fatal("encore en attente")
	}
	// Une seule fois.
	f2.RemonterDepots(context.Background())
	if len(h.lus()) != 1 || len(a.lues()) != 1 {
		t.Fatalf("renvoyé : %d dépôts, %d annonces", len(h.lus()), len(a.lues()))
	}

	// Même nom redéposé : un nouveau fichier, l'ancien .envoye gardé.
	if err := os.WriteFile(filepath.Join(depots, "sw-etage2-confg"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f2.Depose("sw-etage2-confg", "192.0.2.12", "h-test")
	f2.RemonterDepots(context.Background())
	if b, _ := os.ReadFile(filepath.Join(depots, "sw-etage2-confg.envoye")); !bytes.Equal(b, config) {
		t.Fatal("ancien .envoye écrasé")
	}
	if l, _ := filepath.Glob(filepath.Join(depots, "sw-etage2-confg*.envoye")); len(l) != 2 {
		t.Fatalf("envoyés %v", l)
	}

	// Un dépôt laissé par un arrêt de l'agent (jamais annoncé) part à la
	// relecture s'il n'est plus écrit depuis longtemps ; un dépôt récent
	// inconnu (transfert en cours), un .incomplet et un fichier caché
	// restent.
	avant := time.Now().Add(-2 * time.Hour)
	for _, n := range []string{"vieux-confg", "recent-confg", "coupe-confg.incomplet", ".cache"} {
		if err := os.WriteFile(filepath.Join(depots, n), []byte("hostname "+n+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if n != "recent-confg" {
			os.Chtimes(filepath.Join(depots, n), avant, avant)
		}
	}
	h.regler(http.StatusCreated)
	f2.RemonterDepots(context.Background())
	r = h.lus()
	if len(r) != 1 || r[0].nom != "vieux-confg" || r[0].execution != "" {
		t.Fatalf("reçus %+v", r)
	}
	if l := a.lues(); l[len(l)-1].Nom != "vieux-confg" || l[len(l)-1].Origine != "" {
		t.Fatalf("annonce %+v", l[len(l)-1])
	}

	// Refus définitif du hub : renommé .refuse, jamais renvoyé.
	h.regler(http.StatusBadRequest)
	if err := os.WriteFile(filepath.Join(depots, "refuse-confg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f2.Depose("refuse-confg", "192.0.2.12", "h-test")
	f2.RemonterDepots(context.Background())
	f2.RemonterDepots(context.Background())
	if len(h.lus()) != 1 {
		t.Fatalf("refus renvoyé %d fois", len(h.lus()))
	}
	if _, err := os.Stat(filepath.Join(depots, "refuse-confg.refuse")); err != nil {
		t.Fatalf("refus non rangé : %v", err)
	}
}

// TestRemonteePurge : chaque passe de remontée purge les dépôts que la
// garde ne retient plus, même hub injoignable.
func TestRemonteePurge(t *testing.T) {
	f, dir := fichiersVides(t)
	p := filepath.Join(dir, DossierDepots, "sw-confg.envoye")
	if err := os.WriteFile(p, []byte("hostname sw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vieux := time.Now().Add(-gardeDepotEnvoye - time.Minute)
	os.Chtimes(p, vieux, vieux)
	f.RemonterDepots(context.Background())
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dépôt remis non purgé : %v", err)
	}
}
