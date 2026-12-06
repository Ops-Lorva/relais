package console

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hub rend les routes du paquet, montées une fois par banc, derrière le
// middleware d'authentification avec une session ouverte par passkey
// (dispensée d'élévation), en connectant chaque requête comme u.
func (b *banc) hub(u *app.Utilisateur) http.Handler {
	return b.hubSession(u, b.session(u.ID, "passkey"))
}

// hubSession fait de même avec le cookie de session donné. La langue de
// la requête est gardée.
func (b *banc) hubSession(u *app.Utilisateur, c *http.Cookie) http.Handler {
	if b.mux == nil {
		b.mux = http.NewServeMux()
		Register(b.mux, b.d)
	}
	interieur := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = apptest.ConnecterComme(r, u)
		b.mux.ServeHTTP(w, r.WithContext(i18n.AvecLangue(r.Context(), r.Context().Value(cleLangue{}).(string))))
	})
	h := auth.Middleware(b.d, interieur)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), cleLangue{}, i18n.LangueDe(r.Context())))
		r.AddCookie(c)
		h.ServeHTTP(w, r)
	})
}

type cleLangue struct{}

// session ouvre une session web complète pour l'utilisateur, ouverte par
// le facteur donné, et rend son cookie.
func (b *banc) session(id int64, facteur string) *http.Cookie {
	jeton := fmt.Sprintf("session-%d-%s-%d", id, facteur, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), facteur); err != nil {
		panic(err)
	}
	return &http.Cookie{Name: "relais_session", Value: jeton}
}

// TestTerminalElevationExigee : une session ouverte par TOTP n'ouvre la
// console qu'avec un jeton d'élévation de cette session ; l'ouverture
// publie terminal.ouvert.
func TestTerminalElevationExigee(t *testing.T) {
	b := nouveauBanc(t)
	recus := make(chan evenements.Evenement, 8)
	b.d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	c := b.session(lea.ID, "totp")
	h := b.hubSession(lea, c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&port=console1", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if b.ouvert != 0 {
		t.Fatal("flux ouvert sans élévation")
	}
	if _, err := b.d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton("jeton-eleve"), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	n := navigateurEleve(t, srv, "/ws/terminal?device=1&port=console1", "jeton-eleve")
	lireJusqua(t, n, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	select {
	case e := <-recus:
		if e.Type != evenements.TerminalOuvert || e.BoitierID == nil || *e.BoitierID != 1 || e.ActeurID == nil || *e.ActeurID != lea.ID {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(echeance(t)):
		t.Fatal("terminal.ouvert non publié")
	}
}

func TestTerminalAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	limite := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	for _, url := range []string{"/ws/terminal?device=1&port=console1", "/ws/terminal?device=99&port=console1"} {
		w := httptest.NewRecorder()
		b.hub(limite).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s : %d", url, w.Code)
		}
	}
	if b.ouvert != 0 {
		t.Fatal("flux ouvert")
	}
}

// TestTerminalSansSite : la console d'un boîtier sans site est réservée
// aux admins, même pour un technicien de tous les sites (I2).
func TestTerminalSansSite(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&port=console1", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("technicien : %d", w.Code)
	}
	if b.ouvert != 0 {
		t.Fatal("flux ouvert")
	}
}

func TestTerminalHorsLigne(t *testing.T) {
	b := nouveauBanc(t)
	b.d.Agents.(*apptest.FauxAgents).Deconnecter(1)
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&port=console1", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("%d", w.Code)
	}
}

