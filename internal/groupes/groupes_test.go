package groupes

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/publication"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
)

// preparer : sites 1 (Clinique Nord), 2 (Cabinet Est), 3 (Agence Sud) ;
// boîtiers 4 (site 2) et 5 (site 3) ; comptes 1 (admin), 2 (Léa,
// technicienne du site 1), 3 (Marc, technicien sans site).
func preparer(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0), (3, 'Agence Sud', 0)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (4, 'Relais-04', 2), (5, 'Relais-05', 3)`,
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0),
			(2, 'lea@example.test', 'Léa', 'technicien', 0, 'x', 0),
			(3, 'marc@example.test', 'Marc', 'technicien', 0, 'x', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s : %v", q, err)
	}
	return n
}

// sitesDe rend les sites ouverts au compte, triés.
func sitesDe(t *testing.T, d *app.Deps, u int64) []int64 {
	t.Helper()
	rows, err := d.DB.Query(`SELECT DISTINCT site_id FROM sites_ouverts WHERE utilisateur_id = ? ORDER BY site_id`, u)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []int64
	for rows.Next() {
		var s int64
		rows.Scan(&s)
		l = append(l, s)
	}
	return l
}

func exiger(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestGroupeSansSuppression : créer, renommer, remplir, accorder, puis
// tout retirer et archiver ne supprime aucune ligne ; seuls les admins
// écrivent ; chaque écriture est journalisée.
func TestGroupeSansSuppression(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	if _, err := Creer(ctx, d, lea, "Région Est"); !errors.Is(err, ErrRefuse) {
		t.Errorf("technicien crée : %v", err)
	}
	g, err := Creer(ctx, d, bruno, "  Région Est ")
	exiger(t, err)
	exiger(t, Renommer(ctx, d, bruno, g, "Est"))
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{2, 3, 2}))
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{3})) // déjà dedans : rien
	if err := AjouterSites(ctx, d, bruno, g, []int64{9}); !errors.Is(err, ErrSite) {
		t.Errorf("site inconnu : %v", err)
	}
	exiger(t, Accorder(ctx, d, bruno, 3, g))
	if err := Accorder(ctx, d, bruno, 9, g); !errors.Is(err, ErrCompte) {
		t.Errorf("compte inconnu : %v", err)
	}
	for _, f := range []func() error{
		func() error { return Renommer(ctx, d, lea, g, "x") },
		func() error { return AjouterSites(ctx, d, lea, g, []int64{1}) },
		func() error { return RetirerSite(ctx, d, lea, g, 2) },
		func() error { return Accorder(ctx, d, lea, 2, g) },
		func() error { return RetirerAccord(ctx, d, lea, 3, g) },
		func() error { return Archiver(ctx, d, lea, g) },
	} {
		if err := f(); !errors.Is(err, ErrRefuse) {
			t.Errorf("technicien écrit : %v", err)
		}
	}
	l, err := Lister(ctx, d)
	if err != nil || len(l) != 1 || l[0].Nom != "Est" || l[0].Sites != 2 || l[0].Comptes != 1 {
		t.Fatalf("Lister : %+v %v", l, err)
	}
	if s, _ := SitesDe(ctx, d, g); !slices.Equal(s, []int64{2, 3}) {
		t.Errorf("SitesDe : %v", s)
	}
	if c, _ := ComptesDuGroupe(ctx, d, g); !slices.Equal(c, []int64{3}) {
		t.Errorf("ComptesDuGroupe : %v", c)
	}
	if gs, _ := GroupesDeSite(ctx, d, 2); len(gs) != 1 || gs[0].ID != g {
		t.Errorf("GroupesDeSite : %+v", gs)
	}

	exiger(t, RetirerSite(ctx, d, bruno, g, 2))
	exiger(t, RetirerAccord(ctx, d, bruno, 3, g))
	exiger(t, Archiver(ctx, d, bruno, g))
	if err := AjouterSites(ctx, d, bruno, g, []int64{1}); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("groupe archivé rempli : %v", err)
	}
	if l, _ := Lister(ctx, d); len(l) != 0 {
		t.Errorf("groupe archivé listé : %+v", l)
	}
	for q, n := range map[string]int{
		`SELECT COUNT(*) FROM groupes_sites WHERE retire_le IS NOT NULL`:                        1,
		`SELECT COUNT(*) FROM groupe_sites`:                                                     2,
		`SELECT COUNT(*) FROM groupe_sites WHERE site_id = 2 AND retire_le IS NOT NULL`:         1,
		`SELECT COUNT(*) FROM utilisateur_groupes WHERE retire_le IS NOT NULL`:                  1,
		`SELECT COUNT(*) FROM journal WHERE action LIKE 'journal.group_%' AND acteur = 'Bruno'`: 7,
	} {
		if got := compter(t, d, q); got != n {
			t.Errorf("%s : %d, attendu %d", q, got, n)
		}
	}
}

// TestNomDeGroupe : le nom est gardé tel quel (espaces de bord ôtés),
// balises comprises : il n'est jamais interprété, les gabarits
// l'échappent ; vide, trop long ou porteur d'un caractère de contrôle, il
// est refusé.
func TestNomDeGroupeEchappe(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	hostile := `<img src=x onerror=alert(1)>"'`
	g, err := Creer(ctx, d, bruno, hostile)
	exiger(t, err)
	var nom string
	d.DB.QueryRow(`SELECT nom FROM groupes_sites WHERE id = ?`, g).Scan(&nom)
	if nom != hostile {
		t.Errorf("nom gardé : %q", nom)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.group_created' AND detail = ?`, hostile); n != 1 {
		t.Errorf("journal : %d", n)
	}
	for _, mauvais := range []string{"", "   ", "a\nb", "a\x00b", strings.Repeat("é", 81)} {
		if _, err := Creer(ctx, d, bruno, mauvais); !errors.Is(err, ErrNom) {
			t.Errorf("%q : %v", mauvais, err)
		}
		if err := Renommer(ctx, d, bruno, g, mauvais); !errors.Is(err, ErrNom) {
			t.Errorf("renommer %q : %v", mauvais, err)
		}
	}
}

