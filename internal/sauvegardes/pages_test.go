package sauvegardes

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
)

var (
	lea        = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "admin", TousSites: true}
	technicien = &app.Utilisateur{ID: 99, Nom: "Tom", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

// page monte le paquet derrière auth.Middleware et rend une fonction qui
// envoie une requête au nom de u, par une session complète qui présente
// un jeton d'élévation valable (formulaire si form n'est pas nil).
func page(t *testing.T, d *app.Deps) func(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	return pageElevation(t, d, true)
}

// pageElevation est page, avec ou sans jeton d'élévation.
func pageElevation(t *testing.T, d *app.Deps, eleve bool) func(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, d)
	h := auth.Middleware(d, mux)
	return func(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		jeton := fmt.Sprintf("session-%d", u.ID)
		maintenant, expire := time.Now().Unix(), time.Now().Add(time.Hour).Unix()
		for _, req := range []struct {
			sql  string
			args []any
		}{
			{`INSERT OR IGNORE INTO utilisateurs (id, email, nom, role, mdp_hash, tous_sites, cree_le) VALUES (?, ?, ?, ?, 'x', 1, 1)`,
				[]any{u.ID, fmt.Sprintf("u%d@example.test", u.ID), u.Nom, u.Role}},
			{`INSERT OR IGNORE INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
				[]any{store.HashJeton(jeton), u.ID, maintenant, expire}},
			{`INSERT OR IGNORE INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
				[]any{store.HashJeton("eleve-" + jeton), store.HashJeton(jeton), maintenant, expire}},
		} {
			if _, err := d.DB.Exec(req.sql, req.args...); err != nil {
				t.Fatal(err)
			}
		}
		corps := ""
		if form != nil {
			corps = form.Encode()
		}
		r := httptest.NewRequest(methode, chemin, strings.NewReader(corps))
		r.AddCookie(&http.Cookie{Name: "relais_session", Value: jeton})
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if eleve {
			r.Header.Set("X-Relais-Elevation", "eleve-"+jeton)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}

// TestTelechargementExigeElevation : sans revalidation récente, aucune
// archive ne part, scellée ou non.
func TestTelechargementExigeElevation(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := pageElevation(t, d, false)
	nom := filepath.Base(archive)
	if w := envoyer(lea, "GET", "/settings/storage/archives/"+nom, nil); w.Code != http.StatusForbidden {
		t.Errorf("téléchargement sans élévation : %d", w.Code)
	}
	if w := envoyer(lea, "POST", "/settings/storage/archives/"+nom+"/sealed", url.Values{"mot_de_passe": {"abcdefghijkl"}, "confirmation": {"abcdefghijkl"}}); w.Code != http.StatusForbidden {
		t.Errorf("téléchargement scellé sans élévation : %d", w.Code)
	}
	if a := derniereAction(t, d); a == "journal.backup_downloaded" {
		t.Error("téléchargement journalisé sans élévation")
	}
	if w := envoyer(lea, "GET", "/settings/data", nil); w.Code != http.StatusOK {
		t.Errorf("onglet Stockage sans élévation : %d", w.Code)
	}
}

func TestPagesAdminSeulement(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	nom := filepath.Base(archive)
	form := url.Values{"rythme": {"heure"}, "garder": {"1"}, "mot_de_passe": {"un mot de passe"}, "confirmation": {"un mot de passe"}}
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/settings/data"},
		{"POST", "/settings/storage"},
		{"GET", "/settings/data/next?rythme=jour&heure=03:00"},
		{"POST", "/settings/storage/backup"},
		{"GET", "/settings/storage/archives/" + nom},
		{"POST", "/settings/storage/archives/" + nom + "/sealed"},
	} {
		if w := envoyer(technicien, c.methode, c.chemin, form); w.Code != http.StatusForbidden {
			t.Errorf("%s %s : %d, 403 attendu", c.methode, c.chemin, w.Code)
		}
	}
	if l, _ := Lister(d.Cfg.Sauvegardes); len(l) != 1 {
		t.Fatalf("%d archives après les refus", len(l))
	}
	if r, _ := LireReglages(context.Background(), d); r.Planif != PlanifDefaut {
		t.Fatalf("réglages modifiés par un technicien : %+v", r)
	}
}

func TestPageStockage(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	w := envoyer(lea, "GET", "/settings/data", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	corps := w.Body.String()
	for _, veut := range []string{filepath.Base(archive), d.Cfg.Sauvegardes, `action="/settings/storage/archives/` + filepath.Base(archive) + `" data-elevation`, "7-Zip"} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}

	for _, c := range []struct {
		form    url.Values
		attendu Planif
	}{
		{url.Values{"rythme": {"6h"}, "heure": {"05:30"}, "jour": {"3"}, "cron": {"x"}}, Planif{Rythme: Rythme6h, Heure: "05:30"}},
		{url.Values{"rythme": {"semaine"}, "heure": {"22:15"}, "jour": {"1"}}, Planif{Rythme: RythmeSemaine, Heure: "22:15", Jour: 1}},
		{url.Values{"rythme": {"cron"}, "cron": {" 30 2 * * 1-5 "}}, Planif{Rythme: RythmeCron, Cron: "30 2 * * 1-5"}},
		{url.Values{"rythme": {"jamais"}, "heure": {"03:00"}}, Planif{Rythme: RythmeJamais}},
	} {
		c.form.Set("garder", "0")
		w = envoyer(lea, "POST", "/settings/storage", c.form)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("réglages %v : code %d", c.form, w.Code)
		}
		if r, _ := LireReglages(context.Background(), d); r != (Reglages{Planif: c.attendu, Garder: 0}) {
			t.Fatalf("réglages %+v, %+v attendu", r, c.attendu)
		}
	}
	for _, f := range []url.Values{
		{"rythme": {"jour"}, "heure": {"03:00"}, "garder": {"-1"}},
		{"rythme": {"cron"}, "cron": {"0 25 * * *"}, "garder": {"7"}},
		{"rythme": {"jour"}, "heure": {"25:00"}, "garder": {"7"}},
		{"rythme": {"toujours"}, "garder": {"7"}},
	} {
		if w := envoyer(lea, "POST", "/settings/storage", f); w.Code != http.StatusBadRequest {
			t.Fatalf("%v : code %d", f, w.Code)
		}
	}
	// La planification enregistrée s'affiche, avec sa prochaine échéance
	// et le fuseau (sans réglage : celui que montre /settings).
	envoyer(lea, "POST", "/settings/storage", url.Values{"rythme": {"cron"}, "cron": {"30 2 * * 1-5"}, "garder": {"7"}})
	corps = envoyer(lea, "GET", "/settings/data", nil).Body.String()
	for _, veut := range []string{`value="30 2 * * 1-5"`, "Prochaine : ", "Europe/Paris", `<option value="cron" selected>`} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}

	w = envoyer(lea, "POST", "/settings/storage/backup", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sauvegarder maintenant : code %d", w.Code)
	}
	var acteur string
	var acteurID int64
	if err := d.DB.QueryRow(`SELECT acteur, acteur_id FROM journal WHERE action = 'journal.backup_created' ORDER BY id DESC LIMIT 1`).Scan(&acteur, &acteurID); err != nil {
		t.Fatal(err)
	}
	if acteur != "Léa" || acteurID != 1 {
		t.Fatalf("sauvegarde signée %q (%d)", acteur, acteurID)
	}
}

