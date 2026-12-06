package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// page monte le paquet et rend une fonction qui envoie une requête au nom
// de u (formulaire si form n'est pas nil).
func page(t *testing.T, d *app.Deps) func(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, d)
	return func(u *app.Utilisateur, methode, chemin string, form url.Values) *httptest.ResponseRecorder {
		corps := ""
		if form != nil {
			corps = form.Encode()
		}
		r := httptest.NewRequest(methode, chemin, strings.NewReader(corps))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, apptest.EnLangue(apptest.ConnecterComme(r, u), "fr"))
		return w
	}
}

var technicien = &app.Utilisateur{ID: 99, Nom: "Tom", Role: "technicien", Droits: droits.Technicien(), TousSites: true}

func TestPagesAdminSeulement(t *testing.T) {
	d := apptest.Deps(t)
	envoyer := page(t, d)
	id := strconv.FormatInt(officielle(t, d), 10)
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/settings/sources"},
		{"POST", "/settings/sources"},
		{"POST", "/settings/sources/" + id + "/sync"},
		{"POST", "/settings/sources/" + id + "/disable"},
		{"POST", "/settings/sources/" + id + "/enable"},
	} {
		if w := envoyer(technicien, c.methode, c.chemin, url.Values{"nom": {"X"}}); w.Code != http.StatusForbidden {
			t.Errorf("%s %s : %d, 403 attendu", c.methode, c.chemin, w.Code)
		}
	}
	if s := sourceDe(t, d, officielle(t, d)); !s.Active {
		t.Error("source désactivée par un technicien")
	}
}

