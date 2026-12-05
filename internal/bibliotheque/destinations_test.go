package bibliotheque

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Destination des fichiers déposés par un script (« Ranger le résultat
// dans ») : résolution en dossier réel, droits, choix proposés.

func reglageResultats(t *testing.T, d *app.Deps) string {
	t.Helper()
	var v string
	d.DB.QueryRow(`SELECT CAST(valeur AS TEXT) FROM reglages WHERE cle = 'dossier_resultats'`).Scan(&v)
	return v
}

// Le nom du dossier créé suit la langue de ctx (celle du lanceur).
func TestDossierResultatsAuPremierUsage(t *testing.T) {
	d, _, g := preparerGarde(t)
	ctx := i18n.AvecLangue(context.Background(), "fr")
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE nom = 'Résultats'`); n != 0 {
		t.Fatal("Résultats existe avant tout usage")
	}
	a, err := DossierResultats(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND nom = 'Résultats' AND parent_id IS NULL AND site_id IS NULL`, a); n != 1 {
		t.Fatalf("dossier %d : pas « Résultats » à la racine de la bibliothèque", a)
	}
	if v := reglageResultats(t, d); v != strconv.FormatInt(a, 10) {
		t.Errorf("réglage : %q", v)
	}
	if b, err := DossierResultats(ctx, d); err != nil || b != a {
		t.Errorf("second usage : %d %v", b, err)
	}

	// Un réglage qui vise un dossier disparu ou un dossier de site est
	// ignoré : on retombe sur « Résultats », sans en créer un second.
	for _, v := range []string{"999", strconv.FormatInt(g.rapports, 10), "n'importe"} {
		if _, err := d.DB.Exec(`UPDATE reglages SET valeur = ? WHERE cle = 'dossier_resultats'`, v); err != nil {
			t.Fatal(err)
		}
		if b, err := DossierResultats(ctx, d); err != nil || b != a {
			t.Errorf("réglage %q : %d %v", v, b, err)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE nom = 'Résultats'`); n != 1 {
		t.Errorf("%d dossiers Résultats", n)
	}
	if _, err := d.DB.Exec(`UPDATE reglages SET valeur = ? WHERE cle = 'dossier_resultats'`, strconv.FormatInt(g.cisco, 10)); err != nil {
		t.Fatal(err)
	}
	if b, err := DossierResultats(ctx, d); err != nil || b != g.cisco {
		t.Errorf("réglage Cisco : %d %v", b, err)
	}
}

func TestReglageDossierResultats(t *testing.T) {
	d, mux, g := preparerGarde(t)
	if w := poster(mux, "/library/folders/"+id(g.cisco)+"/results", nil, technicien); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
	if w := poster(mux, "/library/folders/"+id(g.racine1)+"/results", nil, admin); w.Code != http.StatusConflict {
		t.Errorf("dossier de site : %d", w.Code)
	}
	if v := reglageResultats(t, d); v != "" {
		t.Fatalf("réglage posé : %q", v)
	}
	if w := poster(mux, "/library/folders/"+id(g.cisco)+"/results", url.Values{}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("admin : %d %s", w.Code, w.Body)
	}
	if v := reglageResultats(t, d); v != id(g.cisco) {
		t.Errorf("réglage : %q", v)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'library.audit.results_folder' AND detail = 'Cisco'`); n != 1 {
		t.Errorf("journal : %d", n)
	}
	b := lire(mux, "/library?folder="+id(g.cisco), admin).Body.String()
	if !strings.Contains(b, "Résultats des scripts") {
		t.Errorf("badge absent :\n%s", b)
	}
}

// preparerDestinations ajoute au décor de la garde un boîtier sans site
// (6), un boîtier du site 2 (7) et un sous-dossier du site 1.
func preparerDestinations(t *testing.T) (*app.Deps, gardeSites, int64) {
	t.Helper()
	d, _, g := preparerGarde(t)
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (6, 'Relais-06', NULL, 0), (7, 'Relais-07', 2, 0)`); err != nil {
		t.Fatal(err)
	}
	return d, g, dossier(t, d, &g.racine1, "Configs")
}

func TestResoudreDestination(t *testing.T) {
	d, g, configs := preparerDestinations(t)
	ctx := context.Background()
	resultats, err := DossierResultats(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cas := []struct {
		u           *app.Utilisateur
		boitier     int64
		destination string
		attendu     int64 // -1 : refusé
	}{
		{lea3, 4, "", 0},
		{lea3, 4, agentproto.DestinationSite, g.racine1},
		{lea3, 4, agentproto.DestinationBibliotheque, resultats},
		{lea3, 4, agentproto.DestinationDossier(configs), configs},
		{lea3, 4, agentproto.DestinationDossier(resultats), resultats},
		{lea3, 4, agentproto.DestinationDossier(g.rapports), -1}, // autre site
		{lea3, 4, agentproto.DestinationDossier(g.cisco), -1},    // bibliothèque : admin
		{lea3, 4, agentproto.DestinationDossier(999), -1},
		{lea3, 4, "n'importe", -1},
		{lea3, 7, agentproto.DestinationSite, -1}, // boîtier invisible
		{lea3, 7, agentproto.DestinationBibliotheque, -1},
		{lea3, 6, agentproto.DestinationSite, -1}, // boîtier sans site
		{lea3, 6, agentproto.DestinationBibliotheque, resultats},
		{lea3, 99, agentproto.DestinationBibliotheque, -1},
		{admin, 4, agentproto.DestinationDossier(g.cisco), g.cisco},
		{admin, 4, agentproto.DestinationDossier(g.rapports), -1}, // pas le site du boîtier
		{admin, 7, agentproto.DestinationDossier(g.rapports), g.rapports},
		{technicien, 4, agentproto.DestinationDossier(g.cisco), -1},
		// Exécution locale : seul le boîtier est authentifié (jeton d'agent).
		{nil, 4, agentproto.DestinationSite, g.racine1},
		{nil, 6, agentproto.DestinationBibliotheque, resultats},
		{nil, 4, agentproto.DestinationDossier(configs), -1},
	}
	for _, c := range cas {
		nom := "anonyme"
		if c.u != nil {
			nom = c.u.Nom
		}
		got, err := ResoudreDestination(ctx, d, c.u, c.boitier, c.destination)
		switch {
		case c.attendu < 0 && !errors.Is(err, ErrDestination):
			t.Errorf("%s, boîtier %d, %q : %d %v, refus attendu", nom, c.boitier, c.destination, got, err)
		case c.attendu >= 0 && (err != nil || got != c.attendu):
			t.Errorf("%s, boîtier %d, %q : %d %v, %d attendu", nom, c.boitier, c.destination, got, err, c.attendu)
		}
	}
}

func TestResoudreDestinationCreeLaRacine(t *testing.T) {
	d, _, _ := preparerDestinations(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (3, 'Atelier Sud', 0); INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (8, 'Relais-08', 3, 0)`); err != nil {
		t.Fatal(err)
	}
	got, err := ResoudreDestination(context.Background(), d, admin, 8, agentproto.DestinationSite)
	if err != nil || got == 0 || compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND site_id = 3 AND parent_id IS NULL`, got) != 1 {
		t.Errorf("racine du site 3 : %d %v", got, err)
	}
}

func valeurs(l []formulaire.Option) map[string]formulaire.Option {
	m := map[string]formulaire.Option{}
	for _, o := range l {
		m[o.Valeur] = o
	}
	return m
}

func TestDestinations(t *testing.T) {
	d, g, configs := preparerDestinations(t)
	ctx := context.Background()

	l, defaut, err := Destinations(ctx, d, lea3, 4)
	if err != nil {
		t.Fatal(err)
	}
	m := valeurs(l)
	if defaut != agentproto.DestinationSite || m["site"].Libelle != "Clinique Nord" || m["bibliotheque"].Libelle == "" {
		t.Errorf("boîtier 4 : %q %+v", defaut, l)
	}
	if _, ok := m[agentproto.DestinationDossier(configs)]; !ok {
		t.Errorf("sous-dossier du site absent : %+v", l)
	}
	for _, x := range []int64{g.cisco, g.rapports, g.racine1} {
		if _, ok := m[agentproto.DestinationDossier(x)]; ok {
			t.Errorf("dossier %d proposé à Léa : %+v", x, l)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE nom IN ('Résultats', 'Results')`); n != 0 {
		t.Error("proposer a créé Résultats")
	}
	for _, o := range l {
		if _, err := ResoudreDestination(ctx, d, lea3, 4, o.Valeur); err != nil {
			t.Errorf("%q proposé mais refusé : %v", o.Valeur, err)
		}
	}

	l, defaut, err = Destinations(ctx, d, lea3, 6)
	if m = valeurs(l); err != nil || defaut != agentproto.DestinationBibliotheque || len(l) != 1 {
		t.Errorf("boîtier sans site : %q %+v %v", defaut, l, err)
	}

	l, _, err = Destinations(ctx, d, admin, 4)
	if _, ok := valeurs(l)[agentproto.DestinationDossier(g.cisco)]; err != nil || !ok {
		t.Errorf("admin : Cisco absent : %+v %v", l, err)
	}

	if _, _, err := Destinations(ctx, d, lea3, 7); !errors.Is(err, ErrDestination) {
		t.Errorf("boîtier invisible : %v", err)
	}
}

