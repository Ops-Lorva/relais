package auth

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
)

func site(id int64) *int64 { return &id }

var (
	admin      = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: false}
	partout    = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	limiteA2   = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	limiteRien = &app.Utilisateur{ID: 4, Nom: "Marc", Role: "technicien", Droits: droits.Technicien()}
)

func TestPeutVoirSite(t *testing.T) {
	cas := []struct {
		u    *app.Utilisateur
		site *int64
		voit bool
	}{
		{admin, site(3), true},
		{partout, site(3), true},
		{limiteA2, site(2), true},
		{limiteA2, site(3), false},
		{limiteRien, site(2), false},
		{nil, nil, false},
		// Boîtier sans site : admin seulement, comme PeutAgir (I2).
		{admin, nil, true},
		{partout, nil, false},
		{limiteA2, nil, false},
	}
	for _, c := range cas {
		if got := PeutVoirSite(c.u, c.site); got != c.voit {
			t.Errorf("%+v site %v : %v", c.u, c.site, got)
		}
	}
}

func TestFiltreBoitiers(t *testing.T) {
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (2, 'Clinique Nord'), (3, 'Cabinet Est')`,
		`INSERT INTO boitiers (nom, site_id) VALUES ('Relais-01', 2), ('Relais-02', 3), ('Relais-03', NULL)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	noms := func(u *app.Utilisateur) []string {
		frag, args := FiltreBoitiers(u, "b")
		rows, err := d.DB.Query(`SELECT b.nom FROM boitiers b WHERE `+frag+` ORDER BY b.nom`, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var n []string
		for rows.Next() {
			var s string
			rows.Scan(&s)
			n = append(n, s)
		}
		return n
	}
	tous := []string{"Relais-01", "Relais-02", "Relais-03"}
	if got := noms(admin); !slices.Equal(got, tous) {
		t.Errorf("admin : %v", got)
	}
	if got := noms(partout); !slices.Equal(got, tous) {
		t.Errorf("tous sites : %v", got)
	}
	if got := noms(limiteA2); !slices.Equal(got, []string{"Relais-01", "Relais-03"}) {
		t.Errorf("limité au site 2 : %v", got)
	}
	if got := noms(limiteRien); !slices.Equal(got, []string{"Relais-03"}) {
		t.Errorf("sans site : %v", got)
	}
	if got := noms(nil); len(got) != 0 {
		t.Errorf("anonyme : %v", got)
	}
	if frag, _ := FiltreBoitiers(admin, "b"); frag != "1=1" {
		t.Errorf("admin : %q", frag)
	}
}

func TestAdmin(t *testing.T) {
	h := Admin(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	for _, c := range []struct {
		u    *app.Utilisateur
		code int
	}{{admin, 200}, {partout, 403}, {nil, 403}} {
		r := httptest.NewRequest("GET", "/settings", nil)
		if c.u != nil {
			r = apptest.ConnecterComme(r, c.u)
		}
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != c.code {
			t.Errorf("%+v : %d", c.u, w.Code)
		}
	}
}

// sitesDeSession ouvre une session web du compte id et rend les sites
// que le middleware charge pour lui.
func sitesDeSession(t *testing.T, d *app.Deps, id int64) (sites []int64, tous bool) {
	t.Helper()
	jeton := "session-groupes-" + strconv.FormatInt(id, 10)
	if _, err := d.DB.Exec(`INSERT OR IGNORE INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	var u *app.Utilisateur
	h := Middleware(d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { u = app.UtilisateurDe(r.Context()) }))
	r := httptest.NewRequest("GET", "/devices", nil)
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: jeton})
	h.ServeHTTP(httptest.NewRecorder(), r)
	if u == nil {
		t.Fatalf("compte %d : pas de session", id)
	}
	return u.Sites, u.TousSites || u.EstAdmin()
}

// preparerGroupes : sites 1 à 3 ; 1 admin, 2 technicien « tous sites »,
// 3 technicien limité au site 1 en direct et aux sites 1 et 2 par groupe.
func preparerGroupes(t *testing.T) (*app.Deps, int64) {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Nord'), (2, 'Est'), (3, 'Sud')`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'a@example.test', 'A', 'admin', 0, 'x', 0), (2, 'b@example.test', 'B', 'technicien', 1, 'x', 0),
			(3, 'c@example.test', 'C', 'technicien', 0, 'x', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (3, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	g := apptest.AccorderGroupe(t, d.DB, 3, "Région", 1, 2)
	apptest.AccorderGroupe(t, d.DB, 1, "Admin", 3)
	apptest.AccorderGroupe(t, d.DB, 2, "Tous", 3)
	return d, g
}

// TestSitesParGroupe : la session d'un technicien limité porte ses sites
// directs et ceux de ses groupes, une fois chacun ; plus après
// l'archivage du groupe.
func TestSitesParGroupe(t *testing.T) {
	d, g := preparerGroupes(t)
	if sites, _ := sitesDeSession(t, d, 3); !slices.Equal(sites, []int64{1, 2}) {
		t.Fatalf("sites : %v", sites)
	}
	apptest.ArchiverGroupe(t, d.DB, g)
	if sites, _ := sitesDeSession(t, d, 3); !slices.Equal(sites, []int64{1}) {
		t.Fatalf("après archivage : %v", sites)
	}
}

// TestAdminEtTousSitesInchanges : un groupe accordé à un admin ou à un
// compte « tous sites » ne restreint rien.
func TestAdminEtTousSitesInchanges(t *testing.T) {
	d, _ := preparerGroupes(t)
	for _, id := range []int64{1, 2} {
		if sites, tous := sitesDeSession(t, d, id); !tous || sites != nil {
			t.Errorf("compte %d : %v %v", id, sites, tous)
		}
	}
}

// TestPeutAgirSansSite : un boîtier sans site (donnée d'avant le site par
// défaut, boîtier révoqué) : admin seulement, pas un technicien « tous
// sites ».
func TestPeutAgirSansSite(t *testing.T) {
	for _, c := range []struct {
		u    *app.Utilisateur
		peut bool
	}{{admin, true}, {partout, false}, {limiteA2, false}, {nil, false}} {
		if got := PeutAgir(c.u, nil); got != c.peut {
			t.Errorf("%+v : %v", c.u, got)
		}
	}
	if !PeutAgir(partout, site(3)) || !PeutAgir(limiteA2, site(2)) || PeutAgir(limiteA2, site(3)) {
		t.Error("sites nommés")
	}
}

// TestSessionSiteParDefaut : la session de tout technicien limité porte
// le site par défaut, en plus de ses sites ouverts, même sans aucun droit.
func TestSessionSiteParDefaut(t *testing.T) {
	d, _ := preparerGroupes(t)
	apptest.SiteParDefaut(t, d.DB, 9, "Bureau")
	if _, err := d.DB.Exec(`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
		(4, 'd@example.test', 'D', 'technicien', 0, 'x', 0)`); err != nil {
		t.Fatal(err)
	}
	if sites, _ := sitesDeSession(t, d, 3); !slices.Equal(sites, []int64{1, 2, 9}) {
		t.Errorf("technicien limité : %v", sites)
	}
	if sites, _ := sitesDeSession(t, d, 4); !slices.Equal(sites, []int64{9}) {
		t.Errorf("technicien sans droit : %v", sites)
	}
	u := &app.Utilisateur{ID: 4, Role: "technicien", Droits: droits.Technicien(), Sites: []int64{9}}
	if !PeutVoirSite(u, site(9)) || !PeutAgir(u, site(9)) || PeutAgir(u, site(1)) {
		t.Error("site par défaut : voir et agir")
	}
}

// TestUtilisateurActif : chargé par son id, un compte porte ses droits et
// les mêmes sites que sa session ; un compte désactivé ou inconnu : nil.
func TestUtilisateurActif(t *testing.T) {
	d, _ := preparerGroupes(t)
	apptest.SiteParDefaut(t, d.DB, 9, "Bureau")
	u, langue, err := UtilisateurActif(t.Context(), d, 3)
	if err != nil || u == nil {
		t.Fatalf("%v %v", u, err)
	}
	if session, _ := sitesDeSession(t, d, 3); u.Nom != "C" || langue == "" || !slices.Equal(u.Sites, session) || !u.Peut(droits.ConsoleOuvrir) {
		t.Errorf("compte 3 : %+v %q, session %v", u, langue, session)
	}
	if u, _, err := UtilisateurActif(t.Context(), d, 2); err != nil || u == nil || !u.TousSites || u.Sites != nil {
		t.Errorf("tous sites : %+v %v", u, err)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{3, 42} {
		if u, _, err := UtilisateurActif(t.Context(), d, id); err != nil || u != nil {
			t.Errorf("compte %d : %+v %v", id, u, err)
		}
	}
}
