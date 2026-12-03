package utilisateurs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hub monte le paquet derrière le vrai middleware d'authentification.
func hub(t *testing.T) (*app.Deps, http.Handler) {
	t.Helper()
	d := apptest.Deps(t)
	mux := http.NewServeMux()
	Register(mux, d)
	return d, auth.Middleware(d, mux)
}

// compte crée un utilisateur actif et rend son id et un cookie de session.
func compte(t *testing.T, d *app.Deps, nom, role string) (int64, *http.Cookie) {
	t.Helper()
	id, _, err := Creer(context.Background(), d, Nouveau{Nom: nom, Email: strings.ToLower(nom) + "@exemple.fr", Role: role, TousSites: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	jeton := store.HashJeton(nom) // cookie ASCII
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return id, &http.Cookie{Name: "relais_session", Value: jeton}
}

func requete(h http.Handler, methode, chemin string, form url.Values, c *http.Cookie) *httptest.ResponseRecorder {
	corps := ""
	if form != nil {
		corps = form.Encode()
	}
	r := httptest.NewRequest(methode, chemin, strings.NewReader(corps))
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sites(t *testing.T, d *app.Deps) {
	t.Helper()
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est'), (3, 'Pharmacie Centre')`); err != nil {
		t.Fatal(err)
	}
}

func entier(t *testing.T, d *app.Deps, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreer(t *testing.T) {
	d := apptest.Deps(t)
	sites(t, d)
	id, mdp, err := Creer(context.Background(), d, Nouveau{Nom: "Léa", Email: " Lea@Exemple.fr ", Role: "technicien", Sites: []int64{1, 3}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(mdp) != 16 {
		t.Fatalf("mot de passe généré %q", mdp)
	}
	var email, hash string
	var tous bool
	if err := d.DB.QueryRow(`SELECT email, mdp_hash, tous_sites FROM utilisateurs WHERE id = ?`, id).Scan(&email, &hash, &tous); err != nil {
		t.Fatal(err)
	}
	if email != "lea@exemple.fr" || tous || !auth.VerifierMotDePasse(hash, mdp) {
		t.Fatalf("email %q tous %v", email, tous)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_sites WHERE utilisateur_id = ?`, id); n != 2 {
		t.Fatalf("%d sites", n)
	}
}

func TestCreerParFormulaire(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `class="code"`) {
		t.Fatal("mot de passe initial non affiché")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action LIKE 'Crée le compte de Léa%'`); n != 1 {
		t.Fatalf("journal : %d", n)
	}
	// Une seule fois : la liste ne le montre plus.
	w = requete(h, "GET", "/users", nil, admin)
	if strings.Contains(w.Body.String(), `class="code"`) || !strings.Contains(w.Body.String(), "Léa") {
		t.Fatal("liste incorrecte")
	}
}

func TestEmailEnDouble(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	w := requete(h, "POST", "/users", url.Values{"nom": {"Autre"}, "email": {"Bruno@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Cette adresse e-mail existe déjà") {
		t.Fatalf("statut %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateurs`); n != 1 {
		t.Fatalf("%d utilisateurs", n)
	}
}

func TestDernierAdmin(t *testing.T) {
	d, h := hub(t)
	id, admin := compte(t, d, "Bruno", "admin")
	chemin := "/users/" + itoa(id)
	w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Il faut au moins un admin actif") {
		t.Fatalf("rétrograder : %d", w.Code)
	}
	w = requete(h, "POST", chemin+"/disable", url.Values{}, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Il faut au moins un admin actif") {
		t.Fatalf("désactiver : %d", w.Code)
	}
	if entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE role = 'admin' AND actif = 1`) != 1 {
		t.Fatal("admin modifié")
	}
	// Avec un second admin, rétrograder le premier passe.
	compte(t, d, "Léa", "admin")
	if w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"tous"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("rétrograder avec un second admin : %d", w.Code)
	}
}

func TestDesactiverCoupeSessions(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, cLea := compte(t, d, "Léa", "technicien")
	if w := requete(h, "GET", "/profile", nil, cLea); w.Code != http.StatusOK {
		t.Fatalf("profil avant : %d", w.Code)
	}
	if w := requete(h, "POST", "/users/"+itoa(lea)+"/disable", url.Values{}, admin); w.Code != http.StatusOK {
		t.Fatalf("désactiver : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM sessions_web WHERE utilisateur_id = ? AND expire_le > ?`, lea, time.Now().Unix()); n != 0 {
		t.Fatalf("%d sessions encore ouvertes", n)
	}
	w := requete(h, "GET", "/profile", nil, cLea)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("profil après : %d %q", w.Code, w.Header().Get("Location"))
	}
	if entier(t, d, `SELECT actif FROM utilisateurs WHERE id = ?`, lea) != 0 {
		t.Fatal("toujours actif")
	}
	if w := requete(h, "POST", "/users/"+itoa(lea)+"/enable", url.Values{}, admin); w.Code != http.StatusOK {
		t.Fatalf("réactiver : %d", w.Code)
	}
	if entier(t, d, `SELECT actif FROM utilisateurs WHERE id = ?`, lea) != 1 {
		t.Fatal("non réactivé")
	}
}

func TestDroitsSites(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, cLea := compte(t, d, "Léa", "technicien")
	chemin := "/users/" + itoa(lea)
	actifs := func() string {
		rows, err := d.DB.Query(`SELECT site_id FROM utilisateur_sites WHERE utilisateur_id = ? ORDER BY site_id`, lea)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var s []string
		for rows.Next() {
			var id int64
			rows.Scan(&id)
			s = append(s, itoa(id))
		}
		return strings.Join(s, ",")
	}

	w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1", "3"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if entier(t, d, `SELECT tous_sites FROM utilisateurs WHERE id = ?`, lea) != 0 || actifs() != "1,3" {
		t.Fatalf("certains {1,3} : %q", actifs())
	}
	// Le middleware voit les droits : la page des utilisateurs montre « 2 sites ».
	if !strings.Contains(requete(h, "GET", "/users", nil, admin).Body.String(), "2 sites") {
		t.Fatal("colonne Sites")
	}

	// Décocher un site le retire sans supprimer la ligne.
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1"}}, admin)
	if actifs() != "1" {
		t.Fatalf("certains {1} : %q", actifs())
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_sites_droits WHERE utilisateur_id = ?`, lea); n != 2 {
		t.Fatalf("%d lignes de droits", n)
	}
	// Recocher le site le rend.
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1", "3"}}, admin)
	if actifs() != "1,3" {
		t.Fatalf("recoché : %q", actifs())
	}

	// Retour à « tous ».
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"tous"}, "sites": {"1"}}, admin)
	if entier(t, d, `SELECT tous_sites FROM utilisateurs WHERE id = ?`, lea) != 1 {
		t.Fatal("tous_sites")
	}
	// Un site inconnu est refusé.
	if w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"99"}}, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("site inconnu : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action LIKE 'Modifie les droits de Léa%'`); n != 4 {
		t.Fatalf("journal : %d", n)
	}
	_ = cLea
}

func TestTechnicienNePeutPasGerer(t *testing.T) {
	d, h := hub(t)
	admin, _ := compte(t, d, "Bruno", "admin")
	_, cLea := compte(t, d, "Léa", "technicien")
	for _, c := range []struct{ methode, chemin string }{
		{"GET", "/users"},
		{"POST", "/users"},
		{"POST", "/users/" + itoa(admin)},
		{"POST", "/users/" + itoa(admin) + "/disable"},
		{"POST", "/users/" + itoa(admin) + "/enable"},
		{"GET", "/audit"},
	} {
		var form url.Values
		if c.methode == "POST" {
			form = url.Values{"role": {"technicien"}, "acces": {"tous"}, "nom": {"X"}, "email": {"x@exemple.fr"}}
		}
		if w := requete(h, c.methode, c.chemin, form, cLea); w.Code != http.StatusForbidden {
			t.Errorf("%s %s : %d", c.methode, c.chemin, w.Code)
		}
	}
	if entier(t, d, `SELECT role = 'admin' AND actif = 1 FROM utilisateurs WHERE id = ?`, admin) != 1 {
		t.Fatal("admin modifié par un technicien")
	}
}

func TestPanneauModifier(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"2"}}, admin)
	corps := requete(h, "GET", "/users?modifier="+itoa(lea), nil, admin).Body.String()
	for _, m := range []string{"Modifier · Léa", "Tous les sites", "Certains sites", `value="certains" checked`,
		`value="2" checked`, "Cabinet Est", "Désactiver le compte", "Enregistrer"} {
		if !strings.Contains(corps, m) {
			t.Errorf("panneau sans %q", m)
		}
	}
	if w := requete(h, "GET", "/users?modifier=999", nil, admin); w.Code != http.StatusNotFound {
		t.Fatalf("inconnu : %d", w.Code)
	}
}

func TestJournalFiltre(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (4, 'Relais-04'), (2, 'Relais-02')`); err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct {
		acteur  int64
		nom     string
		boitier any
		action  string
	}{
		{bruno, "Bruno", int64(4), "Prend la main sur la console 1"},
		{lea, "Léa", int64(2), "Ouvre la console 1 de Relais-02"},
		{bruno, "Bruno", nil, "Importe un script"},
	} {
		if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur_id, acteur, boitier_id, action) VALUES (?, ?, ?, ?, ?)`,
			time.Now().Unix(), l.acteur, l.nom, l.boitier, l.action); err != nil {
			t.Fatal(err)
		}
	}
	corps := func(q string) string {
		w := requete(h, "GET", "/audit"+q, nil, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("%s : %d", q, w.Code)
		}
		return w.Body.String()
	}
	tout := corps("")
	for _, m := range []string{"Prend la main", "Ouvre la console", "Importe un script", "Relais-04", "Tous les boîtiers", "Toutes les personnes"} {
		if !strings.Contains(tout, m) {
			t.Errorf("journal sans %q", m)
		}
	}
	if c := corps("?boitier=4"); !strings.Contains(c, "Prend la main") || strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Importe un script") {
		t.Error("filtre boîtier")
	}
	if c := corps("?personne=" + itoa(lea)); !strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Prend la main") {
		t.Error("filtre personne")
	}
	if c := corps("?personne=" + itoa(bruno) + "&boitier=2"); strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Prend la main") {
		t.Error("filtres combinés")
	}
	// Pagination : ?avant=<id> ne rend que les lignes plus anciennes.
	var dernier int64
	d.DB.QueryRow(`SELECT MAX(id) FROM journal WHERE action = 'Importe un script'`).Scan(&dernier)
	if c := corps("?avant=" + itoa(dernier)); strings.Contains(c, "Importe un script") || !strings.Contains(c, "Prend la main") {
		t.Error("avant")
	}
}

func TestJournalPageSuivante(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	for i := 0; i < 205; i++ {
		if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur, action) VALUES (?, 'système', ?)`, time.Now().Unix(), "ligne "+itoa(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	c := requete(h, "GET", "/audit", nil, admin).Body.String()
	if strings.Count(c, "<tr>") != 201 { // en-tête + 200 lignes
		t.Fatalf("%d lignes", strings.Count(c, "<tr>")-1)
	}
	if !strings.Contains(c, "avant=") {
		t.Fatal("pas de lien vers la suite")
	}
}
