package executions

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Bench users: Léa sees site 1, Marc site 2, Bruno is admin.
var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	bruno = &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin"}
)

// Bench scripts, all signed.
const (
	scriptDiag      = 10 // need aucun, simple parameters, depose
	scriptSauvegard = 11 // need equipement, credential and password
	scriptMaj       = 12 // file filtered ios
	scriptPorts     = 13 // source: script
)

var manifestes = map[int64]string{
	scriptDiag: `nom: Diagnostic
description: Teste le réseau.
version: "1.0.0"
public: client
besoin: [aucun]
depose: true
etapes: [Lien, Passerelle, DNS]
parametres:
  - id: cible
    type: ip
    libelle: Cible
    requis: true
  - id: mode
    type: choix
    options: [rapide, complet]
    defaut: rapide
  - id: detail
    type: case
    libelle: Détail
  - id: profondeur
    type: nombre
    visible_si: detail
    min: 1
    max: 5
executable: run.sh
`,
	scriptSauvegard: `nom: Sauvegarde
version: "2.0.0"
public: technicien
besoin: [equipement]
duree_max: 5m
parametres:
  - id: acces
    type: identifiant
    requis: true
  - id: enable
    type: mot_de_passe
executable: run.sh
`,
	scriptMaj: `nom: Mise à jour
version: "1.0.0"
public: technicien
besoin: [aucun]
parametres:
  - id: image
    type: fichier
    filtre: ios
    requis: true
executable: run.sh
`,
	scriptPorts: `nom: Ports
version: "1.0.0"
public: technicien
besoin: [aucun]
parametres:
  - id: ports
    type: choix
    source: script
    multiple: true
    requis: true
executable: run.sh
`,
}

type banc struct {
	t   *testing.T
	d   *app.Deps
	fa  *apptest.FauxAgents
	mux *http.ServeMux

	mu  sync.Mutex
	evs []evenements.Evenement
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, version_agent, jeton_hash) VALUES (1, 'Relais-01', 1, '0.5.0', '` + store.HashJeton("jeton-1") + `'),
			(2, 'Relais-02', 2, '0.5.0', '` + store.HashJeton("jeton-2") + `'), (3, 'Relais-03', 1, '0.4.2', NULL)`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites, langue) VALUES (1, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0, 'en'),
			(2, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0, 'fr'), (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1, 'fr')`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'sw-coeur'), (1, 'console2', '')`,
		`INSERT INTO archive_equipements (serie, nom, modele, adresse_gestion, boitier_id, site_id) VALUES ('FOC1', 'sw-coeur', 'C9200', '192.0.2.2', 1, 1),
			('FOC2', 'sw-est', 'C9200', '198.51.100.2', 2, 2)`,
		// sw-coeur's address added by hand: declared (an address read, even on
		// the console, no longer is).
		`INSERT INTO archive_equipement_connexions (equipement_id, type, boitier_id, adresse, source, declaree)
			SELECT id, 'ssh', 1, '192.0.2.2', 'manuel', 1 FROM archive_equipements WHERE serie = 'FOC1'`,
		// 0.7 redesign: the vault rule reads connexions_declarees.
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, ajoutee_le) VALUES (1, 'ssh', '192.0.2.2', 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for id, m := range manifestes {
		var slug, version string
		fmt.Sscanf(map[int64]string{scriptDiag: "diagnostic 1.0.0", scriptSauvegard: "sauvegarde 2.0.0", scriptMaj: "maj 1.0.0", scriptPorts: "ports 1.0.0"}[id], "%s %s", &slug, &version)
		nom := strings.TrimPrefix(strings.SplitN(m, "\n", 2)[0], "nom: ")
		public := "technicien"
		if id == scriptDiag {
			public = "client"
		}
		if _, err := d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (?, ?, ?, ?, ?, '', ?, 'brouillon')`,
			id, slug, nom, version, public, m); err != nil {
			t.Fatal(err)
		}
		if _, err := d.DB.Exec(`INSERT INTO signatures (type, objet_id, cle_id, charge_sha256, signature, hors_ligne, signe_le, sha256, taille)
			VALUES ('script', ?, '0123456789abcdef', 'c', 'c2lnbmF0dXJl', 0, 1, ?, 100)`, id, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{t: t, d: d, fa: d.Agents.(*apptest.FauxAgents), mux: http.NewServeMux()}
	d.Evenements.Abonner(func(e evenements.Evenement) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.evs = append(b.evs, e)
	})
	Register(b.mux, d)
	b.fa.Connecter(1)
	b.fa.Connecter(2)
	b.fa.Connecter(3)
	return b
}

// identifiant creates a sealed credential and returns its id.
func (b *banc) identifiant(nom, portee string, site, boitier any, port any, user, mdp string) int64 {
	b.t.Helper()
	u, _ := b.d.Cles.Sceller([]byte(user))
	m, _ := b.d.Cles.Sceller([]byte(mdp))
	res, err := b.d.DB.Exec(`INSERT INTO identifiants (nom, utilisateur, mdp, portee, site_id, boitier_id, port_id, cree_le) VALUES (?, ?, ?, ?, ?, ?, ?, 0)`,
		nom, u, m, portee, site, boitier, port)
	if err != nil {
		b.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (b *banc) hub(u *app.Utilisateur) http.Handler {
	return b.hubSession(b.session(u.ID, "passkey"))
}

func (b *banc) hubSession(c *http.Cookie) http.Handler {
	h := auth.Middleware(b.d, b.mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(c)
		h.ServeHTTP(w, r)
	})
}

func (b *banc) session(id int64, facteur string) *http.Cookie {
	jeton := fmt.Sprintf("session-%d-%s-%d", id, facteur, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), facteur); err != nil {
		b.t.Fatal(err)
	}
	return &http.Cookie{Name: "relais_session", Value: jeton}
}

