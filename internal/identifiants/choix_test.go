package identifiants

import (
	"context"
	"strconv"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/formulaire"
)

func valeurs(opts []formulaire.Option) []string {
	var v []string
	for _, o := range opts {
		v = append(v, o.Valeur)
	}
	return v
}

func TestChoixParPortee(t *testing.T) {
	d := preparer(t)
	ctx := apptestFr()
	globalArchive(t, d, "Global")
	s1 := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	b4 := ajouter(t, d, Identifiant{Nom: "Relais-04", Portee: PorteeBoitier, BoitierID: 4}, complet())
	ajouter(t, d, Identifiant{Nom: "Relais-05", Portee: PorteeBoitier, BoitierID: 5}, complet())
	p1 := ajouter(t, d, Identifiant{Nom: "Cœur", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())
	ajouter(t, d, Identifiant{Nom: "Accès", Portee: PorteePort, BoitierID: 4, Port: "console2"}, complet())
	retire := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeSite, SiteID: 1}, complet())
	if err := retirer(context.Background(), d, admin, retire); err != nil {
		t.Fatal(err)
	}
	ids := func(n ...int64) []string {
		var s []string
		for _, i := range n {
			s = append(s, strconv.FormatInt(i, 10))
		}
		return s
	}
	cas := []struct {
		nom     string
		u       *app.Utilisateur
		boitier int64
		port    string
		attendu []string
	}{
		{"port", admin, 4, "console1", ids(p1, b4, s1)},
		{"sans port", marcNord, 4, "", ids(b4, s1)},
		{"port sans identifiant", lea, 4, "console3", ids(b4, s1)},
		{"autre site", marcNord, 5, "", nil},
		{"boîtier inconnu", admin, 99, "", nil},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			opts, defaut := Choisir(ctx, d, c.u, c.boitier, c.port)
			if got := valeurs(opts); !egal(got, c.attendu) {
				t.Fatalf("options %v, %v attendues", got, c.attendu)
			}
			var attenduDefaut int64
			if len(c.attendu) > 0 {
				attenduDefaut, _ = strconv.ParseInt(c.attendu[0], 10, 64)
			}
			if defaut != attenduDefaut {
				t.Errorf("défaut %d, %d attendu", defaut, attenduDefaut)
			}
		})
	}
	opts, _ := Choisir(ctx, d, admin, 4, "console1")
	if opts[0].Libelle != "Cœur" || opts[0].Groupe == "" || opts[0].Groupe == opts[2].Groupe {
		t.Errorf("libellés et groupes : %+v", opts)
	}
}

func egal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestCoffrePermis: except for the admin, the vault only counts towards a
// connection declared on the box.
func TestCoffrePermis(t *testing.T) {
	tech := &app.Utilisateur{ID: 2, Role: "technicien", Droits: droits.Technicien()}
	for _, c := range []struct {
		u        *app.Utilisateur
		declaree bool
		attendu  bool
	}{{tech, true, true}, {tech, false, false}, {admin, false, true}, {admin, true, true}, {nil, true, false}} {
		if CoffrePermis(c.u, c.declaree) != c.attendu {
			t.Errorf("%+v, déclarée %v : %v attendu", c.u, c.declaree, c.attendu)
		}
	}
}

// TestChoixSansGlobal (red team J6, 0.7 redesign): a global one is never
// offered, archived or not; the site's credential is offered by default.
func TestChoixSansGlobal(t *testing.T) {
	d := preparer(t)
	ctx := apptestFr()
	globalArchive(t, d, "Global")
	if _, err := d.DB.Exec(`INSERT INTO identifiants (nom, portee, cree_le) VALUES ('Global vivant', 'global', 0)`); err != nil {
		t.Fatal(err)
	}
	if opts, defaut := Choisir(ctx, d, admin, 4, "console1"); len(opts) != 0 || defaut != 0 {
		t.Fatalf("global proposé : %+v, défaut %d", opts, defaut)
	}
	s1 := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	opts, defaut := Choisir(ctx, d, admin, 4, "console1")
	if len(opts) != 1 || defaut != s1 || opts[0].SansDefaut {
		t.Fatalf("site seul : %+v, défaut %d", opts, defaut)
	}
}
