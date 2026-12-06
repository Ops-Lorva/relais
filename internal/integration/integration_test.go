package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/boitiers"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/passerelle"
	"github.com/Ops-Lorva/relais/internal/sessions"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/web"
)

var (
	cleA = []byte("relais-cle-de-test-32-octets-ok!")
	cleB = []byte("autre-cle-de-test-32-octets-ok!!")
)

const mdpAdmin = "mot-de-passe-de-bruno"

// --- Hub ---

// hub est un hub complet servi sur un vrai port local.
type hub struct {
	D     *app.Deps
	P     *passerelle.Passerelle
	URL   string // http://127.0.0.1:port
	Jeton string // jeton d'installation, sur une base sans utilisateur

	srv      *httptest.Server
	ecouteur *ecouteur
	arrete   bool
}

// demarrerHub démarre le hub sur le dossier de données avec la clé, comme
// relais-hub serve : témoin de clé créé ou vérifié (jamais réécrit),
// sessions laissées ouvertes marquées interrompues, passerelle branchée,
// jeton d'installation tiré. adresse vide : un port libre.
func demarrerHub(t *testing.T, donnees string, cle []byte, adresse string) (*hub, error) {
	t.Helper()
	ctx := context.Background()
	if adresse == "" {
		adresse = "127.0.0.1:0"
	}
	l, err := net.Listen("tcp", adresse)
	if err != nil {
		return nil, err
	}
	e := &ecouteur{Listener: l}
	base := "http://" + l.Addr().String()

	cles, err := chiffrement.NouveauTrousseau(cle)
	if err != nil {
		l.Close()
		return nil, err
	}
	db, err := store.Ouvrir(ctx, filepath.Join(donnees, "relais.db"))
	if err != nil {
		l.Close()
		return nil, err
	}
	if err := verifierTemoin(ctx, db, cles); err != nil {
		db.Close()
		l.Close()
		return nil, err
	}
	d := &app.Deps{DB: db, Cles: cles, Evenements: evenements.NouveauBus(), Cfg: app.Config{
		Ecoute:         l.Addr().String(),
		EcouteAgents:   l.Addr().String(),
		Donnees:        donnees,
		URLAgent:       base + "/agent/v1",
		TailleMaxEnvoi: 4294967296,
		SourceCle:      "env",
		Cle:            cle,
	}}
	if _, err := sessions.MarquerInterrompues(ctx, d); err != nil {
		db.Close()
		l.Close()
		return nil, err
	}
	p := passerelle.New(d)
	d.Agents = p
	ui.CompterBoitiers = boitiers.Compteur(d)

	h := &hub{D: d, P: p, URL: base, ecouteur: e}
	if h.Jeton, err = preparerInstallation(ctx, d); err != nil {
		db.Close()
		l.Close()
		return nil, err
	}
	h.srv = httptest.NewUnstartedServer(web.Nouveau(d, p))
	h.srv.Listener = e
	h.srv.Start()
	t.Cleanup(h.couper)
	return h, nil
}

// verifierTemoin reprend la vérification de relais-hub (cmd/relais-hub,
// paquet main, non importable) : témoin posé sur une base neuve, vérifié
// sinon, sans jamais être réécrit.
func verifierTemoin(ctx context.Context, db *sql.DB, cles *chiffrement.Trousseau) error {
	var temoin []byte
	err := db.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin)
	if errors.Is(err, sql.ErrNoRows) {
		if temoin, err = cles.Temoin(); err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, `INSERT INTO meta (cle, valeur) VALUES ('temoin', ?)`, temoin)
		return err
	}
	if err != nil {
		return err
	}
	return cles.VerifierTemoin(temoin)
}

var reJetonInstallation = regexp.MustCompile(`jeton d'installation : (\S+)`)

// preparerInstallation appelle auth.PreparerInstallation et relève dans
// le journal le jeton qu'il y écrit, comme l'admin dans les logs.
func preparerInstallation(ctx context.Context, d *app.Deps) (string, error) {
	var b bytes.Buffer
	avant := log.Writer()
	log.SetOutput(io.MultiWriter(avant, &b))
	err := auth.PreparerInstallation(ctx, d)
	log.SetOutput(avant)
	if m := reJetonInstallation.FindStringSubmatch(b.String()); m != nil {
		return m[1], err
	}
	return "", err
}

// couper arrête le hub net, comme un processus tué : la base est fermée
// d'abord, rien n'est plus écrit, puis toutes les connexions tombent,
// WebSocket compris.
func (h *hub) couper() {
	if h.arrete {
		return
	}
	h.arrete = true
	h.D.DB.Close()
	h.ecouteur.toutFermer()
	h.srv.Close()
}