func servir(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func obtenir(h http.Handler, chemin string) *httptest.ResponseRecorder {
	return servir(h, httptest.NewRequest(http.MethodGet, chemin, nil))
}

func poster(h http.Handler, chemin string, v url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return servir(h, r)
}

// lancer launches the script as u and returns the execution's id.
func (b *banc) lancer(u *app.Utilisateur, boitier, script int64, v url.Values) string {
	b.t.Helper()
	w := poster(b.hub(u), fmt.Sprintf("/devices/%d/scripts/%d", boitier, script), v)
	if w.Code != http.StatusSeeOther {
		b.t.Fatalf("lancer %d : %d %s", script, w.Code, w.Body.String())
	}
	id, ok := strings.CutPrefix(w.Header().Get("Location"), "/executions/")
	if !ok || !agentproto.IDExecutionValide(id) {
		b.t.Fatalf("redirection %q", w.Header().Get("Location"))
	}
	return id
}

// envois returns the sent messages of type t, decoded into T.
func envois[T any](b *banc, t string) []T {
	b.t.Helper()
	var l []T
	for _, e := range b.fa.Envois() {
		if e.Message.Type == t {
			var v T
			if err := e.Message.Lire(&v); err != nil {
				b.t.Fatal(err)
			}
			l = append(l, v)
		}
	}
	return l
}

func (b *banc) recevoir(boitier int64, t string, v any) {
	b.t.Helper()
	m, err := agentproto.Nouveau(t, v)
	if err != nil {
		b.t.Fatal(err)
	}
	b.fa.Recevoir(boitier, m)
}

func (b *banc) etat(id string) string {
	b.t.Helper()
	var e string
	if err := b.d.DB.QueryRow(`SELECT etat FROM executions WHERE id = ?`, id).Scan(&e); err != nil {
		b.t.Fatal(err)
	}
	return e
}

func (b *banc) journal(action string) []string {
	b.t.Helper()
	rows, err := b.d.DB.Query(`SELECT detail FROM journal WHERE action = ? ORDER BY id`, action)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		l = append(l, s)
	}
	return l
}

// evenements waits then returns the published events of type t.
func (b *banc) evenements(t evenements.Type, n int) []evenements.Evenement {
	b.t.Helper()
	limite := time.Now().Add(3 * time.Second)
	for {
		b.mu.Lock()
		var l []evenements.Evenement
		for _, e := range b.evs {
			if e.Type == t {
				l = append(l, e)
			}
		}
		b.mu.Unlock()
		if len(l) >= n || time.Now().After(limite) {
			return l
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type evenementSSE struct{ Nom, Donnee string }

func suivre(t *testing.T, srv *httptest.Server, c *http.Cookie, chemin string) <-chan evenementSSE {
	t.Helper()
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+chemin, nil)
	r.AddCookie(c)
	rep, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if rep.StatusCode != http.StatusOK || !strings.HasPrefix(rep.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("flux : %d %s", rep.StatusCode, rep.Header.Get("Content-Type"))
	}
	ev := make(chan evenementSSE, 64)
	go func() {
		defer rep.Body.Close()
		defer close(ev)
		s := bufio.NewScanner(rep.Body)
		var e evenementSSE
		for s.Scan() {
			l := s.Text()
			switch {
			case l == "":
				if e.Nom != "" {
					ev <- e
				}
				e = evenementSSE{}
			case strings.HasPrefix(l, "event: "):
				e.Nom = l[len("event: "):]
			case strings.HasPrefix(l, "data: "):
				e.Donnee += l[len("data: "):]
			}
		}
	}()
	return ev
}

func attendre(t *testing.T, ev <-chan evenementSSE, nom string) evenementSSE {
	t.Helper()
	limite := time.After(5 * time.Second)
	for {
		select {
		case e, ok := <-ev:
			if !ok {
				t.Fatalf("flux fermé avant %q", nom)
			}
			if e.Nom == nom {
				return e
			}
		case <-limite:
			t.Fatalf("pas d'événement %q", nom)
		}
	}
}

// TestFormulaireRendu: the form follows the manifest (types, defaults,
// visible_si), the destination only appears for depose, the connection
// offers ports, site devices and scan; a port credential is offered.
func TestFormulaireRendu(t *testing.T) {
	b := nouveauBanc(t)
	w := obtenir(b.hub(lea), "/devices/1/scripts/10")
	if w.Code != http.StatusOK {
		t.Fatalf("formulaire : %d %s", w.Code, w.Body.String())
	}
	corps := w.Body.String()
	for _, attendu := range []string{`name="cible"`, `<option value="rapide" selected>`, `type="checkbox" name="detail"`, `type="number" name="profondeur"`,
		`data-visible-si="detail|==|"`, `name="_destination"`, `<option value="site" selected>`, `action="/devices/1/scripts/10"`, "Lien", "Passerelle"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	if strings.Contains(corps, `name="_connexion"`) || strings.Contains(corps, "data-elevation") {
		t.Error("connexion ou élévation pour un script sans équipement")
	}

	cle := b.identifiant("console1-admin", "port", nil, 1, "console1", "admin", "s3cret")
	b.identifiant("site-nord", "site", 1, nil, nil, "op", "x")
	b.identifiant("site-est", "site", 2, nil, nil, "op", "x")
	corps = obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String()
	for _, attendu := range []string{`name="_connexion"`, `value="console:console1"`, `value="ssh:192.0.2.2"`, `name="_connexion__libre"`,
		fmt.Sprintf(`<option value="%d" selected>console1-admin</option>`, cle), "site-nord", `type="password" name="enable"`, "data-elevation"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	for _, refuse := range []string{"site-est", "198.51.100.2", `name="_destination"`} {
		if strings.Contains(corps, refuse) {
			t.Errorf("formulaire avec %q", refuse)
		}
	}
	// Unknown or unsigned script: 404.
	if _, err := b.d.DB.Exec(`INSERT INTO scripts (id, slug, nom, version, public, manifeste, etat) VALUES (20, 'brouillon', 'Brouillon', '1', 'client', ?, 'brouillon')`,
		manifestes[scriptDiag]); err != nil {
		t.Fatal(err)
	}
	if w := obtenir(b.hub(lea), "/devices/1/scripts/20"); w.Code != http.StatusNotFound {
		t.Fatalf("script non signé : %d", w.Code)
	}
	// The box's scripts page and choosing the box from a script.
	corps = obtenir(b.hub(lea), "/devices/1/scripts").Body.String()
	if !strings.Contains(corps, `href="/devices/1/terminal?c=console1&amp;s=11&amp;side=form"`) || strings.Contains(corps, "Brouillon") {
		t.Errorf("page des scripts : %s", corps)
	}
	corps = obtenir(b.hub(lea), "/scripts/10/runs/new").Body.String()
	if !strings.Contains(corps, `href="/devices/1/scripts/10"`) || strings.Contains(corps, "Relais-02") {
		t.Errorf("choix du boîtier : %s", corps)
	}
	corps = obtenir(b.hub(lea), "/scripts/11/runs/new").Body.String()
	if !strings.Contains(corps, `href="/devices/1/terminal?s=11&amp;side=form"`) {
		t.Errorf("choix du boîtier, script d'équipement : %s", corps)
	}
}

// TestLancerSurVersTerminal: "Lancer sur" (box choice) leads to the
// script's panel in the box's terminal, or to its launch form if it does
// not target a device (no console to open); an invisible or unreadable
// box leads nowhere.
func TestLancerSurVersTerminal(t *testing.T) {
	b := nouveauBanc(t)
	w := obtenir(b.hub(lea), "/scripts/11/runs/new?boitier=1")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1/terminal?s=11&side=form" {
		t.Fatalf("boîtier visible : %d %q", w.Code, w.Header().Get("Location"))
	}
	w = obtenir(b.hub(lea), "/scripts/10/runs/new?boitier=1")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/devices/1/scripts/10" {
		t.Fatalf("script sans équipement : %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, v := range []string{"2", "x", "999", "%22%3E"} {
		w = obtenir(b.hub(lea), "/scripts/10/runs/new?boitier="+v)
		if w.Code == http.StatusSeeOther {
			t.Errorf("boitier=%s : redirigé vers %q", v, w.Header().Get("Location"))
		}
	}
	if w = obtenir(b.hub(lea), "/scripts/999/runs/new?boitier=1"); w.Code != http.StatusNotFound {
		t.Errorf("script inconnu : %d", w.Code)
	}
}

// TestFormulaireInvalide: an invalid form launches nothing and is
// redisplayed with its errors, without a password.
func TestFormulaireInvalide(t *testing.T) {
	b := nouveauBanc(t)
	w := poster(b.hub(lea), "/devices/1/scripts/10", url.Values{"cible": {"pas-une-ip"}, "mode": {"rapide"}})
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `value="pas-une-ip"`) {
		t.Fatalf("invalide : %d", w.Code)
	}
	cle := b.identifiant("console1-admin", "port", nil, 1, "console1", "admin", "s3cret")
	w = poster(b.hub(lea), "/devices/1/scripts/11", url.Values{"acces": {fmt.Sprint(cle)}, "enable": {"MotDePasseEnable"}, "_connexion": {"ftp:x"}})
	if w.Code != http.StatusUnprocessableEntity || strings.Contains(w.Body.String(), "MotDePasseEnable") {
		t.Fatalf("invalide : %d, mot de passe réaffiché %v", w.Code, strings.Contains(w.Body.String(), "MotDePasseEnable"))
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("lancé : %+v", l)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM executions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d exécution(s) gardée(s)", n)
	}
}

// TestLancement: execution.lancer carries the signed script, the
// validated parameters, the connection and the destination; the
// executions row (local = 0, hub origin) exists before, so that the box
// can download a script not published on it (decision 6).
func TestLancement(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}, "detail": {"on"}, "profondeur": {"3"}, "_destination": {"bibliotheque"}})
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 {
		t.Fatalf("lancements %+v", l)
	}
	x := l[0]
	if x.ID != id || x.Script.Slug != "diagnostic" || x.Script.Version != "1.0.0" || x.Script.Signature != "c2lnbmF0dXJl" || x.Local ||
		x.Origine != agentproto.OrigineHub || x.UtilisateurID != lea.ID || x.Destination != "bibliotheque" || x.Connexion != "" ||
		x.Params["cible"] != "192.0.2.1" || x.Params["mode"] != "rapide" || x.Params["detail"] != "true" || x.Params["profondeur"] != "3" || len(x.Secrets) != 0 {
		t.Fatalf("lancement %+v", x)
	}
	var local int
	var origine, etat string
	var script int64
	if err := b.d.DB.QueryRow(`SELECT local, origine, script_id, etat FROM executions WHERE id = ? AND boitier_id = 1`, id).Scan(&local, &origine, &script, &etat); err != nil {
		t.Fatal(err)
	}
	if local != 0 || origine != "hub" || script != scriptDiag || etat != EtatEnCours {
		t.Fatalf("ligne : %d %s %d %s", local, origine, script, etat)
	}
	if j := b.journal("executions.audit.started"); len(j) != 1 || !strings.Contains(j[0], id) || !strings.Contains(j[0], "diagnostic") {
		t.Fatalf("journal %q", j)
	}
}

