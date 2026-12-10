package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// fauxMoteur is a test scripts engine: it returns its whole list, even in
// client mode (the page's filter is thus tested alone), records the
// requests and replays etapes then lignes at each follow-up.
type fauxMoteur struct {
	mu        sync.Mutex
	liste     []scripts.Script
	demandes  []scripts.Demande
	annulees  []string
	deposes   []string // identifier: content
	acceptees []string // identifier: fingerprint
	cles      []scripts.Cle
	etapes    []agentproto.ExecutionEtat
	lignes    []string
	fin       agentproto.ExecutionFin
	hist      []agentproto.ExecutionLocale
	valeurs   map[string][]json.RawMessage
}

var _ scripts.Moteur = (*fauxMoteur)(nil)

func (f *fauxMoteur) Lister(bool) []scripts.Script { return f.liste }

func (f *fauxMoteur) Lancer(_ context.Context, d scripts.Demande) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// The page erases the secrets once the start has returned: copy.
	d.Secrets = maps.Clone(d.Secrets)
	f.demandes = append(f.demandes, d)
	return "l-1", nil
}

func (f *fauxMoteur) Suivre(id string) (<-chan agentproto.ExecutionEtat, <-chan string, func() agentproto.ExecutionFin, error) {
	if id != "l-1" {
		return nil, nil, nil, scripts.ErrInconnu
	}
	etapes, lignes := make(chan agentproto.ExecutionEtat), make(chan string)
	go func() {
		defer close(lignes)
		defer close(etapes)
		for _, e := range f.etapes {
			etapes <- e
		}
		for _, l := range f.lignes {
			lignes <- l
		}
	}()
	return etapes, lignes, func() agentproto.ExecutionFin { return f.fin }, nil
}

func (f *fauxMoteur) Annuler(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.annulees = append(f.annulees, id)
	return nil
}

func (f *fauxMoteur) Historique() []agentproto.ExecutionLocale { return f.hist }

func (f *fauxMoteur) Valeurs(_ context.Context, slug, version, champ string) ([]json.RawMessage, error) {
	return f.valeurs[slug+"/"+champ], nil
}

func (f *fauxMoteur) DeposerLocal(identifiant string, zip io.Reader) (scripts.Script, error) {
	b, _ := io.ReadAll(zip)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deposes = append(f.deposes, identifiant+" : "+string(b))
	return scripts.Script{Slug: "maison", Version: "0.1", Nom: "Script maison", Public: "technicien", Local: true}, nil
}

func (f *fauxMoteur) ClesEnAttente() []scripts.Cle { return f.cles }

func (f *fauxMoteur) AccepterCle(identifiant, empreinte string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.cles {
		if c.Empreinte == empreinte {
			f.acceptees = append(f.acceptees, identifiant+" : "+empreinte)
			return nil
		}
	}
	return scripts.ErrInconnu
}

func (f *fauxMoteur) lances() []scripts.Demande {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]scripts.Demande(nil), f.demandes...)
}