// TestDossiersSystemeTraduits : le dossier des résultats et son dossier
// Configurations, créés en français, s'affichent dans la langue de qui
// regarde ; la base garde leur nom. Un dossier renommé à la main reste
// tel quel.
func TestDossiersSystemeTraduits(t *testing.T) {
	d, _, _ := preparerGarde(t)
	fr := i18n.AvecLangue(context.Background(), "fr")
	res, err := DossierResultats(fr, d)
	if err != nil {
		t.Fatal(err)
	}
	conf, err := DossierResultatsSensible(fr, d)
	if err != nil {
		t.Fatal(err)
	}
	noms := func(langue string) map[int64]string {
		l, err := arbreOu(i18n.AvecLangue(context.Background(), langue), d, "d.site_id IS NULL", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		m := map[int64]string{}
		for _, n := range l {
			m[n.ID] = n.Nom
		}
		return m
	}
	if m := noms("en"); m[res] != "Results" || m[conf] != "Configurations" {
		t.Fatalf("en : %v", m)
	}
	if m := noms("es"); m[res] != "Resultados" || m[conf] != "Configuraciones" {
		t.Fatalf("es : %v", m)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM dossiers WHERE id = ? AND nom = 'Résultats'`, res); n != 1 {
		t.Fatal("dossier renommé en base")
	}
	if _, err := d.DB.Exec(`UPDATE dossiers SET nom = 'Sorties' WHERE id = ?`, res); err != nil {
		t.Fatal(err)
	}
	if m := noms("es"); m[res] != "Sorties" {
		t.Fatalf("dossier renommé à la main : %v", m)
	}
}