// TestTelechargement : l'archive part en pièce jointe, sans cache, à
// l'identique.
func TestTelechargement(t *testing.T) {
	d, archive := sauvegarder(t)
	w := page(t, d)(lea, "GET", "/settings/storage/archives/"+filepath.Base(archive), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, filepath.Base(archive)) {
		t.Fatalf("Content-Disposition %q", cd)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}
	attendu, _ := os.ReadFile(archive)
	if !bytes.Equal(w.Body.Bytes(), attendu) {
		t.Fatal("archive téléchargée différente")
	}
	if a := derniereAction(t, d); a != "journal.backup_downloaded" {
		t.Fatalf("journal : %q", a)
	}
}

// TestTelechargementNomHostile : seul un nom d'archive listé se
// télécharge, jamais un chemin reçu tel quel.
func TestTelechargementNomHostile(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	os.WriteFile(filepath.Join(d.Cfg.Sauvegardes, "notes.txt"), []byte("x"), 0o600)
	os.WriteFile(archive+suffixeEchec, []byte("x"), 0o600)
	for _, nom := range []string{"..%2Frelais.db", "..%2F..%2Fetc%2Fpasswd", "%2Fetc%2Fpasswd", "notes.txt", ".verrou",
		url.PathEscape(filepath.Base(archive) + suffixeEchec), url.PathEscape("../" + filepath.Base(d.Cfg.Donnees) + "/relais.db")} {
		w := envoyer(lea, "GET", "/settings/storage/archives/"+nom, nil)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s : code %d, 404 attendu", nom, w.Code)
		}
		w = envoyer(lea, "POST", "/settings/storage/archives/"+nom+"/sealed", url.Values{"mot_de_passe": {"abcdefghijkl"}, "confirmation": {"abcdefghijkl"}})
		if w.Code != http.StatusNotFound {
			t.Errorf("%s scellée : code %d, 404 attendu", nom, w.Code)
		}
	}
	if w := envoyer(lea, "GET", "/settings/storage/archives/../relais.db", nil); w.Code == http.StatusOK {
		t.Fatal("chemin non nettoyé servi")
	}
}