// ecouteur garde les connexions acceptées pour pouvoir les couper toutes :
// http.Server.Close ne ferme pas les connexions détournées (WebSocket).
type ecouteur struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (e *ecouteur) Accept() (net.Conn, error) {
	c, err := e.Listener.Accept()
	if err == nil {
		e.mu.Lock()
		e.conns = append(e.conns, c)
		e.mu.Unlock()
	}
	return c, err
}

func (e *ecouteur) toutFermer() {
	e.Listener.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.conns {
		c.Close()
	}
}

// --- Navigateur ---

// navigateur est un client HTTP avec ses cookies, qui ne suit pas les
// redirections : chaque réponse est vérifiée telle quelle.
type navigateur struct {
	t      *testing.T
	base   string
	client *http.Client
	secret string // TOTP inscrit par ce navigateur (base32)
	jeton  string // jeton d'élévation obtenu
	langue string // Accept-Language envoyé, s'il est posé
}

func nouveauNavigateur(t *testing.T, base string) *navigateur {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &navigateur{t: t, base: base, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// reponse est une réponse lue en entier.
type reponse struct {
	Code     int
	Corps    string
	Location string
	Entetes  http.Header
}

func (n *navigateur) faire(req *http.Request) reponse {
	n.t.Helper()
	if n.langue != "" {
		req.Header.Set("Accept-Language", n.langue)
	}
	res, err := n.client.Do(req)
	if err != nil {
		n.t.Fatalf("%s %s : %v", req.Method, req.URL.Path, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		n.t.Fatalf("%s %s : %v", req.Method, req.URL.Path, err)
	}
	return reponse{Code: res.StatusCode, Corps: string(b), Location: res.Header.Get("Location"), Entetes: res.Header}
}

func (n *navigateur) get(chemin string) reponse {
	n.t.Helper()
	req, err := http.NewRequest(http.MethodGet, n.base+chemin, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	return n.faire(req)
}

func (n *navigateur) post(chemin string, f url.Values) reponse {
	n.t.Helper()
	req, err := http.NewRequest(http.MethodPost, n.base+chemin, strings.NewReader(f.Encode()))
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return n.faire(req)
}

// envoyer poste un formulaire multipart : les champs dans l'ordre donné,
// puis le fichier sous le nom de champ fichier.
func (n *navigateur) envoyer(chemin string, champs [][2]string, champFichier, nomFichier string, contenu []byte) reponse {
	n.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, c := range champs {
		mw.WriteField(c[0], c[1])
	}
	fw, err := mw.CreateFormFile(champFichier, nomFichier)
	if err != nil {
		n.t.Fatal(err)
	}
	fw.Write(contenu)
	mw.Close()
	req, err := http.NewRequest(http.MethodPost, n.base+chemin, &b)
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return n.faire(req)
}

// exiger vérifie le code d'une réponse.
func exiger(t *testing.T, quoi string, r reponse, code int) reponse {
	t.Helper()
	if r.Code != code {
		t.Fatalf("%s : code %d, %d attendu\n%s", quoi, r.Code, code, extrait(r.Corps))
	}
	return r
}

func extrait(s string) string {
	if len(s) > 2000 {
		return s[:2000] + "…"
	}
	return s
}

// idDans lit l'identifiant numérique qui suit le préfixe dans s.
func idDans(t *testing.T, s, prefixe string) int64 {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(prefixe) + `(\d+)`).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("%q absent de %q", prefixe, extrait(s))
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	return id
}

var reCode = regexp.MustCompile(`<div class="code">([^<]+)</div>`)

var reLien = regexp.MustCompile(`data-lien>([^<]+)</div>`)

// lienAffiche rend le lien d'invitation affiché sur la fiche du compte.
func lienAffiche(t *testing.T, corps string) string {
	t.Helper()
	m := reLien.FindStringSubmatch(corps)
	if m == nil {
		t.Fatalf("aucun lien d'invitation dans la page\n%s", extrait(corps))
	}
	return html.UnescapeString(m[1])
}

// codeAffiche rend le contenu du premier bloc .code de la page.
func codeAffiche(t *testing.T, corps string) string {
	t.Helper()
	m := reCode.FindStringSubmatch(corps)
	if m == nil {
		t.Fatalf("aucun bloc .code dans la page\n%s", extrait(corps))
	}
	return html.UnescapeString(m[1])
}

// --- Terminal dans le navigateur ---

// terminal est un WebSocket /ws/terminal ouvert par un navigateur.
type terminal struct {
	t  *testing.T
	ws *websocket.Conn

	mu     sync.Mutex
	sortie bytes.Buffer
	etats  []etatSalle
	fin    bool
	lu     chan struct{}
}

type etatSalle struct {
	T           string `json:"t"`
	Clavier     string `json:"clavier"`
	Moi         bool   `json:"moi"`
	Spectateurs int    `json:"spectateurs"`
}

func (n *navigateur) ouvrirTerminal(boitierID int64, port string) (*terminal, *http.Response, error) {
	u := "ws" + strings.TrimPrefix(n.base, "http") + fmt.Sprintf("/ws/terminal?device=%d&port=%s&cols=80&rows=24", boitierID, port)
	ctx, annuler := context.WithTimeout(context.Background(), time.Minute)
	defer annuler()
	ws, res, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPClient: n.client, Subprotocols: []string{"relais", "relais.elevation." + n.elever()}})
	if err != nil {
		return nil, res, err
	}
	tm := &terminal{t: n.t, ws: ws, lu: make(chan struct{}, 1)}
	n.t.Cleanup(func() { ws.CloseNow() })
	go tm.lire()
	return tm, res, nil
}

func (tm *terminal) lire() {
	for {
		typ, b, err := tm.ws.Read(context.Background())
		tm.mu.Lock()
		if err != nil {
			tm.fin = true
		} else if typ == websocket.MessageBinary {
			tm.sortie.Write(b)
		} else {
			var e etatSalle
			if json.Unmarshal(b, &e) == nil && e.T == "etat" {
				tm.etats = append(tm.etats, e)
			}
			if e.T == "fin" {
				tm.fin = true
			}
		}
		tm.mu.Unlock()
		select {
		case tm.lu <- struct{}{}:
		default:
		}
		if err != nil {
			return
		}
	}
}

func (tm *terminal) Sortie() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.sortie.String()
}

