package identifiants

import (
	"context"
	"strconv"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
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
	g := ajouter(t, d, Identifiant{Nom: "Global", Portee: PorteeGlobal}, complet())
	s1 := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	ajouter(t, d, Identifiant{Nom: "Est", Portee: PorteeSite, SiteID: 2}, complet())
	b4 := ajouter(t, d, Identifiant{Nom: "Relais-04", Portee: PorteeBoitier, BoitierID: 4}, complet())
	ajouter(t, d, Identifiant{Nom: "Relais-05", Portee: PorteeBoitier, BoitierID: 5}, complet())
	p1 := ajouter(t, d, Identifiant{Nom: "Cœur", Portee: PorteePort, BoitierID: 4, Port: "console1"}, complet())
	ajouter(t, d, Identifiant{Nom: "Accès", Portee: PorteePort, BoitierID: 4, Port: "console2"}, complet())
	retire := ajouter(t, d, Identifiant{Nom: "Ancien", Portee: PorteeGlobal}, complet())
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
		{"port", admin, 4, "console1", ids(p1, b4, s1, g)},
		{"sans port", marcNord, 4, "", ids(b4, s1, g)},
		{"port sans identifiant", lea, 4, "console3", ids(b4, s1, g)},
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
	if opts[0].Libelle != "Cœur" || opts[0].Groupe == "" || opts[0].Groupe == opts[3].Groupe {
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

// TestCoffrePermis : hors admin, le coffre ne vaut que vers une connexion
// déclarée sur le boîtier.
func TestCoffrePermis(t *testing.T) {
	tech := &app.Utilisateur{ID: 2, Role: "technicien"}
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

// TestChoixGlobalSansDefaut (red team J6) : le global reste proposé mais
// n'est jamais l'identifiant par défaut (SansDefaut) : un humain le
// choisit explicitement.
func TestChoixGlobalSansDefaut(t *testing.T) {
	d := preparer(t)
	ctx := apptestFr()
	g := ajouter(t, d, Identifiant{Nom: "Global", Portee: PorteeGlobal}, complet())
	opts, defaut := Choisir(ctx, d, admin, 4, "console1")
	if len(opts) != 1 || opts[0].Valeur != strconv.FormatInt(g, 10) || !opts[0].SansDefaut || defaut != 0 {
		t.Fatalf("global seul : %+v, défaut %d", opts, defaut)
	}
	s1 := ajouter(t, d, Identifiant{Nom: "Nord", Portee: PorteeSite, SiteID: 1}, complet())
	opts, defaut = Choisir(ctx, d, admin, 4, "console1")
	if defaut != s1 || opts[0].SansDefaut || !opts[1].SansDefaut {
		t.Fatalf("site et global : %+v, défaut %d", opts, defaut)
	}
}