// Test scripts: two allowed in client mode (diagnosis, port status), four
// not (technician audience, local, credential, password).
var (
	scriptDiagnostic = scripts.Script{Slug: "diagnostic", Version: "1.0", Nom: "Diagnostic", Public: "client",
		Manifeste: manifeste.Manifeste{Nom: "Diagnostic", Public: "client", Besoin: []string{"console"},
			Etapes: []string{"Lire la console", "Analyser"}}}
	scriptEtatPorts = scripts.Script{Slug: "etat-ports", Version: "2.0", Nom: "État des ports", Public: "client",
		Manifeste: manifeste.Manifeste{Nom: "État des ports", Public: "client", Besoin: []string{"aucun"},
			Parametres: []manifeste.Parametre{{ID: "vlan", Type: "vlan", Libelle: "VLAN"}}}}
	scriptTechnicien = scripts.Script{Slug: "vlan-ajout", Version: "1.0", Nom: "Ajouter un VLAN", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Ajouter un VLAN", Public: "technicien", Besoin: []string{"equipement"},
			Parametres: []manifeste.Parametre{{ID: "vlan", Type: "vlan", Libelle: "VLAN", Requis: true}}}}
	scriptLocal = scripts.Script{Slug: "maison", Version: "0.1", Nom: "Script maison", Public: "technicien", Local: true,
		Manifeste: manifeste.Manifeste{Nom: "Script maison", Public: "client", Besoin: []string{"aucun"}}}
	scriptIdentifiant = scripts.Script{Slug: "recuperer-config", Version: "1.2", Nom: "Récupérer la config", Public: "client",
		Manifeste: manifeste.Manifeste{Nom: "Récupérer la config", Public: "client", Besoin: []string{"equipement"}, Depose: true,
			Etapes:     []string{"Connexion", "Lecture"},
			Parametres: []manifeste.Parametre{{ID: "acces", Type: "identifiant", Libelle: "Accès", Requis: true}}}}
	scriptMotDePasse = scripts.Script{Slug: "reinit", Version: "1.0", Nom: "Réinitialiser", Public: "client",
		Manifeste: manifeste.Manifeste{Nom: "Réinitialiser", Public: "client", Besoin: []string{"aucun"},
			Parametres: []manifeste.Parametre{{ID: "nouveau", Type: "mot_de_passe", Libelle: "Nouveau mot de passe", Requis: true},
				{ID: "nom", Type: "texte", Libelle: "Nom", Requis: true}}}}
)

func fauxAvecScripts() (*local.Faux, *fauxMoteur) {
	m := &fauxMoteur{liste: []scripts.Script{scriptDiagnostic, scriptEtatPorts, scriptTechnicien, scriptIdentifiant, scriptMotDePasse, scriptLocal}}
	f := fauxTest()
	f.LesScripts = m
	return f, m
}

// TestLienScriptsNavigation: the local navigation leads to the scripts,
// in client mode as in technician mode.
func TestLienScriptsNavigation(t *testing.T) {
	f, _ := fauxAvecScripts()
	h := Nouveau(f, t.TempDir())
	c := nouveauClient(t, h, "wifi")
	c.langue = "fr"
	contient(t, c.get("/").Body.String(), `href="/scripts">Scripts</a>`)
	contient(t, demander(t, h, "GET", "/reseau", nil, "").Body.String(), `href="/scripts">Scripts</a>`)
	contient(t, demander(t, h, "GET", "/scripts", nil, "").Body.String(), `class="on" aria-current="page" href="/scripts"`)
}