// TestTelechargementScelle : l'archive scellée se relit avec son mot de
// passe ; deux saisies différentes sont refusées.
func TestTelechargementScelle(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	chemin := "/settings/storage/archives/" + filepath.Base(archive) + "/sealed"
	if w := envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {motDePasseTest}, "confirmation": {"autre"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("saisies différentes : code %d", w.Code)
	}
	if w := envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {""}, "confirmation": {""}}); w.Code != http.StatusBadRequest {
		t.Fatalf("mot de passe vide : code %d", w.Code)
	}
	// Moins de 12 caractères : refus traduit (I3 de l'audit v1).
	if w := envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {"abcdefghijk"}, "confirmation": {"abcdefghijk"}}); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "12 caractères") {
		t.Fatalf("11 caractères : code %d", w.Code)
	}
	w := envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {motDePasseTest}, "confirmation": {motDePasseTest}})
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("code %d, en-têtes %v", w.Code, w.Header())
	}
	scellee := filepath.Join(t.TempDir(), "scellee.zip")
	os.WriteFile(scellee, w.Body.Bytes(), 0o600)
	if _, err := Inspecter(scellee, motDePasseTest); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspecter(scellee, ""); err == nil {
		t.Fatal("archive téléchargée non scellée")
	}
}

// TestMotDePasseJamaisJournalise : le mot de passe de scellement n'est ni
// au journal ni dans les logs, même quand il est refusé.
func TestMotDePasseJamaisJournalise(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	chemin := "/settings/storage/archives/" + filepath.Base(archive) + "/sealed"
	envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {motDePasseTest}, "confirmation": {motDePasseTest + "x"}})
	envoyer(lea, "POST", chemin, url.Values{"mot_de_passe": {motDePasseTest}, "confirmation": {motDePasseTest}})
	rows, err := d.DB.Query(`SELECT action, detail FROM journal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var action, detail string
		rows.Scan(&action, &detail)
		n++
		if strings.Contains(action+detail, motDePasseTest) {
			t.Fatalf("mot de passe au journal : %s %s", action, detail)
		}
	}
	if n == 0 {
		t.Fatal("journal vide")
	}
	if strings.Contains(logs.String(), motDePasseTest) {
		t.Fatal("mot de passe dans les logs")
	}
}

// TestApercuEchappe : l'aperçu de la prochaine exécution est un texte
// calculé par le serveur ; une expression hostile ou invalide rend
// « Expression invalide » sans jamais renvoyer ce qui a été saisi.
func TestApercuEchappe(t *testing.T) {
	d, _ := sauvegarder(t)
	envoyer := page(t, d)
	for _, q := range []string{
		"rythme=cron&cron=" + url.QueryEscape("<script>alert(1)</script>"),
		"rythme=cron&cron=" + url.QueryEscape(`0 3 * * "><img src=x onerror=alert(1)>`),
		"rythme=cron&cron=" + url.QueryEscape("0 25 * * *"),
		"rythme=" + url.QueryEscape("<b>x</b>"),
		"rythme=jour&heure=" + url.QueryEscape("<i>"),
	} {
		w := envoyer(lea, "GET", "/settings/data/next?"+q, nil)
		if w.Code != http.StatusOK || w.Body.String() != "Expression invalide" {
			t.Errorf("%s : %d %q", q, w.Code, w.Body.String())
		}
		if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Errorf("%s : Content-Type %q", q, w.Header().Get("Content-Type"))
		}
	}
	w := envoyer(lea, "GET", "/settings/data/next?rythme=cron&cron="+url.QueryEscape("30 2 * * 1-5"), nil)
	if !strings.HasPrefix(w.Body.String(), "Prochaine : ") || !strings.HasSuffix(w.Body.String(), " à 02:30") {
		t.Errorf("aperçu %q", w.Body.String())
	}
	if w := envoyer(lea, "GET", "/settings/data/next?rythme=jamais", nil); w.Body.String() != "Jamais" {
		t.Errorf("jamais : %q", w.Body.String())
	}
}