func (tm *terminal) dernierEtat() (etatSalle, bool) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if len(tm.etats) == 0 {
		return etatSalle{}, false
	}
	return tm.etats[len(tm.etats)-1], true
}

func (tm *terminal) taper(s string) {
	tm.t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(tm.t))
	defer annuler()
	if err := tm.ws.Write(ctx, websocket.MessageBinary, []byte(s)); err != nil {
		tm.t.Fatalf("frappe : %v", err)
	}
}

func (tm *terminal) fermer() {
	tm.ws.Close(websocket.StatusNormalClosure, "")
}

// --- Parcours communs ---

// installer crée le premier admin avec le jeton d'installation et rend
// son navigateur connecté.
func installer(t *testing.T, h *hub) *navigateur {
	t.Helper()
	admin := nouveauNavigateur(t, h.URL)
	// L'installateur est francophone : le premier compte garde la langue
	// de l'installation, et les autres comptes naissent en français.
	admin.langue = "fr"
	for _, p := range []string{"/", "/devices", "/login"} {
		if r := exiger(t, p+" sans utilisateur", admin.get(p), http.StatusSeeOther); r.Location != "/setup" {
			t.Fatalf("%s renvoie vers %q, /setup attendu", p, r.Location)
		}
	}
	exiger(t, "page d'installation", admin.get("/setup"), http.StatusOK)
	if h.Jeton == "" {
		t.Fatal("aucun jeton d'installation dans le journal")
	}
	r := exiger(t, "installation", admin.post("/setup", url.Values{
		"jeton": {h.Jeton}, "nom": {"Bruno"}, "email": {"bruno@exemple.test"},
		"mot_de_passe": {mdpAdmin}, "confirmation": {mdpAdmin},
	}), http.StatusSeeOther)
	if r.Location != "/devices" {
		t.Fatalf("installation renvoie vers %q", r.Location)
	}
	// Sans second facteur, l'admin doit en inscrire un.
	if r := exiger(t, "parc avant la double authentification", admin.get("/devices"), http.StatusSeeOther); r.Location != "/account/security" {
		t.Fatalf("parc avant la double authentification renvoie vers %q", r.Location)
	}
	admin.inscrireTOTP("bruno@exemple.test")
	// Assistant : réseau du tunnel, puis Wi‑Fi de gestion.
	if r := exiger(t, "parc pendant l'assistant", admin.get("/devices"), http.StatusSeeOther); r.Location != "/setup/network" {
		t.Fatalf("parc pendant l'assistant renvoie vers %q", r.Location)
	}
	r = exiger(t, "réseau du tunnel", admin.post("/setup/network", url.Values{"network": {"10.77.0.0/24"}, "force": {"1"}}), http.StatusSeeOther)
	if r.Location != "/setup/wifi" {
		t.Fatalf("réseau du tunnel renvoie vers %q", r.Location)
	}
	r = exiger(t, "Wi‑Fi de gestion", admin.post("/setup/wifi", url.Values{"wifi_nom": {"Relais"}, "wifi_mdp": {"mot-de-passe-wifi"}}), http.StatusSeeOther)
	if r.Location != "/devices" {
		t.Fatalf("Wi‑Fi de gestion renvoie vers %q", r.Location)
	}
	exiger(t, "parc après installation", admin.get("/devices"), http.StatusOK)
	return admin
}