// TestClientFiltre: in client mode, only the scripts published "client"
// without a file, credential or password are offered and can be started;
// the steps are displayed as lights, never the raw output.
func TestClientFiltre(t *testing.T) {
	f, m := fauxAvecScripts()
	m.etapes = []agentproto.ExecutionEtat{{ID: "l-1", Etape: 1, Statut: "ok", Message: "console lue"}}
	m.lignes = []string{"show version", "Cisco IOS XE 17.9"}
	m.fin = agentproto.ExecutionFin{ID: "l-1", Code: 0}
	h := Nouveau(f, t.TempDir())
	c := nouveauClient(t, h, "wifi")
	c.langue = "fr"

	corps := c.get("/scripts").Body.String()
	contient(t, corps, "Diagnostic", "État des ports", `href="/scripts/lancer/diagnostic/1.0"`, `class="btn pri gros"`)
	absent(t, corps, "Ajouter un VLAN", "Récupérer la config", "Réinitialiser", "Script maison",
		`action="/scripts/deposer"`, "/scripts/cles")

	// A script not allowed is neither displayed nor started, even posted by
	// hand.
	for _, chemin := range []string{"/scripts/lancer/vlan-ajout/1.0", "/scripts/lancer/recuperer-config/1.2",
		"/scripts/lancer/reinit/1.0", "/scripts/lancer/maison/0.1?local=1", "/scripts/lancer/inconnu/1.0"} {
		if w := c.get(chemin); w.Code != http.StatusNotFound {
			t.Errorf("GET %s : %d", chemin, w.Code)
		}
		if w := c.post(chemin, url.Values{"vlan": {"20"}, "nom": {"x"}, "nouveau": {"y"}}); w.Code != http.StatusNotFound {
			t.Errorf("POST %s : %d", chemin, w.Code)
		}
	}
	if l := m.lances(); len(l) != 0 {
		t.Fatalf("lancés : %+v", l)
	}

	// An allowed script: big button, started in client mode.
	contient(t, c.get("/scripts/lancer/diagnostic/1.0").Body.String(), `class="btn pri gros"`, "Lire la console")
	w := c.post("/scripts/lancer/diagnostic/1.0", url.Values{})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/scripts/execution/l-1" {
		t.Fatalf("lancement : %d %q", w.Code, w.Header().Get("Location"))
	}
	l := m.lances()
	if len(l) != 1 || l[0].Technicien || l[0].Origine != agentproto.OrigineWeb || l[0].Identifiant != "" || l[0].Slug != "diagnostic" ||
		l[0].Connexion != "console:console1" {
		t.Fatalf("demande : %+v", l)
	}
	// Execution: lights, refreshed, without output.
	var page string
	for range 50 {
		page = c.get("/scripts/execution/l-1").Body.String()
		if strings.Contains(page, `class="dot ok"`) && !strings.Contains(page, `http-equiv="refresh"`) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	contient(t, page, "Lire la console", "Analyser", `class="dot ok"`, `class="dot off"`, "Terminé")
	absent(t, page, "show version", "Cisco IOS", "console lue", "/scripts/flux/", "/scripts/annuler/")
	// Neither stream nor cancellation without a session.
	if w := c.get("/scripts/flux/l-1"); w.Code != http.StatusSeeOther {
		t.Fatalf("flux client : %d", w.Code)
	}
	// An unknown execution or one started by a technician is not shown to the client.
	m.hist = []agentproto.ExecutionLocale{{ID: "l-9", Slug: "vlan-ajout", Version: "1.0", Lignes: []string{"secret de config"}}}
	if w := c.get("/scripts/execution/l-9"); w.Code != http.StatusNotFound {
		t.Fatalf("exécution technicien vue en client : %d", w.Code)
	}
}