// TestAgentSansScripts: an agent older than 0.5.0 is refused with a clear
// message, nothing is sent.
func TestAgentSansScripts(t *testing.T) {
	b := nouveauBanc(t)
	w := poster(b.hub(lea), "/devices/3/scripts/10", url.Values{"cible": {"192.0.2.1"}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "trop ancien") && !strings.Contains(w.Body.String(), "too old") {
		t.Fatalf("agent ancien : %d %s", w.Code, w.Body.String())
	}
	if len(b.fa.Envois()) != 0 {
		t.Fatalf("envois %+v", b.fa.Envois())
	}
	b.fa.Deconnecter(1)
	if w := poster(b.hub(lea), "/devices/1/scripts/10", url.Values{"cible": {"192.0.2.1"}}); w.Code != http.StatusConflict {
		t.Fatalf("hors ligne : %d", w.Code)
	}
}

// TestSecretsJamaisGardes: credential and password only go out in
// Secrets; neither the database, nor the log, nor the kept output, nor
// the page contain them.
func TestSecretsJamaisGardes(t *testing.T) {
	b := nouveauBanc(t)
	cle := b.identifiant("console1-admin", "port", nil, 1, "console1", "admin-secret", "MdpCoffre42")
	id := b.lancer(lea, 1, scriptSauvegard, url.Values{"acces": {fmt.Sprint(cle)}, "enable": {"EnableSecret99"}, "_connexion": {"console:console1"}})
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 {
		t.Fatalf("lancements %+v", l)
	}
	s := l[0].Secrets
	if s["RELAIS_ACCES_USER"] != "admin-secret" || s["RELAIS_ACCES_PASS"] != "MdpCoffre42" || s["RELAIS_PARAM_ENABLE"] != "EnableSecret99" || len(s) != 3 {
		t.Fatalf("secrets %v", s)
	}
	if _, ok := l[0].Params["enable"]; ok || l[0].Connexion != "console:console1" {
		t.Fatalf("paramètres %v connexion %q", l[0].Params, l[0].Connexion)
	}
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"login ●●●●", "ok"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 0})

	secrets := []string{"admin-secret", "MdpCoffre42", "EnableSecret99"}
	for _, table := range []string{"executions", "journal"} {
		rows, err := b.d.DB.Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			v := make([]any, len(cols))
			p := make([]any, len(cols))
			for i := range v {
				p[i] = &v[i]
			}
			rows.Scan(p...)
			ligne := fmt.Sprint(v...)
			for _, x := range secrets {
				if strings.Contains(ligne, x) {
					t.Errorf("%s contient %q : %s", table, x, ligne)
				}
			}
		}
		rows.Close()
	}
	filepath.WalkDir(b.d.Cfg.Donnees, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			c, _ := os.ReadFile(p)
			for _, x := range append(secrets, "login") {
				if strings.Contains(string(c), x) {
					t.Errorf("%s contient %q en clair", p, x)
				}
			}
		}
		return nil
	})
	if j := b.journal("journal.credential_used"); len(j) != 1 || j[0] != "console1-admin" {
		t.Fatalf("journal de l'identifiant %q", j)
	}
	corps := obtenir(b.hub(lea), "/executions/"+id).Body.String()
	for _, x := range secrets {
		if strings.Contains(corps, x) {
			t.Errorf("page avec %q", x)
		}
	}
	if !strings.Contains(corps, "login ●●●●") || !strings.Contains(corps, "console1-admin") {
		t.Errorf("page sans la sortie gardée ou l'identifiant : %s", corps)
	}
}