// connecter ouvre une session par le formulaire de connexion.
func connecter(t *testing.T, h *hub, email, mdp string) *navigateur {
	t.Helper()
	n := nouveauNavigateur(t, h.URL)
	exiger(t, "page de connexion", n.get("/login"), http.StatusOK)
	r := exiger(t, "connexion de "+email, n.post("/login", url.Values{"email": {email}, "mot_de_passe": {mdp}}), http.StatusSeeOther)
	switch r.Location {
	case "/account/security":
		n.inscrireTOTP(email)
	case "/login/verify":
		r = exiger(t, "code de secours de "+email, n.post("/login/verify", url.Values{"code": {codeDeSecours(t, n.base, email)}}), http.StatusSeeOther)
		if r.Location != "/devices" {
			t.Fatalf("second facteur de %s renvoie vers %q", email, r.Location)
		}
	default:
		t.Fatalf("connexion de %s renvoie vers %q", email, r.Location)
	}
	return n
}

// --- Double authentification ---

var (
	reSecret   = regexp.MustCompile(`data-secret="([A-Z2-7]+)"`)
	reConfirme = regexp.MustCompile(`action="(/profile/security/totp/\d+/confirm)"`)
	reSecours  = regexp.MustCompile(`\b[2-9A-HJ-NP-Z]{5}-[2-9A-HJ-NP-Z]{5}\b`)

	// secours garde les codes de secours affichés, par hub et par compte.
	secoursMu sync.Mutex
	secours   = map[string][]string{}
)

// inscrireTOTP inscrit un TOTP depuis /profile/security (inscription
// forcée) et garde son secret et les codes de secours affichés.
func (n *navigateur) inscrireTOTP(email string) {
	n.t.Helper()
	r := exiger(n.t, "inscription TOTP de "+email, n.post("/profile/security/totp", url.Values{"nom": {"téléphone"}}), http.StatusOK)
	m, a := reSecret.FindStringSubmatch(r.Corps), reConfirme.FindStringSubmatch(r.Corps)
	if m == nil || a == nil {
		n.t.Fatalf("inscription TOTP de %s :\n%s", email, extrait(r.Corps))
	}
	n.secret = m[1]
	r = exiger(n.t, "confirmation TOTP de "+email, n.post(a[1], url.Values{"code": {codeTOTP(n.t, n.secret, time.Now())}}), http.StatusOK)
	codes := reSecours.FindAllString(r.Corps, -1)
	if len(codes) != 10 {
		n.t.Fatalf("%d codes de secours pour %s", len(codes), email)
	}
	secoursMu.Lock()
	secours[n.base+" "+email] = codes
	secoursMu.Unlock()
}

// codeDeSecours rend un code de secours encore inutilisé du compte.
func codeDeSecours(t *testing.T, base, email string) string {
	t.Helper()
	secoursMu.Lock()
	defer secoursMu.Unlock()
	l := secours[base+" "+email]
	if len(l) == 0 {
		t.Fatalf("plus de code de secours pour %s", email)
	}
	secours[base+" "+email] = l[1:]
	return l[0]
}

// elever rend un jeton d'élévation, demandé une fois par navigateur avec
// le code TOTP du pas suivant (celui de l'inscription a déjà servi).
func (n *navigateur) elever() string {
	n.t.Helper()
	if n.jeton != "" {
		return n.jeton
	}
	req, err := http.NewRequest(http.MethodPost, n.base+"/auth/elevate",
		strings.NewReader(url.Values{"code": {codeTOTP(n.t, n.secret, time.Now().Add(30*time.Second))}}.Encode()))
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	r := exiger(n.t, "élévation", n.faire(req), http.StatusOK)
	var j struct {
		Jeton string `json:"jeton"`
	}
	if err := json.Unmarshal([]byte(r.Corps), &j); err != nil || j.Jeton == "" {
		n.t.Fatalf("élévation : %q", r.Corps)
	}
	n.jeton = j.Jeton
	return n.jeton
}

// codeTOTP calcule le code TOTP (SHA-1, 6 chiffres, 30 s) à l'instant quand.
func codeTOTP(t *testing.T, secret string, quand time.Time) string {
	t.Helper()
	cle, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	var compteur [8]byte
	binary.BigEndian.PutUint64(compteur[:], uint64(quand.Unix()/30))
	m := hmac.New(sha1.New, cle)
	m.Write(compteur[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(h[o:o+4])&0x7fffffff)%1_000_000)
}

// creerSite crée un site par le formulaire et rend son identifiant.
func creerSite(t *testing.T, admin *navigateur, nom string) int64 {
	t.Helper()
	r := exiger(t, "création du site "+nom, admin.post("/sites/new", url.Values{"nom": {nom}}), http.StatusSeeOther)
	return idDans(t, r.Location, "/sites/")
}