// TestSiteAjouteCouvertDOffice : un compte à qui le groupe est accordé
// voit aussitôt un site ajouté au groupe ; Couverts compte sans doublon
// sites directs et sites des groupes.
func TestSiteAjouteCouvertDOffice(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	g, err := Creer(ctx, d, bruno, "Région")
	exiger(t, err)
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{2}))
	exiger(t, Accorder(ctx, d, bruno, 2, g))
	if got := sitesDe(t, d, 2); !slices.Equal(got, []int64{1, 2}) {
		t.Fatalf("sites de Léa : %v", got)
	}
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{3, 1}))
	if got := sitesDe(t, d, 2); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("site ajouté : %v", got)
	}
	if n, err := Couverts(ctx, d, []int64{1}, []int64{g}); err != nil || n != 3 {
		t.Errorf("Couverts : %d %v", n, err)
	}
	if n, err := Couverts(ctx, d, []int64{1, 1}, nil); err != nil || n != 1 {
		t.Errorf("Couverts sans groupe : %d %v", n, err)
	}
}

// fermeurTest tient des terminaux ouverts : compte → boîtiers.
type fermeurTest struct {
	mu      sync.Mutex
	ouverts map[int64][]int64
}

func (f *fermeurTest) FermerUtilisateur(u int64, garder func(int64) bool) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	f.ouverts[u] = slices.DeleteFunc(f.ouverts[u], func(b int64) bool {
		if garder(b) {
			return false
		}
		n++
		return true
	})
	return n
}

func (f *fermeurTest) de(u int64) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ouverts[u])
}