// TestIdentifiantHorsChoix: a credential of another site, or of another
// port, is refused: Secrets does not check it.
func TestIdentifiantHorsChoix(t *testing.T) {
	b := nouveauBanc(t)
	autreSite := b.identifiant("est", "site", 2, nil, nil, "u", "p")
	autrePort := b.identifiant("console2-admin", "port", nil, 1, "console2", "u", "p")
	for _, cas := range []struct {
		u   *app.Utilisateur
		cle int64
	}{{lea, autreSite}, {bruno, autreSite}, {lea, autrePort}} {
		w := poster(b.hub(cas.u), "/devices/1/scripts/11", url.Values{"acces": {fmt.Sprint(cas.cle)}, "_connexion": {"console:console1"}})
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s, identifiant %d : %d", cas.u.Nom, cas.cle, w.Code)
		}
	}
	if len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)) != 0 || len(b.journal("journal.credential_used")) != 0 {
		t.Fatal("identifiant hors choix utilisé")
	}
}

// TestElevation: a script that reaches a device requires elevation.
func TestElevation(t *testing.T) {
	b := nouveauBanc(t)
	cle := b.identifiant("g", "site", 1, nil, nil, "u", "p")
	h := b.hubSession(b.session(lea.ID, "totp"))
	w := poster(h, "/devices/1/scripts/11", url.Values{"acces": {fmt.Sprint(cle)}, "_connexion": {"console:console1"}})
	if w.Code != http.StatusForbidden && w.Code != http.StatusOK {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)) != 0 {
		t.Fatal("lancé sans élévation")
	}
	// A script without a device or a credential does not ask for it.
	if w := poster(h, "/devices/1/scripts/10", url.Values{"cible": {"192.0.2.1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("diagnostic : %d", w.Code)
	}
}

// TestFichierPrepareAvant: a file parameter is checked (FichierVisible),
// prepared on the box, and execution.lancer only waits for fichier.pret;
// a file from an invisible site folder is refused.
func TestFichierPrepareAvant(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO dossiers (id, parent_id, nom, cree_le) VALUES (1, NULL, 'Cisco', 0)`,
		`INSERT INTO dossiers (id, parent_id, nom, site_id, cree_le) VALUES (2, NULL, '', 2, 0)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, chemin) VALUES (5, 1, 'c9200.bin', 900, 'x', 'abc', 'ios', 'bibliotheque/5'),
			(6, 2, 'est.bin', 10, 'x', 'def', 'ios', 'bibliotheque/6'), (7, 1, 'notes.txt', 10, 'x', 'ghi', 'doc', 'bibliotheque/7')`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	corps := obtenir(b.hub(lea), "/devices/1/scripts/12").Body.String()
	if !strings.Contains(corps, "c9200.bin") || strings.Contains(corps, "est.bin") || strings.Contains(corps, "notes.txt") {
		t.Fatalf("fichiers proposés : %s", corps)
	}
	if w := poster(b.hub(lea), "/devices/1/scripts/12", url.Values{"image": {"6"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("fichier invisible : %d", w.Code)
	}
	if n := len(envois[agentproto.FichierPreparer](b, agentproto.TFichierPreparer)); n != 0 {
		t.Fatalf("%d préparation(s) d'un fichier refusé", n)
	}
	id := b.lancer(lea, 1, scriptMaj, url.Values{"image": {"5"}})
	if p := envois[agentproto.FichierPreparer](b, agentproto.TFichierPreparer); len(p) != 1 || p[0].ID != 5 {
		t.Fatalf("préparations %+v", p)
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 || b.etat(id) != EtatPreparation {
		t.Fatalf("lancé avant fichier.pret : %+v, %s", l, b.etat(id))
	}
	b.recevoir(2, agentproto.TFichierPret, agentproto.FichierPret{ID: 5}) // other box: nothing
	if len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)) != 0 {
		t.Fatal("lancé par le fichier d'un autre boîtier")
	}
	b.recevoir(1, agentproto.TFichierPret, agentproto.FichierPret{ID: 5, Nom: "c9200.bin"})
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].Params["image"] != "c9200.bin" || l[0].Params["image_md5"] != "abc" || l[0].Params["image_taille"] != "900" || b.etat(id) != EtatEnCours {
		t.Fatalf("lancement %+v, %s", l, b.etat(id))
	}

	// A file in error closes the execution.
	id = b.lancer(lea, 1, scriptMaj, url.Values{"image": {"5"}})
	b.recevoir(1, agentproto.TFichierErreur, agentproto.FichierErreur{ID: 5, Raison: "place insuffisante"})
	if b.etat(id) != EtatEchec {
		t.Fatalf("état %s", b.etat(id))
	}
}

// TestFichierSensibleEleve: a file from a sensitive folder passed as a
// parameter requires elevation, even for a script that does not ask for
// it; it only goes to a box of its site, and the sending is logged.
func TestFichierSensibleEleve(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO dossiers (id, parent_id, nom, site_id, cree_le) VALUES (3, NULL, '', 1, 0), (2, NULL, '', 2, 0)`,
		`INSERT INTO dossiers (id, parent_id, nom, site_id, cree_le, sensible) VALUES (4, 3, 'Configurations', 1, 0, 1), (6, 2, 'Configurations', 2, 0, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, chemin) VALUES (8, 4, 'sw-coeur.cfg', 10, 'x', 'abc', 'ios', 'bibliotheque/8'),
			(9, 6, 'sw-est.cfg', 10, 'x', 'def', 'ios', 'bibliotheque/9')`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	totp := b.hubSession(b.session(lea.ID, "totp"))
	if w := poster(totp, "/devices/1/scripts/12", url.Values{"image": {"8"}}); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if n := len(envois[agentproto.FichierPreparer](b, agentproto.TFichierPreparer)); n != 0 {
		t.Fatalf("%d préparation(s) sans élévation", n)
	}
	if w := poster(b.hub(bruno), "/devices/1/scripts/12", url.Values{"image": {"9"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("fichier sensible d'un autre site : %d", w.Code)
	}
	if n := len(envois[agentproto.FichierPreparer](b, agentproto.TFichierPreparer)); n != 0 {
		t.Fatalf("%d préparation(s) vers un autre site", n)
	}
	b.lancer(lea, 1, scriptMaj, url.Values{"image": {"8"}})
	if p := envois[agentproto.FichierPreparer](b, agentproto.TFichierPreparer); len(p) != 1 || p[0].ID != 8 {
		t.Fatalf("préparations %+v", p)
	}
	if j := b.journal("library.audit.sensitive_sent"); len(j) != 1 {
		t.Fatalf("journal : %q", j)
	}
}

// TestConfigSansSiteNonProposee: a configuration of a box without a site
// (sensitive folder without a site) is only offered to admins.
func TestConfigSansSiteNonProposee(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO dossiers (id, parent_id, nom, cree_le) VALUES (1, NULL, 'Résultats', 0)`,
		`INSERT INTO dossiers (id, parent_id, nom, cree_le, sensible) VALUES (5, 1, 'Configurations', 0, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, chemin) VALUES (8, 5, 'sw-orphelin.cfg', 10, 'x', 'abc', 'ios', 'bibliotheque/8')`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if corps := obtenir(b.hub(lea), "/devices/1/scripts/12").Body.String(); strings.Contains(corps, "sw-orphelin.cfg") {
		t.Error("configuration sans site proposée à un technicien")
	}
	if corps := obtenir(b.hub(bruno), "/devices/1/scripts/12").Body.String(); !strings.Contains(corps, "sw-orphelin.cfg") {
		t.Error("configuration sans site absente pour l'admin")
	}
}

// TestSuiviDirect: steps, lines and end relayed over SSE; the output is
// kept encrypted and read back on the page.
func TestSuiviDirect(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	c := b.session(lea.ID, "passkey")
	srv := httptest.NewServer(b.hubSession(c))
	defer srv.Close()
	ev := suivre(t, srv, c, "/executions/"+id+"/events")
	b.recevoir(1, agentproto.TExecutionEtat, agentproto.ExecutionEtat{ID: id, Etape: 1, Statut: agentproto.StatutOK, Message: "eth0 up"})
	b.recevoir(2, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"intrus"}})
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"ping 192.0.2.1", "64 octets\r\nde 192.0.2.1"}})
	e := attendre(t, ev, "etape")
	var et struct {
		Etape           int
		Statut, Message string
	}
	json.Unmarshal([]byte(e.Donnee), &et)
	if et.Etape != 1 || et.Statut != "ok" || et.Message != "eth0 up" {
		t.Fatalf("étape %+v", e)
	}
	var lignes []string
	for len(lignes) < 3 {
		lignes = append(lignes, attendre(t, ev, "ligne").Donnee)
	}
	if lignes[0] != "ping 192.0.2.1" || lignes[2] != "de 192.0.2.1" {
		t.Fatalf("lignes %q", lignes)
	}
	// Encrypted line while the execution runs: not yet on disk.
	b.recevoir(1, agentproto.TExecutionEtat, agentproto.ExecutionEtat{ID: id, Etape: 2, Statut: agentproto.StatutKO, Message: "pas de passerelle"})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 2, DerniereErreur: "passerelle muette", Debut: 100, Fin: 160})
	attendre(t, ev, "fin")
	var etat, erreur, sortie, etapes string
	var code int
	if err := b.d.DB.QueryRow(`SELECT etat, code, derniere_erreur, sortie, etapes FROM executions WHERE id = ?`, id).Scan(&etat, &code, &erreur, &sortie, &etapes); err != nil {
		t.Fatal(err)
	}
	if etat != EtatEchec || code != 2 || erreur != "passerelle muette" || !strings.Contains(etapes, "pas de passerelle") {
		t.Fatalf("fin : %s %d %q %s", etat, code, erreur, etapes)
	}
	brut, err := os.ReadFile(filepath.Join(b.d.Cfg.Donnees, sortie))
	if err != nil || strings.Contains(string(brut), "ping") {
		t.Fatalf("sortie en clair ou absente : %v", err)
	}
	corps := obtenir(b.hub(lea), "/executions/"+id).Body.String()
	for _, attendu := range []string{"ping 192.0.2.1", "de 192.0.2.1", "passerelle muette", `class="dot ok"`, `class="dot ko"`, "Passerelle", "DNS"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(corps, "intrus") {
		t.Error("ligne d'un autre boîtier gardée")
	}
	// A finished execution returns "fin" at once.
	attendre(t, suivre(t, srv, c, "/executions/"+id+"/events"), "fin")
}

// TestRafaleAvantFin: output, step then end arrived in one go, in order
// (QA 0.5.0): nothing is lost; a line arrived after the end is ignored.
func TestRafaleAvantFin(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"r-un"}})
	b.recevoir(1, agentproto.TExecutionEtat, agentproto.ExecutionEtat{ID: id, Etape: 1, Statut: agentproto.StatutOK, Message: "vu"})
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"r-deux"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 0})
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"r-tardive"}})
	var etat, etapes, sortie string
	if err := b.d.DB.QueryRow(`SELECT etat, etapes, IFNULL(sortie, '') FROM executions WHERE id = ?`, id).Scan(&etat, &etapes, &sortie); err != nil {
		t.Fatal(err)
	}
	if etat != EtatOK || !strings.Contains(etapes, `"vu"`) || sortie == "" {
		t.Fatalf("fin : %s %s %q", etat, etapes, sortie)
	}
	corps := obtenir(b.hub(lea), "/executions/"+id).Body.String()
	for _, attendu := range []string{"r-un", "r-deux"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(corps, "r-tardive") {
		t.Error("ligne reçue après la fin gardée")
	}
}

// TestAnnuler: "Annuler" sends execution.annuler; end -1 gives the
// cancelled state, without a failure event.
func TestAnnuler(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	if w := poster(b.hub(marc), "/executions/"+id+"/cancel", nil); w.Code != http.StatusNotFound {
		t.Fatalf("annulation par Marc : %d", w.Code)
	}
	if w := poster(b.hub(lea), "/executions/"+id+"/cancel", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("annulation : %d", w.Code)
	}
	if a := envois[agentproto.ExecutionAnnuler](b, agentproto.TExecutionAnnuler); len(a) != 1 || a[0].ID != id {
		t.Fatalf("annulations %+v", a)
	}
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: agentproto.CodeAnnulee})
	if b.etat(id) != EtatAnnulee {
		t.Fatalf("état %s", b.etat(id))
	}
	if w := poster(b.hub(lea), "/executions/"+id+"/cancel", nil); w.Code != http.StatusConflict {
		t.Fatalf("annulation d'une exécution finie : %d", w.Code)
	}
	if len(b.journal("executions.audit.cancelled")) != 1 {
		t.Fatal("annulation non journalisée")
	}
	if e := b.evenements(evenements.ExecutionEchec, 1); len(e) != 0 {
		t.Fatalf("échec signalé : %+v", e)
	}
}

// TestHistoriqueFiltres: /executions lists the visible executions,
// filtered by box, script, user and state; the reported local executions
// appear there.
func TestHistoriqueFiltres(t *testing.T) {
	b := nouveauBanc(t)
	a := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: a, Code: 0})
	c := b.lancer(bruno, 1, scriptPorts, url.Values{"ports": {"Gi1/0/1"}})
	d := b.lancer(marc, 2, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-0123456789ab", Slug: "diagnostic", Version: "1.0.0", Technicien: "julien",
		Origine: agentproto.OrigineWeb, Params: map[string]string{"cible": "192.0.2.9"}, Lignes: []string{"hors ligne"}, Debut: 50, Fin: 60, Code: 0})

	ids := func(chemin string, u *app.Utilisateur) []string {
		corps := obtenir(b.hub(u), chemin).Body.String()
		var l []string
		for _, id := range []string{a, c, d, "l-0123456789ab"} {
			if strings.Contains(corps, `href="/executions/`+id+`"`) {
				l = append(l, id)
			}
		}
		return l
	}
	for _, cas := range []struct {
		u       *app.Utilisateur
		chemin  string
		attendu []string
	}{
		{lea, "/executions", []string{a, c, "l-0123456789ab"}},
		{marc, "/executions", []string{d}},
		{bruno, "/executions", []string{a, c, d, "l-0123456789ab"}},
		{bruno, "/executions?device=2", []string{d}},
		{bruno, "/executions?script=13", []string{c}},
		{bruno, "/executions?user=1", []string{a}},
		{bruno, "/executions?state=ok", []string{a, "l-0123456789ab"}},
		{bruno, "/executions?state=encours&device=1", []string{c}},
	} {
		if got := ids(cas.chemin, cas.u); strings.Join(got, ",") != strings.Join(cas.attendu, ",") {
			t.Errorf("%s %s : %v, attendu %v", cas.u.Nom, cas.chemin, got, cas.attendu)
		}
	}
	corps := obtenir(b.hub(lea), "/executions/l-0123456789ab").Body.String()
	if !strings.Contains(corps, "julien") || !strings.Contains(corps, "hors ligne") {
		t.Errorf("exécution locale : %s", corps)
	}
	// Repeated report: a single row.
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-0123456789ab", Slug: "diagnostic", Origine: agentproto.OrigineWeb})
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM executions WHERE id = 'l-0123456789ab'`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d lignes", n)
	}
}

// TestListerSource: the form page sends lister, waits for the list and
// renders it; without an answer, "Relire" is offered.
func TestListerSource(t *testing.T) {
	b := nouveauBanc(t)
	delaiListe = 200 * time.Millisecond
	t.Cleanup(func() { delaiListe = 10 * time.Second })
	go func() {
		for i := 0; i < 200; i++ {
			if l := envois[agentproto.Lister](b, agentproto.TListerValeurs); len(l) == 1 {
				b.recevoir(1, agentproto.TListe, agentproto.Liste{ID: l[0].ID, Valeurs: []json.RawMessage{
					json.RawMessage(`"Gi1/0/1"`), json.RawMessage(`{"valeur":"Gi1/0/2","libelle":"Gi1/0/2 · imprimante","groupe":"PoE"}`)}})
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	delaiListe = 5 * time.Second
	corps := obtenir(b.hub(lea), "/devices/1/scripts/13").Body.String()
	l := envois[agentproto.Lister](b, agentproto.TListerValeurs)
	if len(l) != 1 || l[0].Script != "ports" || l[0].Version != "1.0.0" || l[0].Champ != "ports" {
		t.Fatalf("lister %+v", l)
	}
	for _, attendu := range []string{`<option value="Gi1/0/1">Gi1/0/1</option>`, `<optgroup label="PoE"><option value="Gi1/0/2">Gi1/0/2 · imprimante</option>`, "multiple"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("formulaire sans %q", attendu)
		}
	}
	// List kept: no new read, and launch accepted.
	obtenir(b.hub(lea), "/devices/1/scripts/13")
	if n := len(envois[agentproto.Lister](b, agentproto.TListerValeurs)); n != 1 {
		t.Fatalf("%d lectures", n)
	}
	id := b.lancer(lea, 1, scriptPorts, url.Values{"ports": {"Gi1/0/1", "Gi1/0/2"}})
	if x := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(x) != 1 || x[0].ID != id || x[0].Params["ports"] != "Gi1/0/1 Gi1/0/2" {
		t.Fatalf("lancement %+v", x)
	}
	// Relire: new read, without an answer → message and "Relire".
	delaiListe = 50 * time.Millisecond
	corps = obtenir(b.hub(lea), "/devices/1/scripts/13?reload=1").Body.String()
	if n := len(envois[agentproto.Lister](b, agentproto.TListerValeurs)); n != 2 {
		t.Fatalf("%d lectures", n)
	}
	if !strings.Contains(corps, "?reload=1") || !strings.Contains(corps, "10 s") {
		t.Errorf("pas de « Relire » : %s", corps)
	}
}

// TestAutreSite: a technician neither sees, launches, follows nor cancels
// anything on the box of another site.
func TestAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	h := b.hub(marc)
	for _, chemin := range []string{"/devices/1/scripts", "/devices/1/scripts/10", "/executions/" + id, "/executions/" + id + "/events"} {
		if w := obtenir(h, chemin); w.Code != http.StatusNotFound {
			t.Errorf("GET %s : %d", chemin, w.Code)
		}
	}
	if w := poster(h, "/devices/1/scripts/10", url.Values{"cible": {"192.0.2.1"}}); w.Code != http.StatusNotFound {
		t.Errorf("lancement : %d", w.Code)
	}
	if n := len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)); n != 1 {
		t.Fatalf("%d lancements", n)
	}
	// A message from another box for this execution is ignored.
	b.recevoir(2, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 0})
	if b.etat(id) != EtatEnCours {
		t.Fatalf("état %s", b.etat(id))
	}
}