func TestPageListe(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111bbbb", targzDossier(t, "testdata/catalogue", "depot"))
	if err := Synchroniser(context.Background(), d, officielle(t, d)); err != nil {
		t.Fatal(err)
	}
	w := page(t, d)(admin(t, d), "GET", "/settings/sources", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	corps := w.Body.String()
	for _, attendu := range []string{"Ops-Lorva/relais-library", "aaaa1111", `href="/settings/sources"`, "Officielle", "1 script", "1 fichier"} {
		if !strings.Contains(corps, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
}

func TestPageAjout(t *testing.T) {
	d := apptest.Deps(t)
	envoyer := page(t, d)
	a := admin(t, d)
	w := envoyer(a, "POST", "/settings/sources", url.Values{"type": {"archive"}, "nom": {"Forge"}, "url": {"http://forge.example.test/a.tar.gz"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "HTTPS") {
		t.Errorf("URL http : %d", w.Code)
	}
	w = envoyer(a, "POST", "/settings/sources", url.Values{"type": {"github"}, "nom": {"Équipe"}, "depot": {"exemple/scripts"}, "ref": {"prod"}, "intervalle": {"3600"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ajout : %d %s", w.Code, w.Body)
	}
	l, _ := Lister(context.Background(), d)
	if len(l) != 2 || l[1].Depot != "exemple/scripts" || l[1].Ref != "prod" || l[1].Intervalle.Hours() != 1 || !l[1].Active {
		t.Errorf("sources : %+v", l)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.source_added' AND acteur = 'Léa'`); n != 1 {
		t.Error("ajout non journalisé")
	}
}

func TestJetonJamaisReaffiche(t *testing.T) {
	d := apptest.Deps(t)
	envoyer := page(t, d)
	a := admin(t, d)
	const jeton = "github_pat_0123456789secret"
	const valeur = "glpat-valeur-secrete"
	nouveauFauxGitHub(t, false) // répond 404 pour exemple/prive
	envoyer(a, "POST", "/settings/sources", url.Values{"type": {"github"}, "nom": {"Privée"}, "depot": {"exemple/prive"}, "jeton": {jeton}})
	envoyer(a, "POST", "/settings/sources", url.Values{"type": {"archive"}, "nom": {"Forge"}, "url": {"https://127.0.0.1:1/a.tar.gz"},
		"entete_nom": {"PRIVATE-TOKEN"}, "entete_valeur": {valeur}})
	// Une synchronisation qui échoue ne fait pas non plus sortir le secret.
	l, _ := Lister(context.Background(), d)
	for _, s := range l[1:] {
		if !s.SecretDefini {
			t.Errorf("%s : secret non défini", s.Nom)
		}
		envoyer(a, "POST", "/settings/sources/"+strconv.FormatInt(s.ID, 10)+"/sync", nil)
	}
	// Un formulaire refusé ne renvoie pas le secret saisi.
	refuse := envoyer(a, "POST", "/settings/sources", url.Values{"type": {"github"}, "nom": {""}, "depot": {"exemple/prive"}, "jeton": {jeton}})

	w := envoyer(a, "GET", "/settings/sources", nil)
	for _, corps := range []string{w.Body.String(), refuse.Body.String()} {
		if strings.Contains(corps, jeton) || strings.Contains(corps, valeur) {
			t.Error("secret réaffiché")
		}
	}
	if !strings.Contains(w.Body.String(), "défini") {
		t.Error("« défini » absent")
	}
	var texte string
	d.DB.QueryRow(`SELECT group_concat(IFNULL(detail, '') || action, '|') FROM journal`).Scan(&texte)
	var erreurs, secrets string
	d.DB.QueryRow(`SELECT group_concat(IFNULL(erreur, ''), '|'), group_concat(CAST(secret AS TEXT), '|') FROM sources`).Scan(&erreurs, &secrets)
	for _, s := range []string{texte, erreurs, secrets} {
		if strings.Contains(s, jeton) || strings.Contains(s, valeur) {
			t.Errorf("secret en clair en base : %q", s)
		}
	}
	// Sans nouveau secret, la modification garde l'ancien.
	privee := l[1]
	if privee.Type != "github" {
		privee = l[2]
	}
	if err := Modifier(context.Background(), d, a, Source{ID: privee.ID, Nom: "Privée 2", Depot: "exemple/prive"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, secret, _ := lireSource(context.Background(), d, privee.ID); secret != jeton {
		t.Error("secret perdu par une modification sans secret")
	}
}

func TestSourceDesactivee(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	id := officielle(t, d)
	if err := Synchroniser(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	envoyer := page(t, d)
	a := admin(t, d)
	if w := envoyer(a, "POST", "/settings/sources/"+strconv.FormatInt(id, 10)+"/disable", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("désactivation : %d", w.Code)
	}
	if els, _ := Elements(context.Background(), d, ""); len(els) != 0 {
		t.Errorf("source désactivée encore listée : %v", els)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM source_elements WHERE source_id = ? AND disparu_le IS NULL`, id); n != 2 {
		t.Errorf("%d lignes restantes, 2 attendues", n)
	}
	if els, _ := Elements(context.Background(), d, "script"); len(els) != 0 {
		t.Error("scripts d'une source désactivée")
	}
	if w := envoyer(a, "POST", "/settings/sources/"+strconv.FormatInt(id, 10)+"/enable", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("réactivation : %d", w.Code)
	}
	if els, _ := Elements(context.Background(), d, "fichier"); len(els) != 1 {
		t.Errorf("après réactivation : %v", els)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action IN ('journal.source_disabled', 'journal.source_enabled')`); n != 2 {
		t.Errorf("%d actions journalisées, 2 attendues", n)
	}
}

func TestOfficielleNonSupprimable(t *testing.T) {
	d := apptest.Deps(t)
	envoyer := page(t, d)
	a := admin(t, d)
	id := officielle(t, d)
	chemin := "/settings/sources/" + strconv.FormatInt(id, 10)
	for _, c := range []string{chemin + "/delete", chemin + "/remove", chemin} {
		if w := envoyer(a, "POST", c, nil); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s : %d", c, w.Code)
		}
	}
	if w := envoyer(a, "DELETE", chemin, nil); w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE : %d", w.Code)
	}
	if err := Modifier(context.Background(), d, a, Source{ID: id, Nom: "Autre", Depot: "autre/depot"}, "x"); !errors.Is(err, ErrOfficielle) {
		t.Errorf("modification de l'officielle : %v", err)
	}
	if s := sourceDe(t, d, id); s.Nom != "Relais" || s.Depot != "Ops-Lorva/relais-library" || s.SecretDefini {
		t.Errorf("officielle modifiée : %+v", s)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM sources`); n != 1 {
		t.Error("source supprimée")
	}
	// Elle se désactive, et se réactive.
	if err := Desactiver(context.Background(), d, a, id); err != nil || sourceDe(t, d, id).Active {
		t.Errorf("désactivation : %v", err)
	}
	w := envoyer(a, "GET", "/settings/sources", nil)
	if !strings.Contains(w.Body.String(), chemin+"/enable") {
		t.Error("pas de réactivation proposée")
	}
}

func TestBoutonSynchroniser(t *testing.T) {
	d := apptest.Deps(t)
	g := nouveauFauxGitHub(t, false)
	g.publier("aaaa1111", targzDossier(t, "testdata/catalogue", "depot"))
	id := officielle(t, d)
	envoyer, a := page(t, d), admin(t, d)
	w := envoyer(a, "POST", "/settings/sources/"+strconv.FormatInt(id, 10)+"/sync", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("code %d", w.Code)
	}
	if s := sourceDe(t, d, id); s.Revision != "aaaa1111" {
		t.Errorf("source : %+v", s)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.source_sync_requested' AND acteur = 'Léa'`); n != 1 {
		t.Error("synchronisation non journalisée")
	}
	if w := envoyer(a, "POST", "/settings/sources/999/sync", nil); w.Code != http.StatusNotFound {
		t.Errorf("source inconnue : %d", w.Code)
	}
	// Les extractions sont rangées, jamais supprimées.
	extraits, _ := os.ReadDir(filepath.Join(d.Cfg.Donnees, "sources", "extraits", strconv.FormatInt(id, 10)))
	travail, _ := os.ReadDir(filepath.Join(d.Cfg.Donnees, "sources", "travail"))
	if len(extraits) != 1 || len(travail) != 0 {
		t.Errorf("%d extractions rangées, %d en travail", len(extraits), len(travail))
	}
}

// TestSourcesEtSignature : une page Sources et signature ; la création
// d'une source a sa page ; la carte Signature vient de publication.
func TestSourcesEtSignature(t *testing.T) {
	d := apptest.Deps(t)
	envoyer := page(t, d)
	a := admin(t, d)
	officielle(t, d)
	b := envoyer(a, "GET", "/settings/sources", nil).Body.String()
	for _, m := range []string{"<h1>Réglages</h1>", `class="on" href="/settings/sources" aria-current="page">Sources et signature</a>`,
		"<h2>Sources", `href="/settings/sources/new"`, "<h2>Signature", `action="/settings/signing/create" data-elevation`,
		`action="/settings/signing/declare" data-elevation`} {
		if !strings.Contains(b, m) {
			t.Errorf("page sans %q", m)
		}
	}
	if strings.Contains(b, `name="depot"`) {
		t.Error("formulaire d'ajout encore dans la liste")
	}
	b = envoyer(a, "GET", "/settings/sources/new", nil).Body.String()
	for _, m := range []string{`<a href="/settings/sources">Sources et signature</a> / Nouvelle source`, `action="/settings/sources"`,
		`name="type"`, `name="nom"`, `name="depot"`, `name="ref" value="main"`, `name="jeton"`, `name="url"`, `name="intervalle"`} {
		if !strings.Contains(b, m) {
			t.Errorf("création sans %q", m)
		}
	}
	if w := envoyer(technicien, "GET", "/settings/sources/new", nil); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
	// Un refus réaffiche la page de création avec la saisie.
	w := envoyer(a, "POST", "/settings/sources", url.Values{"type": {"archive"}, "nom": {"Forge"}, "url": {"http://forge.example.test/a.tar.gz"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "Nouvelle source") || !strings.Contains(w.Body.String(), `value="Forge"`) {
		t.Errorf("refus : %d", w.Code)
	}
}
