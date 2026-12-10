package bibliotheque

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Folders per site: one tree per site, created on first need, in the
// library under "Sites".

func TestRacineSiteAuPremierBesoin(t *testing.T) {
	d, _, _ := preparerGarde(t)
	ctx := context.Background()
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0)`); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id = 3`); n != 0 {
		t.Fatalf("%d dossiers avant tout besoin", n)
	}
	a, err := RacineSite(ctx, d, 3)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RacineSite(ctx, d, 3)
	if err != nil || a != b {
		t.Fatalf("seconde racine : %d %d %v", a, b, err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id = 3 AND parent_id IS NULL AND nom = ''`); n != 1 {
		t.Errorf("%d racines", n)
	}
	if _, err := RacineSite(ctx, d, 99); !errors.Is(err, errIntrouvable) {
		t.Errorf("site inconnu : %v", err)
	}
}

// TestFilDossierDeSite: a site folder still opens by its address, its
// breadcrumb carries the site's name; an invisible site does not open.
func TestFilDossierDeSite(t *testing.T) {
	_, mux, g := preparerGarde(t)
	b := lire(mux, "/library?folder="+id(g.racine1), admin).Body.String()
	if !strings.Contains(b, `aria-current="page">Clinique Nord<`) {
		t.Errorf("fil d'Ariane :\n%s", b)
	}
	if w := lire(mux, "/library?folder="+id(g.racine2), lea3); w.Code != http.StatusNotFound {
		t.Errorf("site invisible : %d", w.Code)
	}
}

func TestDossierDeSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	w := poster(mux, "/library/folders", url.Values{"parent": {id(g.racine1)}, "nom": {"Rapports"}}, admin)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d %s", w.Code, w.Body)
	}
	// The same name exists at site 2 and may exist in the library.
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE nom = 'Rapports' AND site_id = 1 AND parent_id = ?`, g.racine1); n != 1 {
		t.Fatalf("%d dossiers Rapports au site 1", n)
	}
	dossier(t, d, nil, "Rapports")
	rapports1 := int64(compter(t, d, `SELECT id FROM dossiers WHERE nom = 'Rapports' AND site_id = 1`))
	if w := servir(mux, requeteEnvoi(t, rapports1, "bilan.md", []byte("# Bilan")), admin); w.Code != http.StatusSeeOther {
		t.Fatalf("envoi : %d", w.Code)
	}
	b := lire(mux, "/library?folder="+id(rapports1), lea3).Body.String()
	for _, attendu := range []string{"Clinique Nord", "Rapports", "bilan.md"} {
		if !strings.Contains(b, attendu) {
			t.Errorf("%q absent :\n%s", attendu, b)
		}
	}
	// Léa reads, writing stays with the admin as in the whole library.
	if w := poster(mux, "/library/folders", url.Values{"parent": {id(g.racine1)}, "nom": {"Lea"}}, lea3); w.Code != http.StatusForbidden {
		t.Errorf("création par Léa : %d", w.Code)
	}
}

func TestRacineSiteIntouchable(t *testing.T) {
	d, mux, g := preparerGarde(t)
	avant := etat(t, d)
	for chemin, v := range map[string]url.Values{
		"/library/folders/" + id(g.racine1) + "/rename": {"nom": {"Autre"}},
		"/library/folders/" + id(g.racine1) + "/move":   {"parent": {id(g.cisco)}},
		"/library/folders/" + id(g.racine2) + "/delete": {},
		"/library/move": {"dossier": {id(g.racine1)}, "vers": {id(g.cisco)}},
	} {
		if w := poster(mux, chemin, v, admin); w.Code != http.StatusConflict {
			t.Errorf("POST %s : %d", chemin, w.Code)
		}
	}
	if _, _, err := supprimerDossier(context.Background(), d, g.racine1); err == nil {
		t.Error("racine vidée puis supprimée")
	}
	if apres := etat(t, d); apres != avant {
		t.Errorf("arbre modifié :\n%s\n%s", avant, apres)
	}
}

func TestDeplacementEntreSitesRefuse(t *testing.T) {
	d, mux, g := preparerGarde(t)
	sous1 := dossier(t, d, &g.racine1, "Configs")
	avant := etat(t, d)
	for _, v := range []url.Values{
		{"dossier": {id(g.rapports)}, "vers": {id(g.racine1)}}, // site 2 → site 1
		{"dossier": {id(sous1)}, "vers": {id(g.rapports)}},     // site 1 → site 2
		{"dossier": {id(sous1)}, "vers": {""}},                 // site → library
		{"dossier": {id(sous1)}, "vers": {id(g.cisco)}},
		{"dossier": {id(g.cisco)}, "vers": {id(g.racine1)}}, // library → site
	} {
		if w := poster(mux, "/library/move", v, admin); w.Code != http.StatusConflict {
			t.Errorf("glisser %v : %d", v, w.Code)
		}
	}
	if w := poster(mux, "/library/folders/"+id(sous1)+"/move", url.Values{"parent": {id(g.racine2)}}, admin); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), "site") {
		t.Errorf("formulaire : %d", w.Code)
	}
	if apres := etat(t, d); apres != avant {
		t.Errorf("arbre modifié :\n%s\n%s", avant, apres)
	}
	// Within one site, moving stays allowed.
	autre := dossier(t, d, &g.racine2, "Archives")
	if w := poster(mux, "/library/move", url.Values{"dossier": {id(autre)}, "vers": {id(g.rapports)}}, admin); w.Code != http.StatusSeeOther {
		t.Errorf("même site : %d", w.Code)
	}
}

// The menu of a site folder only offers parents of that site, and no menu
// on the root.
func TestMenuDossierDeSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	sous1 := dossier(t, d, &g.racine1, "Configs")
	b := lire(mux, "/library?folder="+id(sous1), admin).Body.String()
	_, menu, _ := strings.Cut(b, `action="/library/folders/`+id(sous1)+`/move"`)
	menu, _, _ = strings.Cut(menu, "</form>")
	if !strings.Contains(menu, `value="`+id(g.racine1)+`"`) || strings.Contains(menu, `value="`+id(g.cisco)+`"`) ||
		strings.Contains(menu, `value="`+id(g.racine2)+`"`) || strings.Contains(menu, `<option value=""`) {
		t.Errorf("parents proposés :\n%s", menu)
	}
	b = lire(mux, "/library?folder="+id(g.racine1), admin).Body.String()
	if strings.Contains(b, "/library/folders/"+id(g.racine1)+"/rename") || strings.Contains(b, "/library/folders/"+id(g.racine1)+"/delete") {
		t.Error("menu sur la racine d'un site")
	}
	if !strings.Contains(b, `name="parent" value="`+id(g.racine1)+`"`) {
		t.Error("création de sous-dossier absente à la racine du site")
	}
}

func TestContenuSite(t *testing.T) {
	d, _, g := preparerGarde(t)
	ctx := context.Background()
	c, err := ContenuSite(ctx, d, 2)
	if err != nil {
		t.Fatal(err)
	}
	if c.Racine != g.racine2 || len(c.Dossiers) != 1 || c.Dossiers[0].Nom != "Rapports" || c.Dossiers[0].Compte != 1 || len(c.Fichiers) != 0 {
		t.Errorf("site 2 : %+v", c)
	}
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0)`); err != nil {
		t.Fatal(err)
	}
	if c, err := ContenuSite(ctx, d, 3); err != nil || c.Racine != 0 {
		t.Errorf("site sans arbre : %+v %v", c, err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE site_id = 3`); n != 0 {
		t.Error("la lecture a créé l'arbre")
	}
}