// TestBoitierSansSite: the executions of a box without a site are the
// admin's only, as the box itself (auth.PeutVoirSite): neither listed,
// nor shown, followed, cancelled or downloaded by a technician, even one
// who launched them before the box lost its site.
func TestBoitierSansSite(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	h := b.hub(lea)
	for _, chemin := range []string{"/executions/" + id, "/executions/" + id + "/events", "/executions/" + id + "/files/1"} {
		// A visible execution's events are a stream: bounded here.
		ctx, annuler := context.WithTimeout(context.Background(), 2*time.Second)
		w := servir(h, httptest.NewRequest(http.MethodGet, chemin, nil).WithContext(ctx))
		annuler()
		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s : %d", chemin, w.Code)
		}
	}
	if w := poster(h, "/executions/"+id+"/cancel", nil); w.Code != http.StatusNotFound {
		t.Errorf("annulation : %d", w.Code)
	}
	if corps := obtenir(h, "/executions").Body.String(); strings.Contains(corps, `href="/executions/`+id+`"`) {
		t.Error("exécution listée à Léa")
	}
	if corps := obtenir(h, "/executions").Body.String(); strings.Contains(corps, "Relais-01") {
		t.Error("boîtier sans site proposé au filtre de Léa")
	}
	if w := obtenir(b.hub(bruno), "/executions/"+id); w.Code != http.StatusOK {
		t.Errorf("Bruno : %d", w.Code)
	}
	if corps := obtenir(b.hub(bruno), "/executions").Body.String(); !strings.Contains(corps, `href="/executions/`+id+`"`) {
		t.Error("exécution absente pour Bruno")
	}
}

