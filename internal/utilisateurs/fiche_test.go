package utilisateurs

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestUsersRedirige: the old page leads to Réglages › Utilisateurs, and
// ?edit=N to the sheet; the identifier is never taken over as is.
func TestUsersRedirige(t *testing.T) {
	d, h := hub(t)
	_, admin := compte(t, d, "Bruno", "admin")
	for chemin, attendu := range map[string]string{
		"/users":        "/settings/users",
		"/users?edit=7": "/settings/users/7",
		"/users?edit=" + url.QueryEscape("7/../../x"): "/settings/users",
		"/users?edit=-3": "/settings/users",
	} {
		w := requete(h, "GET", chemin, nil, admin)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != attendu {
			t.Errorf("%s : %d %q", chemin, w.Code, w.Header().Get("Location"))
		}
	}
}

// TestListeUtilisateursResumeAcces: the list summarises each account's
// access ("Tous", "N sites (G groupes, D directs)") and leads to its
// sheet.
func TestListeUtilisateursResumeAcces(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	d.DB.Exec(`UPDATE utilisateurs SET tous_sites = 0 WHERE id = ?`, lea)
	d.DB.Exec(`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, 3)`, lea)
	apptest.AccorderGroupe(t, d.DB, lea, "Est", 1, 2)
	corps := requete(h, "GET", "/settings/users", nil, admin).Body.String()
	for _, m := range []string{"<h1>Réglages</h1>", `class="on" href="/settings/users" aria-current="page"`, `href="/settings/users/new"`,
		`href="/settings/users/` + itoa(lea) + `"`, "3 sites (1 groupe, 1 direct)", ">Tous<", "Double auth.", "Dernière connexion"} {
		if !strings.Contains(corps, m) {
			t.Errorf("liste sans %q", m)
		}
	}
}

// TestFicheCertainsSites: a limited technician's sheet shows the
// selector; adding a group re-renders without recording, Enregistrer
// grants group and sites.
func TestFicheCertainsSites(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	d.DB.Exec(`UPDATE utilisateurs SET tous_sites = 0 WHERE id = ?`, lea)
	d.DB.Exec(`INSERT INTO groupes_sites (id, nom, cree_le) VALUES (5, 'Ouest', 1)`)
	d.DB.Exec(`INSERT INTO groupe_sites (groupe_id, site_id, ajoute_le) VALUES (5, 1, 1), (5, 2, 1)`)
	chemin := "/settings/users/" + itoa(lea)
	corps := requete(h, "GET", chemin, nil, admin).Body.String()
	for _, m := range []string{`<a href="/settings/users">Utilisateurs</a> / Léa`, `class="colw"`, "<h2>Compte", `name="nom" value="Léa"`,
		`name="email" value="léa@exemple.fr"`, `name="groupe"`, "<h2>Accès aux sites", `value="certains" checked`, `data-pick="acces"`,
		"<h2>Sécurité", `action="/users/` + itoa(lea) + `"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if strings.Contains(corps, `name="langue"`) {
		t.Error("langue sur la fiche")
	}
	// Adding the group: the page is redisplayed, nothing is recorded.
	f := url.Values{"nom": {"Léa"}, "email": {"léa@exemple.fr"}, "role": {"technicien"}, "acces": {"certains"}, "acces.s": {"3"}, "pk": {"acces:+g5"}}
	w := requete(h, "POST", "/users/"+itoa(lea), f, admin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `name="acces.g" value="5"`) {
		t.Fatalf("ajout du groupe : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_groupes WHERE utilisateur_id = ?`, lea); n != 0 {
		t.Fatal("groupe accordé sans enregistrer")
	}
	f.Del("pk")
	f.Set("acces.g", "5")
	if w := requete(h, "POST", "/users/"+itoa(lea), f, admin); w.Code != http.StatusOK {
		t.Fatalf("enregistrer : %d", w.Code)
	}
	if n := entier(t, d, `SELECT COUNT(DISTINCT site_id) FROM sites_ouverts WHERE utilisateur_id = ?`, lea); n != 3 {
		t.Fatalf("%d sites couverts", n)
	}
	if !strings.Contains(requete(h, "GET", chemin, nil, admin).Body.String(), "Ouest") {
		t.Error("groupe absent de la fiche")
	}
	// Name and address are modified here.
	f.Set("nom", "Léa M.")
	f.Set("email", "lea.m@exemple.fr")
	requete(h, "POST", "/users/"+itoa(lea), f, admin)
	if entier(t, d, `SELECT COUNT(*) FROM utilisateurs WHERE id = ? AND nom = 'Léa M.' AND email = 'lea.m@exemple.fr'`, lea) != 1 {
		t.Error("nom ou adresse non enregistrés")
	}
	f.Set("email", "bruno@exemple.fr")
	if w := requete(h, "POST", "/users/"+itoa(lea), f, admin); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `value="bruno@exemple.fr"`) {
		t.Errorf("adresse prise : %d", w.Code)
	}
}

