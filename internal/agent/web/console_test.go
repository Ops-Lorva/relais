package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// salle is a fake shared console: a single keyboard holder.
type salle struct {
	mu        sync.Mutex
	detenteur *place
	recu      []string // what reached the port
	places    []*place
}

type place struct {
	s       *salle
	nom     string
	lecteur *io.PipeReader
	ecriv   *io.PipeWriter
}

func (s *salle) entrer(nom string) *place {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, w := io.Pipe()
	p := &place{s: s, nom: nom, lecteur: r, ecriv: w}
	s.places = append(s.places, p)
	return p
}

// emettre sends b to all seats, like the device.
func (s *salle) emettre(b string) {
	s.mu.Lock()
	places := append([]*place(nil), s.places...)
	s.mu.Unlock()
	for _, p := range places {
		go p.ecriv.Write([]byte(b))
	}
}

func (s *salle) recus() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.recu, "")
}

func (p *place) Read(b []byte) (int, error) { return p.lecteur.Read(b) }
func (p *place) Write(b []byte) (int, error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.recu = append(p.s.recu, string(b))
	return len(b), nil
}
func (p *place) Close() error          { p.RendreLaMain(); return p.ecriv.Close() }
func (p *place) Taille(int, int) error { return nil }
func (p *place) Break() error          { return nil }
func (p *place) Clavier() bool         { p.s.mu.Lock(); defer p.s.mu.Unlock(); return p.s.detenteur == p }
func (p *place) PrendreLaMain() error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.s.detenteur != nil && p.s.detenteur != p {
		return errors.New("clavier pris")
	}
	p.s.detenteur = p
	return nil
}
func (p *place) RendreLaMain() error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.s.detenteur == p {
		p.s.detenteur = nil
	}
	return nil
}

// serveurTechnicien serves the page as a logged-in technician (alice).
func serveurTechnicien(t *testing.T, h http.Handler) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Accept-Language", "fr")
		h.ServeHTTP(w, r.WithContext(avecIdentite(r.Context(), alice)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type messageTerminal struct {
	T     string `json:"t"`
	Moi   bool   `json:"moi"`
	Texte string `json:"texte"`
}

// lireJusqua reads c's messages until a state (text) or bytes (binary)
// that satisfy ok.
func lireJusqua(t *testing.T, c *websocket.Conn, ok func(typ websocket.MessageType, b []byte) bool) {
	t.Helper()
	ctx, fin := context.WithTimeout(context.Background(), 5*time.Second)
	defer fin()
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ok(typ, b) {
			return
		}
	}
}

func etatClavier(moi bool) func(websocket.MessageType, []byte) bool {
	return func(typ websocket.MessageType, b []byte) bool {
		var m messageTerminal
		return typ == websocket.MessageText && json.Unmarshal(b, &m) == nil && m.T == "etat" && m.Moi == moi
	}
}

func commande(t *testing.T, c *websocket.Conn, cmd string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, []byte(`{"t":"`+cmd+`"}`)); err != nil {
		t.Fatal(err)
	}
}

func taper(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageBinary, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func TestConsoleUnSeulClavier(t *testing.T) {
	s := &salle{}
	n := 0
	f := &local.Faux{OuvrirConsole: func(port string) (local.Terminal, error) {
		if port != "console1" {
			return nil, errors.New("port inconnu")
		}
		n++
		return s.entrer(string(rune('A' + n - 1))), nil
	}}
	srv := serveurTechnicien(t, Nouveau(f, t.TempDir()))
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/terminal?device=local&port=console1&cols=80&rows=24"
	ctx := context.Background()
	a, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseNow()
	lireJusqua(t, a, etatClavier(false))
	b, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseNow()
	lireJusqua(t, b, etatClavier(false))

	commande(t, a, "main")
	lireJusqua(t, a, etatClavier(true))
	// B types without control: nothing reaches the port. Its request for
	// control, refused, serves as a marker: the earlier keystroke has been
	// handled.
	taper(t, b, "b")
	commande(t, b, "main")
	lireJusqua(t, b, etatClavier(false))
	taper(t, a, "a")
	commande(t, a, "taille")
	lireJusqua(t, a, etatClavier(true))
	if got := s.recus(); got != "a" {
		t.Fatalf("reçu par le port : %q", got)
	}
	// Both see the device's output.
	s.emettre("sw1#")
	for _, c := range []*websocket.Conn{a, b} {
		lireJusqua(t, c, func(typ websocket.MessageType, m []byte) bool {
			return typ == websocket.MessageBinary && strings.Contains(string(m), "sw1#")
		})
	}
	// A gives control back, B takes it.
	commande(t, a, "rendre")
	lireJusqua(t, a, etatClavier(false))
	commande(t, b, "main")
	lireJusqua(t, b, etatClavier(true))
	taper(t, b, "b")
	commande(t, b, "taille")
	lireJusqua(t, b, etatClavier(true))
	if got := s.recus(); got != "ab" {
		t.Fatalf("reçu par le port : %q", got)
	}
	// Unknown port: refused before the upgrade.
	if _, r, err := websocket.Dial(ctx, strings.Replace(url, "console1", "console9", 1), nil); err == nil || r.StatusCode != http.StatusNotFound {
		t.Fatalf("port inconnu : %v %v", r, err)
	}
}

func TestPageConsole(t *testing.T) {
	f := &local.Faux{EtatBoitier: agentproto.Etat{Ports: []agentproto.Port{{ID: "console1", Nom: "SW-CLINIQUE", Adaptateur: true, Vitesse: 9600}}}}
	h := Nouveau(f, t.TempDir())
	// A single port: chosen automatically.
	corps := demander(t, h, "GET", "/console", nil, "").Body.String()
	contient(t, corps, `data-terminal`, `data-port="console1"`, `/static/js/terminal.js`, `/static/vendor/xterm/xterm.js`, `data-action="main"`, `data-action="break"`)
	// The bar arrives in the state of the common case, alone at the console:
	// control is one's own; terminal.js only touches it on the received
	// state.
	contient(t, corps, `<span data-etat>Vous avez la main</span>`, `data-action="main" hidden>`, `data-action="rendre">`, `data-action="break">`)
	// Several: one chooses.
	f.EtatBoitier.Ports = append(f.EtatBoitier.Ports, agentproto.Port{ID: "console2", Nom: "RTR", Adaptateur: true})
	corps = demander(t, h, "GET", "/console", nil, "").Body.String()
	contient(t, corps, `href="/console?port=console1"`, `href="/console?port=console2"`)
	if strings.Contains(corps, "data-terminal") {
		t.Fatal("terminal ouvert sans choix du port")
	}
	contient(t, demander(t, h, "GET", "/console?port=console2", nil, "").Body.String(), `data-port="console2"`)
}