// TestEchecNotifie: a failure (hub or local execution) publishes
// execution.echec with the execution and the script.
func TestEchecNotifie(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 1, DerniereErreur: "passerelle muette"})
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-00000000000a", Slug: "diagnostic", Version: "1.0.0",
		Origine: agentproto.OrigineSSH, Technicien: "julien", Code: agentproto.CodeDureeMax})
	ok := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: ok, Code: 0})
	e := b.evenements(evenements.ExecutionEchec, 2)
	if len(e) != 2 {
		t.Fatalf("événements %+v", e)
	}
	if e[0].Detail["execution"] != id || e[0].Detail["script"] != "diagnostic 1.0.0" || *e[0].BoitierID != 1 || e[0].Acteur != "Léa" ||
		e[0].Detail["erreur"] != "passerelle muette" {
		t.Fatalf("événement %+v", e[0])
	}
	if e[1].Detail["execution"] != "l-00000000000a" || e[1].Acteur != "julien" {
		t.Fatalf("événement local %+v", e[1])
	}
}

// TestCloreAuDemarrage: a hub execution left in progress by a stopped hub
// is interrupted at restart.
func TestCloreAuDemarrage(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	Register(http.NewServeMux(), b.d)
	if b.etat(id) != EtatInterrompue {
		t.Fatalf("état %s", b.etat(id))
	}
}