// TestFicheTousLesSites: "Tous les sites" checked, the count of the sites.
func TestFicheTousLesSites(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	corps := requete(h, "GET", "/settings/users/"+itoa(lea), nil, admin).Body.String()
	for _, m := range []string{`value="tous" checked`, `<div class="pk-tot acces-tous"><b>3</b>`} {
		if !strings.Contains(corps, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	// Creation: same sheet, empty, "Créer et inviter".
	corps = requete(h, "GET", "/settings/users/new", nil, admin).Body.String()
	for _, m := range []string{"Nouveau compte", `action="/users"`, "Créer et inviter", `value="tous" checked`} {
		if !strings.Contains(corps, m) {
			t.Errorf("création sans %q", m)
		}
	}
	if strings.Contains(corps, "<h2>Sécurité") || strings.Contains(corps, `name="langue"`) {
		t.Error("création avec Sécurité ou langue")
	}
	if w := requete(h, "GET", "/settings/users/999", nil, admin); w.Code != http.StatusNotFound {
		t.Errorf("inconnu : %d", w.Code)
	}
}

// TestAdminTousSites: an admin sees all the sites, without a selector.
func TestAdminTousSites(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	bruno, admin := compte(t, d, "Bruno", "admin")
	corps := requete(h, "GET", "/settings/users/"+itoa(bruno), nil, admin).Body.String()
	if !strings.Contains(corps, `<div class="pk-tot"><b>3</b> sites · groupe Administrateur</div>`) || strings.Contains(corps, `data-pick="acces"`) {
		t.Error("fiche admin")
	}
}

// TestRetraitSiteFermeAcces: removing a site with one click then saving
// removes the right and publishes the change (internal/acces closes).
func TestRetraitSiteFermeAcces(t *testing.T) {
	d, h := hub(t)
	sites(t, d)
	_, admin := compte(t, d, "Bruno", "admin")
	lea, _ := compte(t, d, "Léa", "technicien")
	base := url.Values{"nom": {"Léa"}, "email": {"léa@exemple.fr"}, "role": {"technicien"}, "acces": {"certains"}, "acces.s": {"1", "3"}}
	requete(h, "POST", "/users/"+itoa(lea), base, admin)
	f := url.Values{}
	for k, v := range base {
		f[k] = v
	}
	f.Set("pk", "acces:-s3")
	corps := requete(h, "POST", "/users/"+itoa(lea), f, admin).Body.String()
	if strings.Contains(corps, `name="acces.s" value="3"`) || !strings.Contains(corps, `name="acces.s" value="1"`) {
		t.Fatal("retrait non affiché")
	}
	c := evenementsRecus(d, evenements.UtilisateurDroits)
	f.Del("pk")
	f["acces.s"] = []string{"1"}
	requete(h, "POST", "/users/"+itoa(lea), f, admin)
	if n := entier(t, d, `SELECT COUNT(*) FROM utilisateur_sites WHERE utilisateur_id = ?`, lea); n != 1 {
		t.Fatalf("%d droits", n)
	}
	if e := recu(t, c); e.SujetID == nil || *e.SujetID != lea {
		t.Fatal("changement non publié")
	}
}
