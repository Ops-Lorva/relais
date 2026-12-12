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
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

// hub mounts the package behind the real authentication middleware.
func hub(t *testing.T) (*app.Deps, http.Handler) {
	t.Helper()
	d := apptest.Deps(t)
	mux := http.NewServeMux()
	Register(mux, d)
	return d, auth.Middleware(d, mux)
}

// compte creates an active user and returns its id and a session cookie.
func compte(t *testing.T, d *app.Deps, nom, role string) (int64, *http.Cookie) {
	t.Helper()
	id, _, err := Creer(context.Background(), d, Nouveau{Nom: nom, Email: strings.ToLower(nom) + "@exemple.fr", Role: role, TousSites: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	jeton := store.HashJeton(nom) // ASCII cookie
	if _, err := d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat) VALUES (?, ?, ?, ?, 'ok')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	return id, &http.Cookie{Name: "relais_session", Value: jeton}
}

// compteEleve is compte with a session opened by passkey, which passes
// the elevation (creating an account sets its role and group).
func compteEleve(t *testing.T, d *app.Deps, nom, role string) (int64, *http.Cookie) {
	t.Helper()
	id, c := compte(t, d, nom, role)
	if _, err := d.DB.Exec(`UPDATE sessions_web SET facteur = 'passkey' WHERE jeton_hash = ?`, store.HashJeton(c.Value)); err != nil {
		t.Fatal(err)
	}
	return id, c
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
	if mdp != "" {
		t.Fatalf("mot de passe généré %q", mdp)
	}
	var email, hash string
	var tous bool
	if err := d.DB.QueryRow(`SELECT email, mdp_hash, tous_sites FROM utilisateurs WHERE id = ?`, id).Scan(&email, &hash, &tous); err != nil {
		t.Fatal(err)
	}
	if email != "lea@exemple.fr" || tous || hash != "!" {
		t.Fatalf("email %q tous %v hash %q", email, tous, hash)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_sites WHERE utilisateur_id = ?`, id); n != 2 {
		t.Fatalf("%d sites", n)
	}
}

// An account created with a password follows the rule of every chosen
// password.
func TestCreerMotDePasseRegle(t *testing.T) {
	d := apptest.Deps(t)
	sites(t, d)
	for _, mdp := range []string{"court", strings.Repeat("a", 1025), strings.Repeat(" ", 14)} {
		if _, _, err := Creer(context.Background(), d, Nouveau{Nom: "Léa", Email: "lea@exemple.fr", Role: "technicien", MotDePasse: mdp}, 0); err == nil {
			t.Errorf("password of %d bytes accepted", len(mdp))
		} else if code, ok := codeSaisie(err); !ok || code != http.StatusBadRequest {
			t.Errorf("password of %d bytes: %v is not an input error", len(mdp), err)
		}
	}
}

func TestCreerParFormulaire(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `data-lien>`) {
		t.Fatal("lien d'invitation non affiché")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.user_created' AND detail LIKE 'Léa (technicien)%'`); n != 1 {
		t.Fatalf("journal : %d", n)
	}
	// Only once: the list no longer shows it.
	w = requete(h, "GET", "/settings/users", nil, admin)
	if strings.Contains(w.Body.String(), `data-lien>`) || !strings.Contains(w.Body.String(), "Léa") {
		t.Fatal("liste incorrecte")
	}
}

func TestEmailEnDouble(t *testing.T) {
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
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
	id, admin := compteEleve(t, d, "Bruno", "admin")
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
	// With a second admin, demoting the first goes through.
	compteEleve(t, d, "Léa", "admin")
	if w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"tous"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("rétrograder avec un second admin : %d", w.Code)
	}
}