// deposer sends a drop as the token's box.
func deposer(h http.Handler, jeton, exec, nom, destination string, corps []byte, sha string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots", strings.NewReader(string(corps)))
	r.RemoteAddr = "203.0.113.7:4000"
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	r.Header.Set(agentproto.EnteteExecution, exec)
	r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
	r.Header.Set(agentproto.EnteteDestination, destination)
	r.Header.Set(agentproto.EnteteSHA256, sha)
	return servir(h, r)
}

func somme(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// TestDepots: codes of HandlerDepots, file kept encrypted, filed in the
// site's folder with the launcher's rights, in their language.
func TestDepots(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}, "_destination": {"bibliotheque"}})
	rapport := []byte("# Rapport\nsw-coeur 192.0.2.2\n")
	for _, cas := range []struct {
		nom                       string
		jeton, exec, fichier, sha string
		corps                     []byte
		code                      int
	}{
		{"sans jeton", "", id, "r.md", somme(rapport), rapport, http.StatusUnauthorized},
		{"id mal formé", "jeton-1", "../x", "r.md", somme(rapport), rapport, http.StatusBadRequest},
		{"nom avec chemin", "jeton-1", id, "../r.md", somme(rapport), rapport, http.StatusBadRequest},
		{"sans empreinte", "jeton-1", id, "r.md", "", rapport, http.StatusBadRequest},
		{"empreinte fausse", "jeton-1", id, "r.md", somme([]byte("x")), rapport, http.StatusBadRequest},
		{"autre boîtier", "jeton-2", id, "r.md", somme(rapport), rapport, http.StatusNotFound},
		{"hub inconnue", "jeton-1", "h-0000000000000000", "r.md", somme(rapport), rapport, http.StatusNotFound},
		{"gardé", "jeton-1", id, "rapport réseau.md", somme(rapport), rapport, http.StatusCreated},
		{"répété", "jeton-1", id, "rapport réseau.md", somme(rapport), rapport, http.StatusCreated},
		{"autre contenu", "jeton-1", id, "rapport réseau.md", somme([]byte("autre")), []byte("autre"), http.StatusConflict},
	} {
		if w := deposer(h, cas.jeton, cas.exec, cas.fichier, "", cas.corps, cas.sha); w.Code != cas.code {
			t.Errorf("%s : %d %s, attendu %d", cas.nom, w.Code, w.Body.String(), cas.code)
		}
	}
	tailleMaxDepot = 8
	if w := deposer(h, "jeton-1", id, "gros.bin", "", rapport, somme(rapport)); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("trop gros : %d", w.Code)
	}
	tailleMaxDepot = agentproto.TailleMaxDepot

	var chemin string
	var fichier *int64
	if err := b.d.DB.QueryRow(`SELECT chemin, fichier_id FROM depots WHERE execution_id = ? AND nom = 'rapport réseau.md'`, id).Scan(&chemin, &fichier); err != nil {
		t.Fatal(err)
	}
	brut, _ := os.ReadFile(filepath.Join(b.d.Cfg.Donnees, chemin))
	if len(brut) == 0 || strings.Contains(string(brut), "Rapport") {
		t.Fatal("dépôt absent ou en clair")
	}
	// Filed in "Results" (Léa's language): the launch's destination.
	if fichier == nil {
		t.Fatal("dépôt non rangé")
	}
	var dossier string
	b.d.DB.QueryRow(`SELECT d.nom FROM fichiers f JOIN dossiers d ON d.id = f.dossier_id WHERE f.id = ?`, *fichier).Scan(&dossier)
	if dossier != "Results" {
		t.Fatalf("rangé dans %q", dossier)
	}
	// Downloadable from the page (elevation: passkey session).
	corps := obtenir(b.hub(lea), "/executions/"+id).Body.String()
	if !strings.Contains(corps, "rapport réseau.md") {
		t.Fatal("dépôt absent de la page")
	}
	var depot int64
	b.d.DB.QueryRow(`SELECT id FROM depots WHERE execution_id = ?`, id).Scan(&depot)
	w := obtenir(b.hub(lea), fmt.Sprintf("/executions/%s/files/%d", id, depot))
	if w.Code != http.StatusOK || w.Body.String() != string(rapport) {
		t.Fatalf("téléchargement : %d %q", w.Code, w.Body.String())
	}
	if w := obtenir(b.hub(marc), fmt.Sprintf("/executions/%s/files/%d", id, depot)); w.Code != http.StatusNotFound {
		t.Fatalf("téléchargement par Marc : %d", w.Code)
	}
	if w := obtenir(b.hubSession(b.session(lea.ID, "totp")), fmt.Sprintf("/executions/%s/files/%d", id, depot)); w.Code == http.StatusOK {
		t.Fatal("téléchargement sans élévation")
	}

	// Local execution still unknown: accepted and kept; known
	// (execution.locale received), filed in the site only (dossier:<id>
	// refused, kept anyway).
	if w := deposer(h, "jeton-1", "l-00000000000f", "c.md", "site", rapport, somme(rapport)); w.Code != http.StatusCreated {
		t.Fatalf("local inconnue : %d", w.Code)
	}
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-0123456789ab", Slug: "diagnostic", Version: "1.0.0",
		UtilisateurID: lea.ID, Origine: agentproto.OrigineWeb, Destination: "site"})
	if w := deposer(h, "jeton-1", "l-0123456789ab", "a.md", "site", rapport, somme(rapport)); w.Code != http.StatusCreated {
		t.Fatalf("local : %d", w.Code)
	}
	if w := deposer(h, "jeton-1", "l-0123456789ab", "b.md", "dossier:1", rapport, somme(rapport)); w.Code != http.StatusCreated {
		t.Fatalf("local dossier : %d", w.Code)
	}
	var site, refuse string
	b.d.DB.QueryRow(`SELECT IFNULL(CAST(f.dossier_id AS TEXT), '') FROM depots p JOIN fichiers f ON f.id = p.fichier_id WHERE p.nom = 'a.md'`).Scan(&site)
	b.d.DB.QueryRow(`SELECT IFNULL(erreur_rangement, '') FROM depots WHERE nom = 'b.md'`).Scan(&refuse)
	var siteDossier int64
	b.d.DB.QueryRow(`SELECT IFNULL(site_id, 0) FROM dossiers WHERE id = ?`, site).Scan(&siteDossier)
	if siteDossier != 1 || refuse != rangementRefuse {
		t.Fatalf("local : site %d, refus %q", siteDossier, refuse)
	}
	if j := b.journal("executions.audit.file_deposited"); len(j) != 4 {
		t.Fatalf("journal %q", j)
	}
}