// attendreFermes attend que le compte n'ait plus que garde d'ouvert.
func attendreFermes(t *testing.T, f *fermeurTest, u int64, garde []int64) {
	t.Helper()
	fin := time.Now().Add(2 * time.Second)
	for !slices.Equal(f.de(u), garde) {
		if time.Now().After(fin) {
			t.Fatalf("compte %d : %v ouverts, %v attendus", u, f.de(u), garde)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRetraitGroupeFerme (Review Focus 3) : retirer un site du groupe,
// retirer le groupe à un compte ou archiver le groupe publie
// utilisateur.droits pour chaque compte qui perd un site ; internal/acces
// ferme alors ses terminaux sur les boîtiers de ces sites, et eux seuls.
func TestRetraitGroupeFerme(t *testing.T) {
	d := preparer(t)
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	f := &fermeurTest{ouverts: map[int64][]int64{}}
	acces.Enregistrer(f)
	t.Cleanup(func() { acces.Retirer(f) })
	acces.Demarrer(ctx, d)
	var mu sync.Mutex
	var droits []int64
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type == evenements.UtilisateurDroits && e.SujetID != nil {
			mu.Lock()
			droits = append(droits, *e.SujetID)
			mu.Unlock()
		}
	})

	g, err := Creer(ctx, d, bruno, "Région")
	exiger(t, err)
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{2, 3}))
	exiger(t, Accorder(ctx, d, bruno, 3, g))
	exiger(t, Accorder(ctx, d, bruno, 2, g))
	// Marc a un terminal sur Relais-04 (site 2) et Relais-05 (site 3).
	f.mu.Lock()
	f.ouverts[3] = []int64{4, 5}
	f.mu.Unlock()

	exiger(t, RetirerSite(ctx, d, bruno, g, 2))
	attendreFermes(t, f, 3, []int64{5})
	f.mu.Lock()
	f.ouverts[3] = []int64{5}
	f.mu.Unlock()
	exiger(t, RetirerAccord(ctx, d, bruno, 3, g))
	attendreFermes(t, f, 3, nil)

	f.mu.Lock()
	f.ouverts[2] = []int64{5}
	f.mu.Unlock()
	exiger(t, Archiver(ctx, d, bruno, g))
	attendreFermes(t, f, 2, nil)

	// Seuls les comptes qui perdent un site sont signalés : Léa et Marc
	// (site 2), Marc (site 3), Léa (site 3) ; jamais l'admin.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(droits, []int64{2, 3, 3, 2}) {
		t.Errorf("utilisateur.droits publiés pour %v", droits)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.access_closed'`); n != 3 {
		t.Errorf("fermetures journalisées : %d", n)
	}
}

// TestPousserSiPublie : un changement d'un groupe visé par une
// publication renvoie leur liste aux boîtiers en ligne, regroupé ; un
// groupe que rien ne vise ne pousse rien.
func TestPousserSiPublie(t *testing.T) {
	d := preparer(t)
	ctx := context.Background()
	delai := delaiPousser
	delaiPousser = 20 * time.Millisecond
	t.Cleanup(func() { delaiPousser = delai })
	publication.Register(http.NewServeMux(), d) // démarre la distribution
	agents := d.Agents.(*apptest.FauxAgents)
	if _, err := d.DB.Exec(`UPDATE boitiers SET version_agent = '0.7.0' WHERE id IN (4, 5)`); err != nil {
		t.Fatal(err)
	}
	agents.Connecter(4)
	agents.Connecter(5)
	listes := func() int {
		n := 0
		for _, e := range agents.Envois() {
			if e.Message.Type == agentproto.TScripts {
				n++
			}
		}
		return n
	}
	time.Sleep(50 * time.Millisecond) // listes envoyées à la connexion
	avant := listes()
	g, err := Creer(ctx, d, bruno, "Région")
	exiger(t, err)
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{2}))
	time.Sleep(100 * time.Millisecond)
	if n := listes(); n != avant {
		t.Fatalf("groupe sans publication : %d listes envoyées", n-avant)
	}
	for _, q := range []string{
		`INSERT INTO scripts (id, slug, nom, version, public, besoin, manifeste, etat) VALUES (1, 'diag', 'diag', '1.0.0', 'technicien', '', '', 'publie')`,
		`INSERT INTO publications (script_id, cible, publie_par, publie_le) VALUES (1, '{"sites":null,"boitiers":null,"groupes":[` +
			strconv.FormatInt(g, 10) + `]}', 1, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exiger(t, AjouterSites(ctx, d, bruno, g, []int64{3}))
	exiger(t, RetirerSite(ctx, d, bruno, g, 2))
	fin := time.Now().Add(2 * time.Second)
	for listes() == avant {
		if time.Now().After(fin) {
			t.Fatal("aucune liste renvoyée")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	// Deux changements, un seul tour : une liste par boîtier en ligne.
	if n := listes() - avant; n != 2 {
		t.Errorf("%d listes envoyées, 2 attendues", n)
	}
}
