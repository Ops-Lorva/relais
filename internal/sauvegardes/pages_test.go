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
	"github.com/Ops-Lorva/relais/internal/store"
)

var (
	lea        = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "admin", TousSites: true}
	technicien = &app.Utilisateur{ID: 99, Nom: "Tom", Role: "technicien", TousSites: true}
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
	if w := envoyer(lea, "POST", "/settings/storage/archives/"+nom+"/sealed", url.Values{"mot_de_passe": {"abcdefgh"}, "confirmation": {"abcdefgh"}}); w.Code != http.StatusForbidden {
		t.Errorf("téléchargement scellé sans élévation : %d", w.Code)
	}
	if a := derniereAction(t, d); a == "journal.backup_downloaded" {
		t.Error("téléchargement journalisé sans élévation")
	}
	if w := envoyer(lea, "GET", "/settings/storage", nil); w.Code != http.StatusOK {
		t.Errorf("onglet Stockage sans élévation : %d", w.Code)
	}
}

func TestPagesAdminSeulement(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	nom := filepath.Base(archive)
	form := url.Values{"intervalle": {"1"}, "garder": {"1"}, "mot_de_passe": {"un mot de passe"}, "confirmation": {"un mot de passe"}}
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/settings/storage"},
		{"POST", "/settings/storage"},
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
	if r, _ := LireReglages(context.Background(), d); r.IntervalleH != IntervalleDefaut {
		t.Fatalf("réglages modifiés par un technicien : %+v", r)
	}
}

func TestPageStockage(t *testing.T) {
	d, archive := sauvegarder(t)
	envoyer := page(t, d)
	w := envoyer(lea, "GET", "/settings/storage", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	corps := w.Body.String()
	for _, veut := range []string{filepath.Base(archive), d.Cfg.Sauvegardes, `action="/settings/storage/archives/` + filepath.Base(archive) + `" data-elevation`, "7-Zip"} {
		if !strings.Contains(corps, veut) {
			t.Errorf("page sans %q", veut)
		}
	}

	w = envoyer(lea, "POST", "/settings/storage", url.Values{"intervalle": {"6"}, "garder": {"0"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("réglages : code %d", w.Code)
	}
	if r, _ := LireReglages(context.Background(), d); r != (Reglages{IntervalleH: 6, Garder: 0}) {
		t.Fatalf("réglages %+v", r)
	}
	if w := envoyer(lea, "POST", "/settings/storage", url.Values{"intervalle": {"6"}, "garder": {"-1"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("garder -1 : code %d", w.Code)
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
		w = envoyer(lea, "POST", "/settings/storage/archives/"+nom+"/sealed", url.Values{"mot_de_passe": {"abcdefgh"}, "confirmation": {"abcdefgh"}})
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
