package auth

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

func site(id int64) *int64 { return &id }

var (
	admin      = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: false}
	partout    = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", TousSites: true}
	limiteA2   = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Sites: []int64{2}}
	limiteRien = &app.Utilisateur{ID: 4, Nom: "Marc", Role: "technicien"}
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
		{limiteA2, nil, true},
		{limiteRien, site(2), false},
		{nil, nil, false},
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