func TestDesactiverCoupeSessions(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, cLea := compte(t, d, "Léa", "technicien")
	if w := requete(h, "GET", "/account/field", nil, cLea); w.Code != http.StatusOK {
		t.Fatalf("profil avant : %d", w.Code)
	}
	if w := requete(h, "POST", "/users/"+itoa(lea)+"/disable", url.Values{}, admin); w.Code != http.StatusOK {
		t.Fatalf("désactiver : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM sessions_web WHERE utilisateur_id = ? AND expire_le > ?`, lea, time.Now().Unix()); n != 0 {
		t.Fatalf("%d sessions encore ouvertes", n)
	}
	w := requete(h, "GET", "/account/field", nil, cLea)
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
	// The middleware sees the rights: the users page shows "2 sites".
	if !strings.Contains(requete(h, "GET", "/settings/users", nil, admin).Body.String(), "2 sites") {
		t.Fatal("colonne Sites")
	}

	// Unchecking a site removes it without deleting the row.
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1"}}, admin)
	if actifs() != "1" {
		t.Fatalf("certains {1} : %q", actifs())
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_sites_droits WHERE utilisateur_id = ?`, lea); n != 2 {
		t.Fatalf("%d lignes de droits", n)
	}
	// Checking the site again gives it back.
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1", "3"}}, admin)
	if actifs() != "1,3" {
		t.Fatalf("recoché : %q", actifs())
	}

	// Back to "tous".
	requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"tous"}, "sites": {"1"}}, admin)
	if entier(t, d, `SELECT tous_sites FROM utilisateurs WHERE id = ?`, lea) != 1 {
		t.Fatal("tous_sites")
	}
	// An unknown site is refused.
	if w := requete(h, "POST", chemin, url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"99"}}, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("site inconnu : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.user_rights_changed' AND detail LIKE 'Léa · %'`); n != 4 {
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
		{"GET", "/settings/users"},
		{"GET", "/settings/users/new"},
		{"GET", "/settings/users/" + itoa(admin)},
		{"POST", "/users"},
		{"POST", "/users/" + itoa(admin)},
		{"POST", "/users/" + itoa(admin) + "/disable"},
		{"POST", "/users/" + itoa(admin) + "/enable"},
		{"POST", "/users/" + itoa(admin) + "/invite"},
		{"POST", "/users/" + itoa(admin) + "/reset-2fa"},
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
	corps := requete(h, "GET", "/settings/users/"+itoa(lea), nil, admin).Body.String()
	for _, m := range []string{"/ Léa</h2>", "Tous les sites", "Certains sites", `value="certains" checked`,
		`name="acces.s" value="2"`, "Cabinet Est", "Désactiver", "Enregistrer"} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if w := requete(h, "GET", "/settings/users/999", nil, admin); w.Code != http.StatusNotFound {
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
	if c := corps("?device=4"); !strings.Contains(c, "Prend la main") || strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Importe un script") {
		t.Error("filtre boîtier")
	}
	if c := corps("?user=" + itoa(lea)); !strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Prend la main") {
		t.Error("filtre personne")
	}
	if c := corps("?user=" + itoa(bruno) + "&device=2"); strings.Contains(c, "Ouvre la console") || strings.Contains(c, "Prend la main") {
		t.Error("filtres combinés")
	}
	// Pagination: ?before=<id> only returns the older rows.
	var dernier int64
	d.DB.QueryRow(`SELECT MAX(id) FROM journal WHERE action = 'Importe un script'`).Scan(&dernier)
	if c := corps("?before=" + itoa(dernier)); strings.Contains(c, "Importe un script") || !strings.Contains(c, "Prend la main") {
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
	if strings.Count(c, `<tr class="nolink">`) != 200 {
		t.Fatalf("%d lignes", strings.Count(c, `<tr class="nolink">`))
	}
	if !strings.Contains(c, "before=") {
		t.Fatal("pas de lien vers la suite")
	}
}

// TestParametresAnglais: the URL parameters of /users and /audit are in
// English, and the pages' links take them over.
func TestParametresAnglais(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	if w := requete(h, "GET", "/users?edit="+itoa(lea), nil, admin); w.Header().Get("Location") != "/settings/users/"+itoa(lea) {
		t.Error("?edit= ne mène pas à la fiche")
	}
	if c := requete(h, "GET", "/settings/users", nil, admin).Body.String(); !strings.Contains(c, `href="/settings/users/`+itoa(lea)+`"`) {
		t.Error("lien vers la fiche absent")
	}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (4, 'Relais-04'), (2, 'Relais-02')`); err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct {
		acteur  int64
		nom     string
		boitier int64
		action  string
	}{
		{bruno, "Bruno", 4, "ligne A"},
		{lea, "Léa", 4, "ligne B"},
		{lea, "Léa", 2, "ligne C"},
		{lea, "Léa", 4, "ligne D"},
	} {
		if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur_id, acteur, boitier_id, action) VALUES (?, ?, ?, ?, ?)`,
			time.Now().Unix(), l.acteur, l.nom, l.boitier, l.action); err != nil {
			t.Fatal(err)
		}
	}
	var avant int64
	d.DB.QueryRow(`SELECT id FROM journal WHERE action = 'ligne D'`).Scan(&avant)
	c := requete(h, "GET", "/audit?device=4&user="+itoa(lea)+"&before="+itoa(avant), nil, admin).Body.String()
	if !strings.Contains(c, "ligne B") || strings.Contains(c, "ligne A") || strings.Contains(c, "ligne C") || strings.Contains(c, "ligne D") {
		t.Errorf("filtres device, user, before mal appliqués :\n%s", c)
	}
	for _, m := range []string{`name="device"`, `name="user"`} {
		if !strings.Contains(c, m) {
			t.Errorf("formulaire du journal sans %s", m)
		}
	}
}

