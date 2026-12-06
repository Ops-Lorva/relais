package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestShellElevation : une session ouverte par TOTP n'ouvre le shell
// qu'avec un jeton d'élévation ; l'ouverture demande au boîtier un flux
// shell à la taille du navigateur et publie terminal.ouvert.
func TestShellElevation(t *testing.T) {
	b := nouveauBanc(t)
	recus := make(chan evenements.Evenement, 8)
	b.d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	c := b.session(lea.ID, "totp")
	h := b.hubSession(lea, c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/ws/terminal?device=1&type=shell", nil))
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
	// Le jeton dans l'adresse est refusé.
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	if c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/terminal?device=1&type=shell&elevation=jeton-eleve", nil); err == nil {
		c.CloseNow()
		t.Fatal("jeton dans l'adresse accepté")
	}
	n := navigateurEleve(t, srv, "/ws/terminal?device=1&type=shell&cols=132&rows=40", "jeton-eleve")
	lireJusqua(t, n, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	if _, o := b.shell(0); o.Type != "shell" || o.Port != "" || o.Cols != 132 || o.Lignes != 40 {
		t.Fatalf("demande %+v", o)
	}
	select {
	case e := <-recus:
		if e.Type != evenements.TerminalOuvert || e.BoitierID == nil || *e.BoitierID != 1 || e.ActeurID == nil || *e.ActeurID != lea.ID || e.Detail["type"] != "shell" {
			t.Fatalf("événement %+v", e)
		}
	case <-time.After(echeance(t)):
		t.Fatal("terminal.ouvert non publié")
	}
}

// TestShellAutreSite : ni la page ni le shell d'un boîtier invisible.
func TestShellAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	limite := &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	for _, url := range []string{"/devices/1/terminal?c=shell", "/devices/99/terminal?c=shell", "/devices/x/shell",
		"/ws/terminal?device=1&type=shell", "/ws/terminal?device=99&type=shell"} {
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

// TestShellParametres : un shell ne prend pas de port ; un type inconnu
// est refusé.
func TestShellParametres(t *testing.T) {
	b := nouveauBanc(t)
	for _, url := range []string{"/ws/terminal?device=1&type=shell&port=console1", "/ws/terminal?device=1&type=tcp", "/ws/terminal?device=1&type=console"} {
		w := httptest.NewRecorder()
		b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", url, w.Code)
		}
	}
}

// TestShellPage : l'onglet Terminal, shell choisi, porte le terminal du
// boîtier, ou dit qu'il est hors ligne.
func TestShellPage(t *testing.T) {
	b := nouveauBanc(t)
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal?c=shell", nil))
	corps := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	for _, m := range []string{`data-terminal`, `data-type="shell"`, `data-boitier="1"`, "Relais-01", "Clinique Nord", `href="/devices/1"`, "/static/js/terminal.js"} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	b.d.Agents.(*apptest.FauxAgents).Deconnecter(1)
	w = httptest.NewRecorder()
	h := b.hub(lea)
	h.ServeHTTP(w, apptest.EnLangue(httptest.NewRequest("GET", "/devices/1/terminal?c=shell", nil), "en"))
	if corps := w.Body.String(); w.Code != http.StatusOK || strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "Offline") {
		t.Fatalf("hors ligne : %d", w.Code)
	}
}

