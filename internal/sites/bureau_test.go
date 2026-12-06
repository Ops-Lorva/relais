package sites

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// nina : technicienne sans aucun droit ; sa session porte le site par
// défaut (sites_visibles), comme celle de Marc.
var (
	ninaBureau = &app.Utilisateur{ID: 5, Nom: "Nina", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{9}}
	marcBureau = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1, 9}}
)

// preparerBureau ajoute au jeu de preparer le site par défaut « Bureau »
// (9), Relais-09 qui y est, les comptes de Marc (Clinique Nord) et de
// Nina (aucun droit) et un groupe Région Est.
func preparerBureau(t *testing.T, d *app.Deps) {
	t.Helper()
	preparerGroupes(t, d)
	apptest.SiteParDefaut(t, d.DB, 9, "Bureau")
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, actif, mdp_hash, cree_le) VALUES
			(5, 'nina@example.test', 'Nina', 'technicien', 0, 1, 'x', 0)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (9, 'Relais-09', 9)`,
		`INSERT INTO boitier_sites (boitier_id, site_id, du) VALUES (9, 9, 100)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// TestBureauOngletsEtAcces : la fiche du site par défaut a les onglets de
// tout site, ouverts à tout technicien ; l'onglet Accès dit « Tous les
// techniciens » pour les techniciens, « Tous les sites » pour l'admin.
func TestBureauOngletsEtAcces(t *testing.T) {
	d, mux := preparer(t)
	preparerBureau(t, d)
	for _, u := range []*app.Utilisateur{admin, lea, marcBureau, ninaBureau} {
		for _, onglet := range []string{"", "/files", "/access"} {
			if w := faire(t, mux, u, "GET", "/sites/9"+onglet, nil); w.Code != 200 {
				t.Errorf("%s, /sites/9%s : %d", u.Nom, onglet, w.Code)
			}
		}
	}
	b := faire(t, mux, ninaBureau, "GET", "/sites/9", nil).Body.String()
	for _, m := range []string{`href="/sites/9/files"`, `href="/sites/9/profiles"`, `href="/sites/9/credentials"`, `href="/sites/9/access"`, "Relais-09"} {
		if !strings.Contains(b, m) {
			t.Errorf("fiche du Bureau : %q absent", m)
		}
	}
	b = faire(t, mux, admin, "GET", "/sites/9/access", nil).Body.String()
	if l := ligneAcces(b, "Bruno"); !strings.Contains(l, "Tous les sites") {
		t.Errorf("Bruno : %q", l)
	}
	for _, nom := range []string{"Marc", "Nina"} {
		if l := ligneAcces(b, nom); !strings.Contains(l, "Tous les techniciens") {
			t.Errorf("%s : %q", nom, l)
		}
	}
	if n := strings.Count(b, `>Marc</a>`); n != 1 {
		t.Errorf("Marc %d fois", n)
	}
}

// TestBureauEnTeteDeListe : le site par défaut ouvre la liste des sites,
// pour l'admin comme pour un technicien sans droit.
func TestBureauEnTeteDeListe(t *testing.T) {
	d, mux := preparer(t)
	preparerBureau(t, d)
	if _, err := d.DB.Exec(`UPDATE sites SET nom = 'Stock' WHERE id = 9`); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*app.Utilisateur{admin, ninaBureau} {
		b := faire(t, mux, u, "GET", "/sites", nil).Body.String()
		i := strings.Index(b, `href="/sites/9"`)
		if i < 0 {
			t.Errorf("%s : Bureau absent", u.Nom)
			continue
		}
		if j := strings.Index(b, `href="/sites/2"`); j >= 0 && j < i {
			t.Errorf("%s : site par défaut après Cabinet Est", u.Nom)
		}
	}
}

// TestBureauFormulaire : le site par défaut se renomme ; il n'a pas de
// groupes (il est déjà ouvert à tous) et le formulaire ne porte aucun
// réglage du marqueur.
func TestBureauFormulaire(t *testing.T) {
	d, mux := preparer(t)
	preparerBureau(t, d)
	b := faire(t, mux, admin, "GET", "/sites/9/edit", nil).Body.String()
	if strings.Contains(b, `data-pick="groupes"`) || strings.Contains(b, "par_defaut") {
		t.Errorf("formulaire du Bureau :\n%s", b)
	}
	w := faire(t, mux, admin, "POST", "/sites/9/edit", url.Values{"nom": {"Atelier"}, "groupes.g": {"1"}, "par_defaut": {"0"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("renommer : %d", w.Code)
	}
	if compter(t, d, `SELECT COUNT(*) FROM sites WHERE id = 9 AND nom = 'Atelier' AND par_defaut = 1`) != 1 {
		t.Error("Bureau non renommé, ou marqueur perdu")
	}
	if compter(t, d, `SELECT COUNT(*) FROM groupe_sites WHERE site_id = 9`) != 0 {
		t.Error("Bureau rangé dans un groupe")
	}
	// Un autre site ne devient pas le site par défaut par le formulaire.
	faire(t, mux, admin, "POST", "/sites/1/edit", url.Values{"nom": {"Clinique Nord"}, "par_defaut": {"1"}})
	if compter(t, d, `SELECT COUNT(*) FROM sites WHERE par_defaut = 1`) != 1 || compter(t, d, `SELECT par_defaut FROM sites WHERE id = 1`) != 0 {
		t.Error("marqueur déplacé par le formulaire")
	}
}

// TestBureauNonSupprimable : aucune adresse ne supprime ni n'archive un
// site ; la base refuse de supprimer le site par défaut.
func TestBureauNonSupprimable(t *testing.T) {
	d, mux := preparer(t)
	preparerBureau(t, d)
	for _, p := range []string{"/sites/9/delete", "/sites/9/retire", "/sites/9/archive", "/sites/9/edit/retire"} {
		if w := faire(t, mux, admin, "POST", p, url.Values{}); w.Code != http.StatusNotFound {
			t.Errorf("POST %s : %d", p, w.Code)
		}
	}
	if _, err := d.DB.Exec(`DELETE FROM sites WHERE id = 9`); err == nil {
		t.Error("site par défaut supprimé")
	}
	if compter(t, d, `SELECT COUNT(*) FROM sites WHERE id = 9`) != 1 {
		t.Error("site par défaut disparu")
	}
}

// TestBureauHorsSelecteur : le sélecteur de sites (accès d'un compte,
// sites d'un groupe) ne propose pas le site par défaut et refuse de
// l'ajouter.
func TestBureauHorsSelecteur(t *testing.T) {
	d, mux := preparer(t)
	preparerBureau(t, d)
	b := faire(t, mux, admin, "GET", "/sites/search?nom=acces&types=gs&q=", nil).Body.String()
	if strings.Contains(b, "Bureau") || !strings.Contains(b, "Clinique Nord") {
		t.Errorf("propositions :\n%s", b)
	}
	b = faire(t, mux, admin, "GET", "/sites/search?nom=acces&types=s&vue=corps&a=%2Bs9", nil).Body.String()
	if strings.Contains(b, `value="9"`) {
		t.Errorf("Bureau ajouté :\n%s", b)
	}
}