// TestChoixLangue: the language chosen in Mon compte › Préférences
// applies to the following pages and is written to the log.
func TestChoixLangue(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Bruno", "technicien")
	corps := requete(h, "GET", "/account/preferences", nil, c).Body.String()
	for _, m := range []string{`action="/profile/language"`, "Français", "English", "Español"} {
		if !strings.Contains(corps, m) {
			t.Errorf("profil sans %q", m)
		}
	}
	if w := requete(h, "POST", "/profile/language", url.Values{"langue": {"es"}}, c); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/preferences" {
		t.Fatalf("choix : %d %q", w.Code, w.Header().Get("Location"))
	}
	if c := requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(c, `<html lang="es">`) || !strings.Contains(c, "<h1>Mi cuenta</h1>") {
		t.Errorf("profil hors de l'espagnol :\n%s", c)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE acteur_id = ? AND action = 'journal.language_changed' AND detail = 'es'`, id); n != 1 {
		t.Fatalf("journal : %d", n)
	}
	if w := requete(h, "POST", "/profile/language", url.Values{"langue": {"de"}}, c); w.Code != http.StatusBadRequest {
		t.Fatalf("langue inconnue : %d", w.Code)
	}
	var langue string
	d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE id = ?`, id).Scan(&langue)
	if langue != "es" {
		t.Fatalf("langue %q", langue)
	}
}

// TestJournalClesEtTexte: an action recorded as a key is translated, an
// old row in text is displayed as is.
func TestJournalClesEtTexte(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur, action, detail) VALUES (?, 'système', 'Boîtier connecté', ''), (?, 'Bruno', 'journal.user_created', 'Léa')`,
		time.Now().Unix(), time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	c := requete(h, "GET", "/audit", nil, admin).Body.String()
	for _, m := range []string{"Boîtier connecté", "Crée un compte"} {
		if !strings.Contains(c, m) {
			t.Errorf("journal sans %q", m)
		}
	}
	if strings.Contains(c, "journal.user_created") {
		t.Error("clé affichée brute")
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en'`); err != nil {
		t.Fatal(err)
	}
	if c := requete(h, "GET", "/audit", nil, admin).Body.String(); !strings.Contains(c, "Created an account") || !strings.Contains(c, "Boîtier connecté") {
		t.Errorf("journal en anglais :\n%s", c)
	}
}

// TestJournalDetailTraduit: the detail of an action that recorded its
// translation (journal.TraduireDetail) is displayed in the viewer's
// language.
func TestJournalDetailTraduit(t *testing.T) {
	journal.TraduireDetail("test.detail_traduit", func(langue, detail string) string { return detail + " [" + langue + "]" })
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	if _, err := d.DB.Exec(`INSERT INTO journal (quand, acteur, action, detail) VALUES (?, 'système', 'test.detail_traduit', 'échec')`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en'`); err != nil {
		t.Fatal(err)
	}
	if c := requete(h, "GET", "/audit", nil, admin).Body.String(); !strings.Contains(c, "échec [en]") {
		t.Errorf("détail non traduit :\n%s", c)
	}
}