// TestShellEnregistre : chaque ouverture est une salle à elle, enregistrée
// comme session de type shell, et garde la main.
func TestShellEnregistre(t *testing.T) {
	b := nouveauBanc(t)
	srv := httptest.NewServer(b.hub(lea))
	defer srv.Close()
	ctx := context.Background()
	n1 := navigateur(t, srv, "/ws/terminal?device=1&type=shell&cols=120&rows=32")
	lireJusqua(t, n1, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
	n2 := navigateur(t, srv, "/ws/terminal?device=1&type=shell")
	lireJusqua(t, n2, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi && m.Spectateurs == 0 })
	s1, _ := b.shell(0)
	s2, _ := b.shell(1)
	if s1 == nil || s2 == nil || s1 == s2 {
		t.Fatal("un shell par ouverture attendu")
	}

	n1.Write(ctx, websocket.MessageText, []byte(`{"t":"rendre"}`))
	n1.Write(ctx, websocket.MessageBinary, []byte("ip -br a\r"))
	attendreQue(t, func() bool { return s1.Tape() == "ip -br a\r" })
	s1.sortie.Write([]byte("relais@Relais-01:~$ "))
	lireJusqua(t, n1, func(_ etatJSON, s string) bool { return strings.Contains(s, "relais@Relais-01:~$") })
	if s2.Tape() != "" {
		t.Fatal("frappe passée à l'autre shell")
	}
	s2.sortie.Write([]byte("$ "))
	lireJusqua(t, n2, func(_ etatJSON, s string) bool { return strings.Contains(s, "$ ") })

	n1.Close(websocket.StatusNormalClosure, "")
	n2.Close(websocket.StatusNormalClosure, "")
	attendreQue(t, func() bool { return s1.Ferme() && s2.Ferme() })
	attendreQue(t, func() bool {
		var ouvertes int
		b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE fin IS NULL`).Scan(&ouvertes)
		return ouvertes == 0
	})
	rows, err := b.d.DB.Query(`SELECT type, port_id, titre, chemin FROM sessions_terminal ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var typ, titre, chemin string
		var port *string
		if err := rows.Scan(&typ, &port, &titre, &chemin); err != nil {
			t.Fatal(err)
		}
		if typ != "shell" || port != nil || titre != "Relais-01 · Shell" || chemin == "" {
			t.Errorf("session %q %v %q %q", typ, port, titre, chemin)
		}
		n++
	}
	if n != 2 {
		t.Fatalf("%d sessions", n)
	}
	var action string
	b.d.DB.QueryRow(`SELECT action FROM journal WHERE boitier_id = 1 ORDER BY id LIMIT 1`).Scan(&action)
	if action != "console.audit.shell_opened" {
		t.Fatalf("journal %q", action)
	}
}

// TestShellAgentTropAncien : un agent 0.3.1 ne sert pas le shell ; la page
// dit de le mettre à jour et le terminal se ferme sur ce motif, sans
// demander de flux. La console série reste ouverte.
func TestShellAgentTropAncien(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 1`)
	w := httptest.NewRecorder()
	b.hub(lea).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal?c=shell", nil))
	if corps := w.Body.String(); w.Code != http.StatusOK || strings.Contains(corps, "data-terminal") || !strings.Contains(corps, "0.4.0") {
		t.Fatalf("page : %d", w.Code)
	}
	srv := httptest.NewServer(b.hub(lea))
	defer srv.Close()
	n := navigateur(t, srv, "/ws/terminal?device=1&type=shell")
	lireJusqua(t, n, func(m etatJSON, _ string) bool { return m.T == "fin" && strings.Contains(m.Raison, "0.4.0") })
	if b.ouvert != 0 {
		t.Fatal("flux shell demandé à un agent 0.3.1")
	}
	c := navigateur(t, srv, "/ws/terminal?device=1&port=console1")
	lireJusqua(t, c, func(m etatJSON, _ string) bool { return m.T == "etat" && m.Moi })
}

// TestShellTermine : un shell quitté (exit) dit « Shell terminé » ; un
// lien perdu avec le boîtier dit toujours « Connexion au boîtier perdue ».
func TestShellTermine(t *testing.T) {
	b := nouveauBanc(t)
	shell := Cible{BoitierID: 1, Boitier: "Relais-01", Type: "shell"}
	for i, c := range []struct{ raison, attendu string }{
		{agentproto.RaisonFinFlux, "Shell terminé"},
		{"boîtier déconnecté", "Connexion au boîtier perdue"},
	} {
		cl, err := b.salles.Rejoindre(shell, lea, "fr", 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		f, _ := b.shell(i)
		f.finir(c.raison)
		var fin etatJSON
		json.Unmarshal(attendre(t, cl, func(e Envoi) bool { return !e.Binaire && strings.Contains(string(e.Donnees), `"fin"`) }).Donnees, &fin)
		if fin.Raison != c.attendu {
			t.Errorf("%q : %q", c.raison, fin.Raison)
		}
	}
}