// TestExecutionLocale: a technician starts a script from the page; steps
// and output arrive live, the execution can be cancelled, and the action
// is logged.
func TestExecutionLocale(t *testing.T) {
	f, m := fauxAvecScripts()
	m.etapes = []agentproto.ExecutionEtat{{ID: "l-1", Etape: 1, Statut: "ok", Message: "VLAN créé"}}
	m.lignes = []string{"vlan 20", "name clients"}
	m.fin = agentproto.ExecutionFin{ID: "l-1", Code: 0}
	f.EtatBoitier.Reseau.Voisins = []agentproto.Voisin{{Nom: "sw-coeur", Adresse: "192.0.2.2"}}
	h := Nouveau(f, t.TempDir())

	corps := demander(t, h, "GET", "/scripts", nil, "").Body.String()
	contient(t, corps, "Ajouter un VLAN", "Script maison", "local, non signé", `href="/scripts/lancer/maison/0.1?local=1"`,
		"Récupérer la config", `action="/scripts/deposer"`)
	// Form: manifest fields, connection by port or address.
	corps = demander(t, h, "GET", "/scripts/lancer/vlan-ajout/1.0", nil, "").Body.String()
	contient(t, corps, `name="vlan"`, `name="_connexion"`, `value="console:console1"`, `value="ssh:192.0.2.2"`, `name="_connexion__libre"`)
	// Input error: nothing started, value redisplayed.
	w := poster(t, h, "/scripts/lancer/vlan-ajout/1.0", url.Values{"vlan": {"5000"}, "_connexion": {"ssh:192.0.2.2"}})
	if w.Code != http.StatusUnprocessableEntity || len(m.lances()) != 0 {
		t.Fatalf("VLAN 5000 : %d %v", w.Code, m.lances())
	}
	contient(t, w.Body.String(), `value="5000"`, "VLAN entre 1 et 4094")

	w = poster(t, h, "/scripts/lancer/vlan-ajout/1.0", url.Values{"vlan": {"20"}, "_connexion": {"console:console1"}, "_connexion__libre": {"192.0.2.9"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/scripts/execution/l-1" {
		t.Fatalf("lancement : %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	l := m.lances()
	if len(l) != 1 || !l[0].Technicien || l[0].Origine != agentproto.OrigineWeb || l[0].Identifiant != "alice" || l[0].UtilisateurID != 7 ||
		l[0].Params["vlan"] != "20" || l[0].Connexion != "ssh:192.0.2.9" || l[0].Local {
		t.Fatalf("demande : %+v", l)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != "alice scripts.lancer vlan-ajout 1.0" {
		t.Fatalf("journal : %v", j)
	}
	// Local script: started as local.
	if w := poster(t, h, "/scripts/lancer/maison/0.1?local=1", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("local : %d", w.Code)
	}
	if l := m.lances(); len(l) != 2 || !l[1].Local || l[1].Slug != "maison" {
		t.Fatalf("local : %+v", l)
	}

	// Execution page: lights, live output, cancellation.
	contient(t, demander(t, h, "GET", "/scripts/execution/l-1", nil, "").Body.String(),
		`data-flux="/scripts/flux/l-1"`, `/scripts/scripts.js`, `action="/scripts/annuler/l-1"`)
	srv := serveurTechnicien(t, h)
	r, err := http.Get(srv.URL + "/scripts/flux/l-1")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("type %q", r.Header.Get("Content-Type"))
	}
	var recu []string
	s := bufio.NewScanner(r.Body)
	for s.Scan() {
		recu = append(recu, s.Text())
	}
	tout := strings.Join(recu, "\n")
	for _, a := range []string{`"etape":1`, `"statut":"ok"`, `"l":"vlan 20"`, `"l":"name clients"`, `"fin":`} {
		if !strings.Contains(tout, a) {
			t.Fatalf("%q absent du flux :\n%s", a, tout)
		}
	}
	if w := demander(t, h, "GET", "/scripts/flux/inconnu", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("flux inconnu : %d", w.Code)
	}
	if w := poster(t, h, "/scripts/annuler/l-1", nil); w.Code != http.StatusSeeOther || len(m.annulees) != 1 {
		t.Fatalf("annuler : %d %v", w.Code, m.annulees)
	}
	// Finished, it appears in the history with its output.
	m.hist = []agentproto.ExecutionLocale{{ID: "l-7", Slug: "vlan-ajout", Version: "1.0", Technicien: "alice", Origine: "ssh",
		Etapes: []agentproto.ExecutionEtat{{Etape: 1, Statut: "ko", Message: "refusé"}}, Lignes: []string{"% Invalid input"}, Code: 1,
		DerniereErreur: "% Invalid input", Debut: 1796227000, Fin: 1796227005}}
	contient(t, demander(t, h, "GET", "/scripts", nil, "").Body.String(), `href="/scripts/execution/l-7"`)
	contient(t, demander(t, h, "GET", "/scripts/execution/l-7", nil, "").Body.String(), "% Invalid input", `class="dot ko"`, "refusé")
	// Stopped by duree_max: the reason, not "Terminated" a second time.
	m.hist = append(m.hist, agentproto.ExecutionLocale{ID: "l-8", Slug: "vlan-ajout", Version: "1.0", Technicien: "alice", Origine: "ssh",
		Lignes: []string{"Terminated"}, Code: agentproto.CodeDureeMax, DerniereErreur: "Terminated", Debut: 1796227000, Fin: 1796228800})
	corps = demander(t, h, "GET", "/scripts/execution/l-8", nil, "").Body.String()
	contient(t, corps, `<span class="badge ko">Durée maximale dépassée</span>`)
	if strings.Count(corps, "Terminated") != 1 {
		t.Errorf("« Terminated » en double :\n%s", corps)
	}
}

// TestDepotScriptLocal: a technician uploads a script (.zip); without a
// session, nothing is uploaded.
func TestDepotScriptLocal(t *testing.T) {
	f, m := fauxAvecScripts()
	h := Nouveau(f, t.TempDir())
	zip := func(nom string) (*bytes.Buffer, string) {
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		fw, _ := mw.CreateFormFile("archive", nom)
		fw.Write([]byte("PK-contenu"))
		mw.Close()
		return &b, mw.FormDataContentType()
	}
	corps, typ := zip("maison.zip")
	w := demander(t, h, "POST", "/scripts/deposer", corps, typ)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("dépôt : %d %s", w.Code, w.Body.String())
	}
	if len(m.deposes) != 1 || m.deposes[0] != "alice : PK-contenu" {
		t.Fatalf("déposés : %v", m.deposes)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != "alice scripts.deposer maison 0.1" {
		t.Fatalf("journal : %v", j)
	}
	// Without a session: to login, nothing uploaded.
	corps, typ = zip("autre.zip")
	req := httptest.NewRequest("POST", "/scripts/deposer", corps)
	req.Header.Set("Content-Type", typ)
	wc := httptest.NewRecorder()
	h.ServeHTTP(wc, req.WithContext(avecInterface(req.Context(), interfaceWifi)))
	if wc.Code != http.StatusSeeOther || !strings.HasPrefix(wc.Header().Get("Location"), "/connexion") || len(m.deposes) != 1 {
		t.Fatalf("client : %d %q %v", wc.Code, wc.Header().Get("Location"), m.deposes)
	}
}

// TestAccepterCle: the page shows the pending keys with their SHA256
// fingerprint; the technician accepts it, the client does not see it.
func TestAccepterCle(t *testing.T) {
	f, m := fauxAvecScripts()
	m.cles = []scripts.Cle{{ID: "a1b2c3d4e5f60718", Empreinte: "SHA256:q1w2e3r4t5y6u7i8o9p0", Publique: "AAAA", Recue: 1796227000}}
	h := Nouveau(f, t.TempDir())
	contient(t, demander(t, h, "GET", "/scripts", nil, "").Body.String(), `href="/scripts/cles"`, "1 clé en attente")
	corps := demander(t, h, "GET", "/scripts/cles", nil, "").Body.String()
	contient(t, corps, "SHA256:q1w2e3r4t5y6u7i8o9p0", "a1b2c3d4e5f60718", `action="/scripts/cles/accepter"`,
		`name="empreinte" value="SHA256:q1w2e3r4t5y6u7i8o9p0"`)

	if w := poster(t, h, "/scripts/cles/accepter", url.Values{"empreinte": {"SHA256:autre"}}); w.Code != http.StatusUnprocessableEntity || len(m.acceptees) != 0 {
		t.Fatalf("empreinte inconnue : %d %v", w.Code, m.acceptees)
	}
	w := poster(t, h, "/scripts/cles/accepter", url.Values{"empreinte": {"SHA256:q1w2e3r4t5y6u7i8o9p0"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("accepter : %d", w.Code)
	}
	// Accepting here does not count for the agent's updates: the page also
	// gives the root command to run (red team J5).
	contient(t, demander(t, h, "GET", w.Header().Get("Location"), nil, "").Body.String(), "Clé acceptée",
		"sudo relais-agent maj accepter SHA256:q1w2e3r4t5y6u7i8o9p0")
	if len(m.acceptees) != 1 || m.acceptees[0] != "alice : SHA256:q1w2e3r4t5y6u7i8o9p0" {
		t.Fatalf("acceptées : %v", m.acceptees)
	}
	if j := f.Journaux(); len(j) != 1 || j[0] != "alice scripts.accepter_cle SHA256:q1w2e3r4t5y6u7i8o9p0" {
		t.Fatalf("journal : %v", j)
	}
	// Client mode: neither the page nor the acceptance.
	c := nouveauClient(t, h, "wifi")
	absent(t, c.get("/scripts").Body.String(), "SHA256:", "/scripts/cles")
	if w := c.get("/scripts/cles"); w.Code != http.StatusSeeOther {
		t.Fatalf("page client : %d", w.Code)
	}
	if w := c.post("/scripts/cles/accepter", url.Values{"empreinte": {"SHA256:q1w2e3r4t5y6u7i8o9p0"}}); w.Code != http.StatusSeeOther || len(m.acceptees) != 1 {
		t.Fatalf("acceptation client : %d %v", w.Code, m.acceptees)
	}
}

// TestIdentifiantSaisiNonGarde: outside the hub, the credential is typed
// by hand (masked password); it goes into the secrets, never into the
// parameters, is never redisplayed nor kept by the page.
func TestIdentifiantSaisiNonGarde(t *testing.T) {
	f, m := fauxAvecScripts()
	h := Nouveau(f, t.TempDir())
	corps := demander(t, h, "GET", "/scripts/lancer/recuperer-config/1.2", nil, "").Body.String()
	contient(t, corps, `name="acces__user"`, `type="password" name="acces__pass"`, `type="password" name="acces__enable"`,
		`name="_destination"`, `value="site" checked`, `value="bibliotheque"`, `value="aucune"`)
	absent(t, corps, `value="dossier:`)

	// Error (invalid connection): neither the user nor the passwords come back.
	w := poster(t, h, "/scripts/lancer/recuperer-config/1.2", url.Values{"_connexion__libre": {"pas-une-adresse"},
		"acces__user": {"admin-sw"}, "acces__pass": {"Pa55-tres-secret"}, "acces__enable": {"En4ble-secret"}, "_destination": {"site"}})
	if w.Code != http.StatusUnprocessableEntity || len(m.lances()) != 0 {
		t.Fatalf("connexion invalide : %d %v", w.Code, m.lances())
	}
	absent(t, w.Body.String(), "admin-sw", "Pa55-tres-secret", "En4ble-secret")
	// Credential required.
	if w := poster(t, h, "/scripts/lancer/recuperer-config/1.2", url.Values{"_connexion": {"console:console1"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("sans identifiant : %d", w.Code)
	}

	w = poster(t, h, "/scripts/lancer/recuperer-config/1.2", url.Values{"_connexion": {"console:console1"}, "_destination": {"aucune"},
		"acces__user": {"admin-sw"}, "acces__pass": {"Pa55-tres-secret"}, "acces__enable": {"En4ble-secret"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("lancement : %d %s", w.Code, w.Body.String())
	}
	l := m.lances()
	if len(l) != 1 {
		t.Fatalf("%+v", l)
	}
	d := l[0]
	if d.Secrets["RELAIS_ACCES_USER"] != "admin-sw" || d.Secrets["RELAIS_ACCES_PASS"] != "Pa55-tres-secret" || d.Secrets["RELAIS_ACCES_ENABLE"] != "En4ble-secret" ||
		d.Destination != "" {
		t.Fatalf("demande : %+v", d)
	}
	for k, v := range d.Params {
		if strings.Contains(k, "acces") || v == "admin-sw" || v == "Pa55-tres-secret" {
			t.Fatalf("identifiant dans les paramètres : %v", d.Params)
		}
	}
	// A parameter's password: secret too, never redisplayed.
	w = poster(t, h, "/scripts/lancer/reinit/1.0", url.Values{"nouveau": {"Mdp-du-champ"}})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("nom manquant : %d", w.Code)
	}
	absent(t, w.Body.String(), "Mdp-du-champ")
	poster(t, h, "/scripts/lancer/reinit/1.0", url.Values{"nouveau": {"Mdp-du-champ"}, "nom": {"sw1"}})
	l = m.lances()
	if len(l) != 2 || l[1].Secrets["RELAIS_PARAM_NOUVEAU"] != "Mdp-du-champ" || l[1].Params["nouveau"] != "" || l[1].Params["nom"] != "sw1" {
		t.Fatalf("mot de passe : %+v", l[1])
	}
	// Nothing stayed in the page: neither form, nor list, nor execution.
	for _, p := range []string{"/scripts", "/scripts/lancer/recuperer-config/1.2", "/scripts/execution/l-1"} {
		absent(t, demander(t, h, "GET", p, nil, "").Body.String(), "admin-sw", "Pa55-tres-secret", "En4ble-secret", "Mdp-du-champ")
	}
}

// moteurLecteur is a fake engine that keeps an inventory read.
type moteurLecteur struct {
	*fauxMoteur
	lues map[string]scripts.Lecture
}

func (m *moteurLecteur) Lecture(connexion string) (scripts.Lecture, bool) {
	l, ok := m.lues[connexion]
	return l, ok
}

var (
	scriptPoE = scripts.Script{Slug: "poe", Version: "1.0", Nom: "Couper le PoE", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Couper le PoE", Public: "technicien", Besoin: []string{"equipement"},
			Parametres: []manifeste.Parametre{{ID: "ports", Type: "choix", Source: "interfaces", Filtre: "poe", Multiple: true, Requis: true},
				{ID: "vlan", Type: "vlan", Source: "vlans"}}}}
	scriptInventaire = scripts.Script{Slug: "inventaire", Version: "1.2", Nom: "Inventaire", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Inventaire", Public: "technicien", Besoin: []string{"equipement"}, Roles: []string{manifeste.RoleInventaire}}}
)

// TestHorsLigneDerniereLecture: the local page offers the interfaces and
// VLANs of the last inventory read kept by the box for the chosen
// connection, without the hub; beyond 15 min, "Relire" runs the inventory
// again on this connection and comes back to the form.
func TestHorsLigneDerniereLecture(t *testing.T) {
	f, fm := fauxAvecScripts()
	fm.liste = append(fm.liste, scriptPoE, scriptInventaire)
	m := &moteurLecteur{fauxMoteur: fm, lues: map[string]scripts.Lecture{"console:console1": {
		Connexion: "console:console1", Le: time.Now().Add(-2 * time.Minute),
		Interfaces: []formulaire.Interface{{Nom: "Gi1/0/1", Etat: "connected", PoE: "on", Description: "Caméra hall"}, {Nom: "Gi1/0/2", PoE: "off"}},
		VLANs:      []formulaire.VLAN{{ID: 30, Nom: "Caméras"}}}}}
	f.LesScripts = m
	h := Nouveau(f, t.TempDir())

	corps := demander(t, h, "GET", "/scripts/lancer/poe/1.0?connexion=console:console1", nil, "").Body.String()
	contient(t, corps, `<option value="Gi1/0/1">Gi1/0/1 · Caméra hall · connected</option>`, `<option value="30">30 · Caméras</option>`,
		`<option value="console:console1" selected>`, "data-lecture")
	absent(t, corps, "Gi1/0/2", "/scripts/relire/")
	w := poster(t, h, "/scripts/lancer/poe/1.0", url.Values{"_connexion": {"console:console1"}, "ports": {"Gi1/0/1"}, "vlan": {"30"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("lancement : %d %s", w.Code, w.Body.String())
	}
	if l := m.lances(); len(l) != 1 || l[0].Params["ports"] != "Gi1/0/1" || l[0].Params["vlan"] != "30" || l[0].Connexion != "console:console1" {
		t.Fatalf("demande %+v", l)
	}

	// Old read: "Relire" starts the inventory on the connection.
	l := m.lues["console:console1"]
	l.Le = time.Now().Add(-20 * time.Minute)
	m.lues["console:console1"] = l
	corps = demander(t, h, "GET", "/scripts/lancer/poe/1.0?connexion=console:console1", nil, "").Body.String()
	contient(t, corps, `action="/scripts/relire/poe/1.0"`, `name="connexion" value="console:console1"`)
	w = poster(t, h, "/scripts/relire/poe/1.0", url.Values{"connexion": {"console:console1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/scripts/lancer/poe/1.0?connexion=console%3Aconsole1&relecture=l-1" {
		t.Fatalf("relire : %d %q", w.Code, w.Header().Get("Location"))
	}
	lances := m.lances()
	if d := lances[len(lances)-1]; d.Slug != "inventaire" || d.Version != "1.2" || d.Connexion != "console:console1" || len(d.Params) != 0 {
		t.Fatalf("relecture %+v", d)
	}
	contient(t, demander(t, h, "GET", "/scripts/lancer/poe/1.0?connexion=console:console1&relecture=l-1", nil, "").Body.String(), `href="/scripts/execution/l-1"`)
	// Connection outside the list: nothing.
	if w := poster(t, h, "/scripts/relire/poe/1.0", url.Values{"connexion": {"console:console9"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("connexion inconnue : %d", w.Code)
	}
	// Never read: empty list and "Relire".
	corps = demander(t, h, "GET", "/scripts/lancer/poe/1.0?connexion=ssh:192.0.2.9", nil, "").Body.String()
	absent(t, corps, "Caméra hall")
	contient(t, corps, `name="connexion" value="ssh:192.0.2.9"`)
}

// TestInterfaceDuBoitierPageLocale: a "box interface" parameter is chosen
// from the box's interfaces ("Toutes" for empty), validated against them;
// without a known interface, the former free input.
func TestInterfaceDuBoitierPageLocale(t *testing.T) {
	f, m := fauxAvecScripts()
	m.liste = append(m.liste, scripts.Script{Slug: "decouverte", Version: "1.0", Nom: "Découverte", Public: "technicien",
		Manifeste: manifeste.Manifeste{Nom: "Découverte", Public: "technicien", Besoin: []string{"reseau"},
			Parametres: []manifeste.Parametre{{ID: "iface", Type: "interface", Boitier: true, Multiple: true, Libelle: "Interfaces"}}}})
	f.EtatBoitier.Reseau.Interfaces = []agentproto.InterfaceReseau{{Nom: "eth0", Type: "ethernet", Etat: "up", Adresses: []string{"192.0.2.10/24"}}}
	h := Nouveau(f, t.TempDir())
	corps := demander(t, h, "GET", "/scripts/lancer/decouverte/1.0", nil, "").Body.String()
	contient(t, corps, `<select name="iface" multiple`, `<option value="">Toutes</option>`, `<option value="eth0">eth0 — 192.0.2.10/24</option>`)
	if w := poster(t, h, "/scripts/lancer/decouverte/1.0", url.Values{"iface": {"eth9"}}); w.Code != http.StatusUnprocessableEntity || len(m.lances()) != 0 {
		t.Fatalf("interface inconnue : %d %v", w.Code, m.lances())
	}
	if w := poster(t, h, "/scripts/lancer/decouverte/1.0", url.Values{"iface": {"eth0"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("lancement : %d %s", w.Code, w.Body.String())
	}
	if l := m.lances(); len(l) != 1 || l[0].Params["iface"] != "eth0" {
		t.Fatalf("demande : %+v", l)
	}
	f.EtatBoitier.Reseau.Interfaces = nil
	contient(t, demander(t, h, "GET", "/scripts/lancer/decouverte/1.0", nil, "").Body.String(), `name="iface"`)
	if strings.Contains(demander(t, h, "GET", "/scripts/lancer/decouverte/1.0", nil, "").Body.String(), "<select name=\"iface\"") {
		t.Error("liste sans interface connue")
	}
}