// creerTechnicien crée un technicien limité aux sites donnés et rend son
// navigateur, entré par le lien d'invitation affiché à l'admin (pas de
// SMTP), avec un TOTP inscrit.
func creerTechnicien(t *testing.T, h *hub, admin *navigateur, nom string, sites ...int64) *navigateur {
	t.Helper()
	email := strings.ToLower(nom) + "@exemple.test"
	f := url.Values{"nom": {nom}, "email": {email}, "role": {"technicien"}, "acces": {"certains"}}
	for _, s := range sites {
		f.Add("sites", strconv.FormatInt(s, 10))
	}
	r := exiger(t, "création de "+nom, admin.post("/users", f), http.StatusOK)
	lien := lienAffiche(t, r.Corps)
	i := strings.Index(lien, "/invite/")
	if i < 0 {
		t.Fatalf("lien d'invitation %q", lien)
	}
	n := nouveauNavigateur(t, h.URL)
	exiger(t, "invitation de "+nom, n.get(lien[i:]), http.StatusOK)
	mdp := "mot-de-passe-de-" + strings.ToLower(nom)
	r = exiger(t, "acceptation de "+nom, n.post(lien[i:], url.Values{"mot_de_passe": {mdp}, "confirmation": {mdp}}), http.StatusSeeOther)
	if r.Location != "/account/security" {
		t.Fatalf("acceptation de %s renvoie vers %q", nom, r.Location)
	}
	n.inscrireTOTP(email)
	return n
}

// appairerBoitier demande un code d'appairage par la page d'ajout, lance
// l'agent de test avec ce code et attend le boîtier en ligne.
func appairerBoitier(t *testing.T, h *hub, admin *navigateur, nom string, siteID int64) *agentTest {
	t.Helper()
	exiger(t, "page d'ajout", admin.get("/devices/new"), http.StatusOK)
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{
		"nom": {nom}, "site_id": {strconv.FormatInt(siteID, 10)},
	}), http.StatusOK)
	code := codeAffiche(t, r.Corps)
	if !strings.Contains(r.Corps, "relais-agent appairer --hub "+h.URL+" --insecure-http --code "+code) {
		t.Fatalf("commande d'appairage absente de la page")
	}
	a := lancerAgent(t, h.URL, code)
	if a.Rep.Nom != nom {
		t.Fatalf("boîtier appairé sous le nom %q, %q attendu", a.Rep.Nom, nom)
	}
	attendre(t, nom+" en ligne", func() bool { return h.P.EnLigne(a.Rep.BoitierID) })
	attendre(t, "console1 de "+nom+" signalée", func() bool {
		var n int
		h.D.DB.QueryRow(`SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, a.Rep.BoitierID).Scan(&n)
		return n == 1
	})
	return a
}

// sessionClose attend la session de terminal du boîtier close en base et
// rend son identifiant.
func sessionClose(t *testing.T, d *app.Deps, boitierID int64) int64 {
	t.Helper()
	var id int64
	attendre(t, "session de terminal close", func() bool {
		err := d.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE boitier_id = ? AND fin IS NOT NULL ORDER BY id DESC LIMIT 1`, boitierID).Scan(&id)
		return err == nil
	})
	return id
}

// ouvrirConsole ouvre la console, tape une commande et attend la réponse
// de l'équipement, puis referme : une session enregistrée.
func ouvrirConsole(t *testing.T, h *hub, n *navigateur, a *agentTest, commande string) int64 {
	t.Helper()
	tm, _, err := n.ouvrirTerminal(a.Rep.BoitierID, "console1")
	if err != nil {
		t.Fatalf("console : %v", err)
	}
	tm.taper(commande + "\r")
	a.attendreRecu(t, commande+"\r")
	attendre(t, "SW# dans le navigateur", func() bool { return strings.Contains(tm.Sortie(), "SW#") })
	tm.fermer()
	return sessionClose(t, h.D, a.Rep.BoitierID)
}

// --- Tests ---