// TestFiltreIOSImageSysteme: filtre: ios offers the files recorded with
// the library's "Image système" type (same matching as the sources), not
// a file of another type.
func TestFiltreIOSImageSysteme(t *testing.T) {
	b := nouveauBanc(t)
	for _, q := range []string{
		`INSERT INTO dossiers (id, parent_id, nom, cree_le) VALUES (1, NULL, 'Cisco', 0)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, sha512, md5, type, chemin) VALUES
			(5, 1, 'c9200-universalk9.bin', 900, 'x', 'abc', 'Image système', 'bibliotheque/5'),
			(6, 1, 'notes.txt', 10, 'x', 'def', 'Autre', 'bibliotheque/6'),
			(7, 1, 'base.cfg', 10, 'x', 'ghi', 'Configuration', 'bibliotheque/7')`,
	} {
		if _, err := b.d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	corps := obtenir(b.hub(lea), "/devices/1/scripts/12").Body.String()
	if !strings.Contains(corps, "c9200-universalk9.bin") || strings.Contains(corps, "notes.txt") || strings.Contains(corps, "base.cfg") {
		t.Fatalf("fichiers proposés : %s", corps)
	}
}

// TestExecutionsFiltres: /executions is the Executions tab of the Scripts
// section: state chips counted, box, script and launched-by lists sent on
// change; the sheet goes back to the list.
func TestExecutionsFiltres(t *testing.T) {
	b := nouveauBanc(t)
	a := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: a, Code: 0})
	b.lancer(bruno, 1, scriptPorts, url.Values{"ports": {"Gi1/0/1"}})
	b.d.DB.Exec(`UPDATE executions SET connexion = 'shell' WHERE id = ?`, a)
	corps := obtenir(b.hub(bruno), "/executions").Body.String()
	if !strings.Contains(corps, `<th class="hide-s">Connexion</th>`) || !strings.Contains(corps, `<td class="hide-s">Shell du boîtier</td>`) {
		t.Error("liste sans la colonne Connexion")
	}
	for _, attendu := range []string{`href="/scripts"`, `href="/executions" aria-current="page"`, `href="/operations"`,
		`href="/executions?state=ok" aria-pressed="false">Réussi <b>1</b>`, `name="device"`, `name="script"`, `name="user"`, "data-soumettre"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("liste sans %q", attendu)
		}
	}
	corps = obtenir(b.hub(bruno), "/executions?state=ok&device=1").Body.String()
	if !strings.Contains(corps, `href="/executions?device=1&amp;state=ok" aria-pressed="true"`) || !strings.Contains(corps, `<option value="1" selected>`) {
		t.Errorf("filtres non repris :\n%s", corps)
	}
	corps = obtenir(b.hub(lea), "/executions/"+a).Body.String()
	if !strings.Contains(corps, `<div class="crumb"><a href="/executions">`) || !strings.Contains(corps, `id="etapes"`) {
		t.Errorf("fiche :\n%s", corps)
	}
}

// TestBoitierSansSiteNonLancable: a box without a site is the admin's
// only for launching too: neither read for a launch nor offered in the
// boxes' list to a technician.
func TestBoitierSansSiteNonLancable(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := (&hub{d: b.d}).lireBoitier(ctx, lea, 1); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("Léa lit le boîtier sans site : %v", err)
	}
	l, err := boitiersVisibles(ctx, b.d, lea)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range l {
		if x.ID == 1 {
			t.Error("boîtier sans site proposé à Léa")
		}
	}
	if _, err := (&hub{d: b.d}).lireBoitier(ctx, bruno, 1); err != nil {
		t.Errorf("Bruno : %v", err)
	}
	l, _ = boitiersVisibles(ctx, b.d, bruno)
	vu := false
	for _, x := range l {
		vu = vu || x.ID == 1
	}
	if !vu {
		t.Error("boîtier sans site absent pour Bruno")
	}
}

// TestHistoriqueUtilisateursDesactivesApres: the user filter keeps a
// disabled account that launched executions, after the active ones.
func TestHistoriqueUtilisateursDesactivesApres(t *testing.T) {
	b := nouveauBanc(t)
	b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.lancer(bruno, 1, scriptPorts, url.Values{"ports": {"Gi1/0/1"}})
	b.d.DB.Exec(`UPDATE utilisateurs SET nom = 'Aaron', actif = 0, desactive_le = 1 WHERE id = 1`)
	corps := obtenir(b.hub(bruno), "/executions").Body.String()
	corps = corps[strings.Index(corps, `name="user"`):]
	br, a := strings.Index(corps, `<option value="3"`), strings.Index(corps, `<option value="1"`)
	if br < 0 || a < 0 || a < br {
		t.Errorf("Bruno %d, Aaron %d : le désactivé doit suivre les actifs", br, a)
	}
}