// facteurs enrols n confirmed TOTPs and p passkeys for user id.
func facteurs(t *testing.T, d *app.Deps, id int64, n, p int) {
	t.Helper()
	for i := range n {
		if _, err := d.DB.Exec(`INSERT INTO totp (utilisateur_id, nom, secret, cree_le, confirme_le) VALUES (?, ?, x'00', 1, 1)`, id, "t"+itoa(int64(i))); err != nil {
			t.Fatal(err)
		}
	}
	for i := range p {
		if _, err := d.DB.Exec(`INSERT INTO passkeys (utilisateur_id, nom, credential_id, cle_publique) VALUES (?, 'p', ?, x'00')`, id, []byte{byte(id), byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestColonneDeuxFA(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compteEleve(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	marc, _ := compte(t, d, "Marc", "technicien")
	compte(t, d, "Nina", "technicien")
	facteurs(t, d, bruno, 2, 0)
	facteurs(t, d, lea, 1, 1)
	facteurs(t, d, marc, 0, 1)
	// A removed or unconfirmed TOTP does not count.
	d.DB.Exec(`INSERT INTO totp (utilisateur_id, nom, secret, cree_le, confirme_le, retire_le) VALUES (?, 'r', x'00', 1, 1, 2)`, marc)
	d.DB.Exec(`INSERT INTO totp (utilisateur_id, nom, secret, cree_le) VALUES (?, 'n', x'00', 1)`, marc)
	requete(h, "POST", "/users", url.Values{"nom": {"Zoé"}, "email": {"zoe@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}}, admin)

	corps := requete(h, "GET", "/settings/users", nil, admin).Body.String()
	for _, m := range []string{"Identifiant", "Double auth.", ">bruno<", ">marc<", ">2 applications<", ">application + passkey<", ">passkey<", "à inscrire", "invitation en attente"} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
	// Expired invitation.
	d.DB.Exec(`UPDATE invitations SET expire_le = 1`)
	if corps := requete(h, "GET", "/settings/users", nil, admin).Body.String(); !strings.Contains(corps, "invitation expirée") {
		t.Error("invitation expirée non signalée")
	}
}

func TestResetDeuxFAAdmin(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, cLea := compte(t, d, "Léa", "technicien")
	facteurs(t, d, lea, 1, 1)
	chemin := "/users/" + itoa(lea) + "/reset-2fa"
	actifs := func() int64 {
		return entier(t, d, `SELECT (SELECT COUNT(*) FROM totp WHERE utilisateur_id = ?1 AND retire_le IS NULL)
			+ (SELECT COUNT(*) FROM passkeys WHERE utilisateur_id = ?1 AND retiree_le IS NULL)`, lea)
	}

	if w := requete(h, "POST", chemin, url.Values{"confirm": {"1"}}, cLea); w.Code != http.StatusForbidden {
		t.Fatalf("technicien : %d", w.Code)
	}
	if w := requete(h, "POST", chemin, url.Values{"confirm": {"1"}}, admin); w.Code != http.StatusForbidden {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	if actifs() != 2 {
		t.Fatal("facteurs retirés sans élévation")
	}
	if _, err := d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton("jeton-eleve"), store.HashJeton(admin.Value), time.Now().Unix(), time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := requete(h, "POST", chemin, url.Values{"elevation": {"jeton-eleve"}}, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("sans confirmation : %d", w.Code)
	}
	if actifs() != 2 {
		t.Fatal("facteurs retirés sans confirmation")
	}
	w := requete(h, "POST", chemin, url.Values{"elevation": {"jeton-eleve"}, "confirm": {"1"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("réinitialisation : %d", w.Code)
	}
	if actifs() != 0 {
		t.Fatal("facteurs non retirés")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.2fa_reset' AND acteur = 'Bruno'`); n != 1 {
		t.Fatalf("journal : %d", n)
	}
}

// evenementsRecus subscribes the test to the bus and returns the received
// events of the given type.
func evenementsRecus(d *app.Deps, typ evenements.Type) <-chan evenements.Evenement {
	c := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == typ {
			c <- e
		}
	})
	return c
}

func recu(t *testing.T, c <-chan evenements.Evenement) evenements.Evenement {
	t.Helper()
	select {
	case e := <-c:
		return e
	case <-time.After(time.Second):
		t.Fatal("aucun événement")
		return evenements.Evenement{}
	}
}

// TestPublicationDroits: modifying an account's rights publishes
// utilisateur.droits (internal) with the account as subject.
func TestPublicationDroits(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	c := evenementsRecus(d, evenements.UtilisateurDroits)
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"1"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if e := recu(t, c); e.SujetID == nil || *e.SujetID != lea {
		t.Fatalf("sujet %v", e.SujetID)
	}
	// A refused input publishes nothing.
	requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "acces": {"certains"}, "sites": {"99"}}, admin)
	select {
	case e := <-c:
		t.Fatalf("publié sur refus : %+v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestPublicationCleRetiree: removing a key publishes
// utilisateur.cle_retiree (internal) with its fingerprint.
func TestPublicationCleRetiree(t *testing.T) {
	d, h := hub(t)
	bruno, c := compte(t, d, "Bruno", "technicien")
	jt := eleve(t, d, c)
	cle, empreinte := cleED25519(t, "portable")
	requete(h, "POST", "/profile/keys", url.Values{"elevation": {jt}, "nom": {"portable"}, "cle": {cle}}, c)
	id := entier(t, d, `SELECT id FROM cles_ssh`)
	evts := evenementsRecus(d, evenements.UtilisateurCleRetiree)
	if w := requete(h, "POST", "/profile/keys/"+itoa(id)+"/remove", url.Values{}, c); w.Code != http.StatusOK {
		t.Fatalf("retrait : %d", w.Code)
	}
	e := recu(t, evts)
	if e.SujetID == nil || *e.SujetID != bruno || e.Detail["empreinte"] != empreinte {
		t.Fatalf("événement %+v", e)
	}
}

// TestComptesSitesCouverts: the accounts list counts the covered sites,
// direct rights and groups, each once; the sheet keeps only the direct
// rights.
func TestComptesSitesCouverts(t *testing.T) {
	d, _ := hub(t)
	sites(t, d)
	ctx := context.Background()
	lea, _, err := Creer(ctx, d, Nouveau{Nom: "Léa", Email: "lea@example.test", Role: "technicien", Sites: []int64{1}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	apptest.AccorderGroupe(t, d.DB, lea, "Est", 1, 2)
	l, err := listerComptes(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0].NbSites != 2 {
		t.Fatalf("comptes : %+v", l)
	}
	if directs, err := sitesDe(ctx, d.DB, lea); err != nil || len(directs) != 1 || directs[0] != 1 {
		t.Fatalf("droits directs : %v %v", directs, err)
	}
}

// TestCompteCreeLangueDeLAdmin: the sheet no longer offers a language;
// the created account takes the admin's, a sent "langue" field is
// ignored.
func TestCompteCreeLangueDeLAdmin(t *testing.T) {
	d, h := hub(t)
	adminID, admin := compteEleve(t, d, "Bruno", "admin")
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = ?`, adminID); err != nil {
		t.Fatal(err)
	}
	if corps := requete(h, "GET", "/settings/users/new", nil, admin).Body.String(); strings.Contains(corps, `name="langue"`) {
		t.Error("formulaire de création avec une langue")
	}
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}, "langue": {"es"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	var langue string
	d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE email = 'lea@exemple.fr'`).Scan(&langue)
	if langue != "en" {
		t.Fatalf("langue %q, en attendu", langue)
	}
}

// TestInvitationLangueDeLAdmin: the invitation page is displayed in the
// language of the admin who created the account.
func TestInvitationLangueDeLAdmin(t *testing.T) {
	d, h := hub(t)
	adminID, admin := compteEleve(t, d, "Bruno", "admin")
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = ?`, adminID); err != nil {
		t.Fatal(err)
	}
	_, jeton := inviter(t, d, h, admin) // sends langue=es
	if corps := requete(h, "GET", "/invite/"+jeton, nil, nil).Body.String(); !strings.Contains(corps, `<html lang="en">`) {
		t.Fatal("invitation hors de la langue de l'admin")
	}
}

// TestModifierCompteGardeSaLangue: modifying an account never changes its
// language, even if the field is sent.
func TestModifierCompteGardeSaLangue(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'es' WHERE id = ?`, lea); err != nil {
		t.Fatal(err)
	}
	if w := requete(h, "POST", "/users/"+itoa(lea), url.Values{"role": {"technicien"}, "acces": {"tous"}, "langue": {"fr"}}, admin); w.Code != http.StatusOK {
		t.Fatalf("statut %d", w.Code)
	}
	if corps := requete(h, "GET", "/settings/users/"+itoa(lea), nil, admin).Body.String(); strings.Contains(corps, `name="langue"`) {
		t.Error("panneau Modifier avec une langue")
	}
	var langue string
	d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE id = ?`, lea).Scan(&langue)
	if langue != "es" {
		t.Fatalf("langue %q, es attendu", langue)
	}
}

// TestPINAChangerSignale: a PIN from before the 8-digit rule stays
// accepted; the account sees an invitation to change it in Mon compte ›
// Accès terrain, the admin sees who still has one in the list (E1).
func TestPINAChangerSignale(t *testing.T) {
	d, h := hub(t)
	id, c := compte(t, d, "Bruno", "admin")
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET pin_empreinte = x'00', pin_le = 1, pin_a_changer = 1 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if b := requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(b, "choisissez un PIN de 8 chiffres au moins") {
		t.Errorf("invitation absente de Mon compte › Accès terrain : %.300s", b[strings.Index(b, "Code PIN"):])
	}
	if b := requete(h, "GET", "/settings/users", nil, c).Body.String(); !strings.Contains(b, "PIN court") {
		t.Error("PIN court absent de la liste")
	}
	d.DB.Exec(`UPDATE utilisateurs SET pin_a_changer = 0 WHERE id = ?`, id)
	if b := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(b, "8 chiffres au moins") {
		t.Error("invitation sans PIN court")
	}
	if b := requete(h, "GET", "/settings/users", nil, c).Body.String(); strings.Contains(b, "PIN court") {
		t.Error("PIN court affiché à tort")
	}
}

// TestFailuresNotLoggedTranslated: the audit page names the line that sums
// up the failures the journal's ceiling dropped.
func TestFailuresNotLoggedTranslated(t *testing.T) {
	for _, langue := range []string{"en", "fr", "es"} {
		if l := i18n.T(langue, journal.ActionNonEcrits); l == journal.ActionNonEcrits {
			t.Errorf("%s: no label", langue)
		}
	}
}

// TestSiteCountPlural: the site counts of the account sheet agree with
// their number, in each language.
func TestSiteCountPlural(t *testing.T) {
	d, h := hub(t)
	adminID, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord')`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		langue, chemin, attendu string
	}{
		{"en", "/settings/users/new", "<b>1</b> site, and any added later"},
		{"es", "/settings/users/new", "<b>1</b> sitio, y los que se añadan"},
		{"fr", "/settings/users/new", "<b>1</b> site, et les suivants"},
		{"en", "/settings/users/" + itoa(adminID), "<b>1</b> site · Administrator group"},
		{"es", "/settings/users/" + itoa(adminID), "<b>1</b> sitio · grupo Administrador"},
		{"fr", "/settings/users/" + itoa(adminID), "<b>1</b> site · groupe Administrateur"},
	} {
		if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = ? WHERE id = ?`, c.langue, adminID); err != nil {
			t.Fatal(err)
		}
		if corps := requete(h, "GET", c.chemin, nil, admin).Body.String(); !strings.Contains(corps, c.attendu) {
			t.Errorf("%s %s : %q absent", c.langue, c.chemin, c.attendu)
		}
	}
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom) VALUES (2, 'Cabinet Est')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET langue = 'en' WHERE id = ?`, adminID); err != nil {
		t.Fatal(err)
	}
	if corps := requete(h, "GET", "/settings/users/"+itoa(lea), nil, admin).Body.String(); !strings.Contains(corps, "<b>2</b> sites, and any added later") {
		t.Error("pluriel absent pour 2 sites")
	}
}