func TestBoutEnBout(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	exiger(t, "santé", nouveauNavigateur(t, h.URL).get("/health"), http.StatusOK)

	admin := installer(t, h)
	if r := admin.post("/setup", url.Values{"jeton": {h.Jeton}, "email": {"autre@exemple.test"},
		"mot_de_passe": {mdpAdmin}, "confirmation": {mdpAdmin}}); r.Code != http.StatusForbidden {
		t.Fatalf("jeton d'installation réutilisé : code %d", r.Code)
	}
	clinique := creerSite(t, admin, "Clinique Nord")
	a := appairerBoitier(t, h, admin, "Relais-06", clinique)

	parc := exiger(t, "parc", admin.get("/devices"), http.StatusOK).Corps
	if !regexp.MustCompile(`<span class="dot ok" title="En ligne"></span></td><td><a class="rl" href="/devices/` + strconv.FormatInt(a.Rep.BoitierID, 10) + `">Relais-06</a>`).MatchString(parc) {
		t.Fatalf("Relais-06 pas en ligne dans le parc\n%s", extrait(parc))
	}
	exiger(t, "fiche", admin.get(fmt.Sprintf("/devices/%d", a.Rep.BoitierID)), http.StatusOK)

	// Console : l'admin arrive le premier et a la main, Léa regarde.
	lea := creerTechnicien(t, h, admin, "Léa", clinique)
	tmAdmin, _, err := admin.ouvrirTerminal(a.Rep.BoitierID, "console1")
	if err != nil {
		t.Fatalf("console de l'admin : %v", err)
	}
	attendre(t, "main à l'admin", func() bool { e, ok := tmAdmin.dernierEtat(); return ok && e.Moi })
	tmLea, _, err := lea.ouvrirTerminal(a.Rep.BoitierID, "console1")
	if err != nil {
		t.Fatalf("console de Léa : %v", err)
	}
	attendre(t, "Léa spectatrice", func() bool {
		e, ok := tmLea.dernierEtat()
		return ok && !e.Moi && e.Clavier == "Bruno" && e.Spectateurs == 1
	})
	tmLea.taper("TECH\r")
	tmAdmin.taper("show clock\r")
	a.attendreRecu(t, "show clock\r")
	attendre(t, "SW# chez l'admin", func() bool { return strings.Contains(tmAdmin.Sortie(), "SW#") })
	attendre(t, "SW# chez Léa", func() bool { return strings.Contains(tmLea.Sortie(), "SW#") })
	tmLea.fermer()
	tmAdmin.fermer()
	sessionID := sessionClose(t, h.D, a.Rep.BoitierID)
	if strings.Contains(a.Recu(), "TECH") {
		t.Fatalf("la frappe de la spectatrice a atteint l'équipement : %q", a.Recu())
	}
	var interrompue bool
	var chemin string
	h.D.DB.QueryRow(`SELECT interrompue, chemin FROM sessions_terminal WHERE id = ?`, sessionID).Scan(&interrompue, &chemin)
	if interrompue {
		t.Error("session close normalement marquée interrompue")
	}
	brut, err := os.ReadFile(filepath.Join(h.D.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(brut, []byte("SW#")) || bytes.Contains(brut, []byte("show clock")) {
		t.Error("enregistrement stocké en clair")
	}

	// Relecture.
	liste := exiger(t, "liste des sessions", admin.get("/sessions"), http.StatusOK).Corps
	if !strings.Contains(liste, fmt.Sprintf("/sessions/%d", sessionID)) {
		t.Fatalf("session %d absente de la liste", sessionID)
	}
	exiger(t, "page de relecture", admin.get(fmt.Sprintf("/sessions/%d", sessionID)), http.StatusOK)
	cast := exiger(t, "cast", admin.get(fmt.Sprintf("/sessions/%d/cast", sessionID)), http.StatusOK).Corps
	if !strings.Contains(cast, "SW#") || !strings.HasPrefix(cast, "{") {
		t.Fatalf("cast sans SW# :\n%s", extrait(cast))
	}
	// Léa n'a pas ouvert cette session : sans le droit sessions.toutes,
	// elle ne relit que les siennes.
	exiger(t, "cast pour Léa", lea.get(fmt.Sprintf("/sessions/%d/cast", sessionID)), http.StatusNotFound)

	// Réglages : envoyés au boîtier, acquittés, comptés.
	f := url.Values{
		"wifi_nom": {"Clinique-Gestion"}, "wifi_mdp": {""},
		"web_reseau_client": {"technicien"}, "maj_agent": {"auto"}, "fuseau": {"Europe/Paris"},
		"ntp": {"pool.ntp.org"}, "dns_secours": {"9.9.9.9"},
	}
	exiger(t, "page des réglages", admin.get("/settings/devices"), http.StatusOK)
	exiger(t, "réglages", admin.post("/settings", f), http.StatusSeeOther)
	var version int64
	if err := h.D.DB.QueryRow(`SELECT CAST(valeur AS INTEGER) FROM meta WHERE cle = 'reglages_version'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if r := a.attendreReglages(t, version); r.WifiNom != "Clinique-Gestion" {
		t.Fatalf("réglages reçus : %+v", r)
	}
	stockes, err := os.ReadFile(filepath.Join(a.Dossier, "reglages.json"))
	if err != nil || !strings.Contains(string(stockes), `"wifi_nom": "Clinique-Gestion"`) {
		t.Fatalf("reglages.json : %s %v", stockes, err)
	}
	attendre(t, "Appliqué sur 1 boîtier", func() bool {
		return strings.Contains(admin.get("/settings/devices").Corps, "1 sur 1 boîtier<")
	})

	// Bibliothèque : envoi, puis téléchargement à l'identique.
	r := exiger(t, "dossier", admin.post("/library/folders", url.Values{"parent": {""}, "nom": {"Images Cisco"}}), http.StatusSeeOther)
	dossier := idDans(t, r.Location, "folder=")
	contenu := bytes.Repeat([]byte("image IOS de test\n"), 4096)
	r = exiger(t, "envoi", admin.envoyer("/library/files",
		[][2]string{{"dossier", strconv.FormatInt(dossier, 10)}, {"type", "Image système"}},
		"fichier", "c2960-lanbasek9.bin", contenu), http.StatusSeeOther)
	page := exiger(t, "dossier après envoi", admin.get(r.Location), http.StatusOK).Corps
	fichier := idDans(t, page, `data-sel="`)
	exiger(t, "fiche du fichier", admin.get(fmt.Sprintf("/library/files/%d", fichier)), http.StatusOK)
	r = exiger(t, "téléchargement", admin.get(fmt.Sprintf("/library/files/%d/download", fichier)), http.StatusOK)
	if !bytes.Equal([]byte(r.Corps), contenu) {
		t.Fatalf("fichier téléchargé différent : %d octets, %d attendus", len(r.Corps), len(contenu))
	}
	if !strings.Contains(r.Entetes.Get("Content-Disposition"), "c2960-lanbasek9.bin") {
		t.Errorf("Content-Disposition : %q", r.Entetes.Get("Content-Disposition"))
	}
	exiger(t, "téléchargement par Léa", lea.get(fmt.Sprintf("/library/files/%d/download", fichier)), http.StatusOK)
	exiger(t, "envoi par Léa", lea.envoyer("/library/files",
		[][2]string{{"dossier", strconv.FormatInt(dossier, 10)}}, "fichier", "x.bin", []byte("x")), http.StatusForbidden)

	// Scripts : import d'une archive .zip.
	r = exiger(t, "import du script", admin.envoyer("/scripts", nil, "archive", "reset-poe.zip", archiveScript(t)), http.StatusSeeOther)
	script := idDans(t, r.Location, "/scripts/")
	detail := exiger(t, "détail du script", admin.get(fmt.Sprintf("/scripts/%d", script)), http.StatusOK).Corps
	if !strings.Contains(detail, "Reset ports PoE") {
		t.Fatalf("détail du script :\n%s", extrait(detail))
	}
	if !strings.Contains(exiger(t, "catalogue", lea.get("/scripts"), http.StatusOK).Corps, "Reset ports PoE") {
		t.Error("script absent du catalogue de Léa")
	}
	exiger(t, "réimport", admin.envoyer("/scripts", nil, "archive", "reset-poe.zip", archiveScript(t)), http.StatusConflict)
}

func TestTechnicienRestreint(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	clinique := creerSite(t, admin, "Clinique Nord")
	cabinet := creerSite(t, admin, "Cabinet Est")
	a := appairerBoitier(t, h, admin, "Relais-06", clinique)
	sessionID := ouvrirConsole(t, h, admin, a, "show ver")
	marc := creerTechnicien(t, h, admin, "Marc", cabinet)

	fiche := fmt.Sprintf("/devices/%d", a.Rep.BoitierID)
	cast := fmt.Sprintf("/sessions/%d/cast", sessionID)
	relecture := fmt.Sprintf("/sessions/%d", sessionID)

	// Ce que l'admin voit existe bien.
	exiger(t, "fiche pour l'admin", admin.get(fiche), http.StatusOK)
	exiger(t, "cast pour l'admin", admin.get(cast), http.StatusOK)

	parc := exiger(t, "parc de Marc", marc.get("/devices"), http.StatusOK).Corps
	if strings.Contains(parc, "Relais-06") || strings.Contains(parc, fiche) {
		t.Fatalf("Relais-06 visible par Marc (parc ou baie)\n%s", extrait(parc))
	}
	for _, p := range []string{"/sessions", "/sites"} {
		if c := exiger(t, p+" de Marc", marc.get(p), http.StatusOK).Corps; strings.Contains(c, "Relais-06") || strings.Contains(c, "Clinique Nord") {
			t.Errorf("%s laisse voir le boîtier ou son site à Marc", p)
		}
	}
	for _, p := range []string{fiche, cast, relecture} {
		exiger(t, p+" pour Marc", marc.get(p), http.StatusNotFound)
	}
	if _, res, err := marc.ouvrirTerminal(a.Rep.BoitierID, "console1"); err == nil {
		t.Fatal("console ouverte par Marc")
	} else if res == nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("console pour Marc : %v, 404 attendu", err)
	}
	// Même forgée, l'URL ne lui donne pas non plus un boîtier inexistant.
	exiger(t, "fiche inexistante", marc.get("/devices/999"), http.StatusNotFound)
	var n int
	h.D.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d sessions de terminal, 1 attendue", n)
	}
}

func TestRedemarrage(t *testing.T) {
	donnees := t.TempDir()
	h, err := demarrerHub(t, donnees, cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	clinique := creerSite(t, admin, "Clinique Nord")
	a := appairerBoitier(t, h, admin, "Relais-06", clinique)
	sessionFermee := ouvrirConsole(t, h, admin, a, "show ver")

	// Une console reste ouverte quand le hub s'arrête net.
	tm, _, err := admin.ouvrirTerminal(a.Rep.BoitierID, "console1")
	if err != nil {
		t.Fatal(err)
	}
	tm.taper("show run\r")
	attendre(t, "SW# avant l'arrêt", func() bool { return strings.Contains(tm.Sortie(), "SW#") })
	var enCours int64
	if err := h.D.DB.QueryRow(`SELECT id FROM sessions_terminal WHERE fin IS NULL`).Scan(&enCours); err != nil {
		t.Fatalf("session en cours : %v", err)
	}
	var temoin []byte
	h.D.DB.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&temoin)
	adresse := strings.TrimPrefix(h.URL, "http://")
	h.couper()
	attendre(t, "terminal coupé", func() bool { tm.mu.Lock(); defer tm.mu.Unlock(); return tm.fin })

	// Même base, même clé, même adresse : l'agent revient avec son jeton.
	h2, err := demarrerHub(t, donnees, cleA, adresse)
	if err != nil {
		t.Fatalf("redémarrage : %v", err)
	}
	if h2.Jeton != "" {
		t.Error("jeton d'installation tiré sur un hub déjà installé")
	}
	attendre(t, "Relais-06 reconnecté", func() bool { return h2.P.EnLigne(a.Rep.BoitierID) })
	var boitiers int
	h2.D.DB.QueryRow(`SELECT COUNT(*) FROM boitiers`).Scan(&boitiers)
	if boitiers != 1 {
		t.Fatalf("%d boîtiers après redémarrage, 1 attendu (pas de réappairage)", boitiers)
	}

	// La session web de l'admin a survécu, l'état aussi.
	parc := exiger(t, "parc après redémarrage", admin.get("/devices"), http.StatusOK).Corps
	if !strings.Contains(parc, `<span class="dot ok" title="En ligne"></span></td><td><a class="rl" href="/devices/`+strconv.FormatInt(a.Rep.BoitierID, 10)+`">Relais-06</a>`) {
		t.Fatalf("Relais-06 pas en ligne après redémarrage\n%s", extrait(parc))
	}
	if !strings.Contains(exiger(t, "sites", admin.get("/sites"), http.StatusOK).Corps, "Clinique Nord") {
		t.Error("site perdu au redémarrage")
	}
	connecter(t, h2, "bruno@exemple.test", mdpAdmin)

	// La session close l'est toujours, celle restée ouverte est interrompue.
	var fin sql.NullInt64
	var interrompue bool
	h2.D.DB.QueryRow(`SELECT fin, interrompue FROM sessions_terminal WHERE id = ?`, sessionFermee).Scan(&fin, &interrompue)
	if !fin.Valid || interrompue {
		t.Errorf("session close : fin %v, interrompue %v", fin, interrompue)
	}
	h2.D.DB.QueryRow(`SELECT fin, interrompue FROM sessions_terminal WHERE id = ?`, enCours).Scan(&fin, &interrompue)
	if !fin.Valid || !interrompue {
		t.Fatalf("session laissée ouverte : fin %v, interrompue %v", fin, interrompue)
	}
	exiger(t, "relecture de la session interrompue", admin.get(fmt.Sprintf("/sessions/%d/cast", enCours)), http.StatusOK)
	if c := exiger(t, "relecture de la session close", admin.get(fmt.Sprintf("/sessions/%d/cast", sessionFermee)), http.StatusOK).Corps; !strings.Contains(c, "SW#") {
		t.Errorf("session close illisible après redémarrage :\n%s", extrait(c))
	}

	// La console se rouvre sur le hub redémarré.
	ouvrirConsole(t, h2, admin, a, "show ip int brief")

	// Une autre clé : refus, et le témoin n'est pas touché.
	h2.couper()
	if h3, err := demarrerHub(t, donnees, cleB, ""); !errors.Is(err, chiffrement.ErrMauvaiseCle) {
		if h3 != nil {
			h3.couper()
		}
		t.Fatalf("autre clé : %v, ErrMauvaiseCle attendue", err)
	}
	db, err := store.Ouvrir(context.Background(), filepath.Join(donnees, "relais.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var apres []byte
	db.QueryRow(`SELECT valeur FROM meta WHERE cle = 'temoin'`).Scan(&apres)
	if !bytes.Equal(apres, temoin) {
		t.Fatal("témoin modifié par le démarrage refusé")
	}
}

// archiveScript rend le .zip d'un script valide.
func archiveScript(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, e := range [][2]string{
		{"Reset PoE/relais.yaml", `nom: Reset ports PoE
description: Coupe puis rallume les ports PoE choisis.
version: 0.2.0
public: technicien
besoin: [console]
parametres:
  - id: ports
    type: choix
    source: interfaces
    libelle: Ports
    requis: true
etapes:
  - Équipement détecté
  - Ports coupés
  - Ports rallumés
executable: run.sh
`},
		{"Reset PoE/run.sh", "#!/bin/sh\necho ok\n"},
	} {
		w, err := z.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, e[1])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
