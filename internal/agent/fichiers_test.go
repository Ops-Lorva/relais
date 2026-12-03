package agent

import (
	"context"
	"crypto/md5"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