// TestApercuFormat : « Prochaine : lun. 07/12 à 02:30 », dans la langue
// de l'utilisateur et le fuseau donné.
func TestApercuFormat(t *testing.T) {
	loc := paris(t)
	depart := time.Date(2026, 12, 5, 2, 40, 0, 0, loc)
	p := Planif{Rythme: RythmeCron, Cron: "30 2 * * 1-5"}
	for langue, attendu := range map[string]string{
		"fr": "Prochaine : lun. 07/12 à 02:30",
		"en": "Next: Mon 07/12 at 02:30",
		"es": "Próxima: lun. 07/12 a las 02:30",
	} {
		if got := apercu(langue, p, depart, loc); got != attendu {
			t.Errorf("%s : %q, %q attendu", langue, got, attendu)
		}
	}
}

// TestRedirectionsReglages : l'ancienne page Stockage mène à Données.
func TestRedirectionsReglages(t *testing.T) {
	d, _ := sauvegarder(t)
	w := page(t, d)(lea, "GET", "/settings/storage", nil)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/settings/data" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestDonneesPlanif : la page Données porte Chiffrement, Sauvegardes et
// Archives ; le rythme choisi montre ses seuls champs, l'expression cron
// a sa prochaine exécution juste dessous ; 7 archives gardées par défaut.
func TestDonneesPlanif(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	corps := envoyer(lea, "GET", "/settings/data", nil).Body.String()
	for _, veut := range []string{"<h1>Réglages</h1>", `class="on" href="/settings/data" aria-current="page">Données</a>`,
		"<h2>Chiffrement", "<h2>Sauvegardes", "<h2>Archives", `data-planif`, `name="rythme"`, `<option value="jour" selected>`,
		`name="garder" value="7"`, `formaction="/settings/storage/backup"`, "Sauvegarder maintenant", `<script src="/static/js/planif.js"></script>`,
		`<div class="pl" data-r="6h 12h jour semaine">`, `<div class="pl" data-r="cron" hidden>`, `id="cron-p"`, "variable d&#39;environnement",
		filepath.Base(archive)} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}
	// ?r= montre un autre rythme sans rien enregistrer.
	corps = envoyer(lea, "GET", "/settings/data?r=cron", nil).Body.String()
	for _, veut := range []string{`<option value="cron" selected>`, `<div class="pl" data-r="cron">`, `<div class="pl" data-r="6h 12h jour semaine" hidden>`} {
		if !strings.Contains(corps, veut) {
			t.Errorf("?r=cron : page sans %q", veut)
		}
	}
	if r, _ := LireReglages(context.Background(), d); r.Planif.Rythme != RythmeJour {
		t.Errorf("rythme enregistré : %+v", r.Planif)
	}
	// Un ?r= inconnu ou hostile est ignoré.
	corps = envoyer(lea, "GET", "/settings/data?r="+url.QueryEscape(`"><img src=x>`), nil).Body.String()
	if strings.Contains(corps, "<img src=x>") || !strings.Contains(corps, `<option value="jour" selected>`) {
		t.Error("?r= hostile")
	}
	d.Cfg.SourceCle = "fichier"
	if !strings.Contains(envoyer(lea, "GET", "/settings/data", nil).Body.String(), "secret Docker") {
		t.Error("source de la clé maîtresse absente")
	}
}