func TestTerminalAnonyme(t *testing.T) {
	b := nouveauBanc(t)
	mux := http.NewServeMux()
	Register(mux, b.d)
	w := httptest.NewRecorder()
	auth.Middleware(b.d, mux).ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&port=console1", nil))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// navigateur ouvre la console comme le ferait terminal.js.
func navigateur(t *testing.T, srv *httptest.Server, chemin string) *websocket.Conn {
	t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+chemin, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

// navigateurEleve ouvre le WebSocket comme terminal.js : le jeton
// d'élévation offert en sous-protocole, à côté de « relais ».
func navigateurEleve(t *testing.T, srv *httptest.Server, chemin, jeton string) *websocket.Conn {
	t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+chemin,
		&websocket.DialOptions{Subprotocols: []string{"relais", "relais.elevation." + jeton}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Subprotocol() != "relais" {
		t.Fatalf("sous-protocole retenu : %q", c.Subprotocol())
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

// lireJusqua lit les messages jusqu'à ce que ok soit vrai ; la sortie
// binaire est cumulée depuis l'appel.
func lireJusqua(t *testing.T, c *websocket.Conn, ok func(texte etatJSON, sortie string) bool) {
	t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	var sortie strings.Builder
	for {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m etatJSON
		if typ == websocket.MessageBinary {
			sortie.Write(b)
		} else if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("texte %q", b)
		}
		if ok(m, sortie.String()) {
			return
		}
	}
}

func TestTerminalDeuxNavigateurs(t *testing.T) {
	b := nouveauBanc(t)
	srvLea := httptest.NewServer(b.hub(lea))
	defer srvLea.Close()
	srvMarc := httptest.NewServer(b.hub(marc))
	defer srvMarc.Close()

	ctx := context.Background()
	n1 := navigateur(t, srvLea, "/ws/terminal?device=1&port=console1&cols=120&rows=32")
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	n2 := navigateur(t, srvMarc, "/ws/terminal?device=1&port=console1")
	lireJusqua(t, n2, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Clavier == "Léa" && !m.Moi })

	n2.Write(ctx, websocket.MessageBinary, []byte("reload\r"))
	n1.Write(ctx, websocket.MessageBinary, []byte("show ver\r"))
	attendreQue(t, func() bool { return b.flux.Tape() == "show ver\r" })

	b.flux.sortie.Write([]byte("SW-CLINIQUE#"))
	for _, n := range []*websocket.Conn{n1, n2} {
		lireJusqua(t, n, func(_ etatJSON, s string) bool { return strings.Contains(s, "SW-CLINIQUE#") })
	}

	n2.Write(ctx, websocket.MessageText, []byte(`{"t":"main"}`))
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Clavier == "Marc" && !m.Moi })
	n2.Write(ctx, websocket.MessageText, []byte(`{"t":"taille","cols":100,"lignes":40}`))
	n2.Write(ctx, websocket.MessageText, []byte(`{"t":"break"}`))
	n2.Write(ctx, websocket.MessageText, []byte(`{"t":"rendre"}`))
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Clavier == "" && m.Spectateurs == 2 })
	b.flux.mu.Lock()
	if len(b.flux.tailles) != 1 || b.flux.tailles[0] != [2]int{100, 40} || b.flux.breaks != 1 {
		t.Errorf("taille %v, break %d", b.flux.tailles, b.flux.breaks)
	}
	b.flux.mu.Unlock()

	lignes := 0
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal`).Scan(&lignes)
	if lignes != 1 {
		t.Fatalf("%d sessions", lignes)
	}

	n1.Close(websocket.StatusNormalClosure, "")
	n2.Close(websocket.StatusNormalClosure, "")
	attendreQue(t, b.flux.Ferme)
	attendreQue(t, func() bool {
		var fin *int64
		b.d.DB.QueryRow(`SELECT fin FROM sessions_terminal`).Scan(&fin)
		return fin != nil
	})
	if l := lireEnregistrement(t, b)[0]; !strings.Contains(l, `"width":120,"height":32`) {
		t.Fatalf("en-tête %s", l)
	}
}

func TestTerminalFluxRefuse(t *testing.T) {
	b := nouveauBanc(t)
	b.d.Agents.(*apptest.FauxAgents).Flux = nil
	srv := httptest.NewServer(b.hub(lea))
	defer srv.Close()
	n := navigateur(t, srv, "/ws/terminal?device=1&port=console1")
	lireJusqua(t, n, func(m etatJSON, _ string) bool { return m.T == "fin" && m.Raison != "" })
}

// TestTerminalParametresAnglais : /ws/terminal lit device, port, cols et
// rows ; les anciens noms (boitier, lignes) rendent 400.
func TestTerminalParametresAnglais(t *testing.T) {
	b := nouveauBanc(t)
	for _, url := range []string{"/ws/terminal?boitier=1&port=console1", "/ws/terminal?device=1&port=console1&lignes=24", "/ws/terminal?port=console1"} {
		w := httptest.NewRecorder()
		b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", url, w.Code)
		}
	}
	srv := httptest.NewServer(b.hub(lea))
	defer srv.Close()
	n := navigateur(t, srv, "/ws/terminal?device=1&port=console1&cols=120&rows=32")
	lireJusqua(t, n, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	b.flux.sortie.Write([]byte("Router>"))
	lireJusqua(t, n, func(_ etatJSON, s string) bool { return strings.Contains(s, "Router>") })
	n.Close(websocket.StatusNormalClosure, "")
	attendreQue(t, b.flux.Ferme)
	if l := lireEnregistrement(t, b)[0]; !strings.Contains(l, `"width":120,"height":32`) {
		t.Fatalf("en-tête %s", l)
	}
}

// TestTerminalMessagesTraduits : l'état et la fin envoyés au navigateur
// portent un texte dans la langue de chacun ; qui a la main le lit à la
// deuxième personne.
func TestTerminalMessagesTraduits(t *testing.T) {
	b := nouveauBanc(t)
	enLangue := func(u *app.Utilisateur, langue string) http.Handler {
		h := b.hub(u)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, apptest.EnLangue(r, langue)) })
	}
	srvLea := httptest.NewServer(enLangue(lea, "es"))
	defer srvLea.Close()
	srvMarc := httptest.NewServer(enLangue(marc, "fr"))
	defer srvMarc.Close()
	n1 := navigateur(t, srvLea, "/ws/terminal?device=1&port=console1")
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	n2 := navigateur(t, srvMarc, "/ws/terminal?device=1&port=console1")
	lireJusqua(t, n2, func(m etatJSON, _ string) bool {
		return m.T == "etat" && m.Texte == "Au clavier : Léa · 1 spectateur"
	})
	lireJusqua(t, n1, func(m etatJSON, _ string) bool {
		return m.T == "etat" && m.Texte == "Tienes el teclado · 1 espectador"
	})
	b.flux.sortie.CloseWithError(io.EOF)
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "fin" && m.Raison == "Conexión con el equipo perdida" })
	lireJusqua(t, n2, func(m etatJSON, _ string) bool { return m.T == "fin" && m.Raison == "Connexion au boîtier perdue" })
}