// TestApercuCronServeur : l'aperçu dit aussi, par un en-tête, si
// l'expression est valide (planif.js colore la ligne).
func TestApercuCronServeur(t *testing.T) {
	d, _ := sauvegarder(t)
	envoyer := page(t, d)
	w := envoyer(lea, "GET", "/settings/data/next?rythme=cron&cron="+url.QueryEscape("0 25 * * *"), nil)
	if w.Body.String() != "Expression invalide" || w.Header().Get("X-Relais-Planif") != "invalide" {
		t.Errorf("invalide : %q %q", w.Body.String(), w.Header().Get("X-Relais-Planif"))
	}
	w = envoyer(lea, "GET", "/settings/data/next?rythme=cron&cron="+url.QueryEscape("30 2 * * 1-5"), nil)
	if !strings.HasPrefix(w.Body.String(), "Prochaine : ") || w.Header().Get("X-Relais-Planif") != "" {
		t.Errorf("valide : %q %q", w.Body.String(), w.Header().Get("X-Relais-Planif"))
	}
}

// TestPlanifJSTextContent : planif.js n'écrit que du texte et encode ce
// qu'il met dans l'adresse.
func TestPlanifJSTextContent(t *testing.T) {
	b, err := os.ReadFile("../statique/static/js/planif.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, veut := range []string{"textContent", "encodeURIComponent", "/settings/data/next?"} {
		if !strings.Contains(s, veut) {
			t.Errorf("planif.js sans %q", veut)
		}
	}
	for _, interdit := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
		if strings.Contains(s, interdit) {
			t.Errorf("planif.js emploie %q", interdit)
		}
	}
}

// TestPlanifInvalideGardeLaSaisie : une expression refusée réaffiche le
// formulaire avec la saisie (rythme, expression, archives gardées), l'erreur
// et le champ marqué ; rien n'est enregistré.
func TestPlanifInvalideGardeLaSaisie(t *testing.T) {
	d, _ := sauvegarder(t)
	envoyer := page(t, d)
	avant, _ := LireReglages(context.Background(), d)
	w := envoyer(lea, "POST", "/settings/storage", url.Values{"rythme": {"cron"}, "cron": {"61 * * * *"}, "garder": {"9"}})
	corps := w.Body.String()
	if w.Code != http.StatusBadRequest {
		t.Fatalf("code %d", w.Code)
	}
	for _, veut := range []string{`<option value="cron" selected>`, `value="61 * * * *"`, `aria-invalid="true"`, `class="prochaine ko"`, `value="9"`, `class="badge ko"`, `data-planif`} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}
	if r, _ := LireReglages(context.Background(), d); r != avant {
		t.Fatalf("réglages modifiés : %+v", r)
	}
}
