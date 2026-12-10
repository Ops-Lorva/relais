package scripts

import (
	"context"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
)

// arborescence returns the completed test catalog: "Mes scripts" carries
// Reset ports PoE and a copy of Diagnostic (cisco/ios); Atelier carries
// Diagnostic, Récupérer la config and Ping étendu; Relais carries Créer un
// VLAN.
func arborescence(t *testing.T) (d *app.Deps, admin, tech *app.Utilisateur, atelier, relais int64) {
	t.Helper()
	d, admin, tech, element, _ := catalogue(t)
	d.DB.QueryRow(`SELECT source_id FROM source_elements WHERE id = ?`, element).Scan(&atelier)
	elementScript(t, d, atelier, "scripts/cisco/iosxe/sauvegarde",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Récupérer la config", 1), archiveDiagnostic(t, "1.0.0"))
	elementScript(t, d, atelier, "scripts/network/ping",
		strings.NewReplacer("nom: Diagnostic", "nom: Ping étendu", "Relevé en lecture seule.", "Teste la joignabilité d'une cible.",
			"compatibilite: [IOS 15.2, IOS-XE]", "compatibilite: tous", "public: technicien", "public: client").Replace(manifesteDiagnostic), archiveDiagnostic(t, "1.0.0"))
	relais = source(t, d, "Relais", true)
	elementScript(t, d, relais, "scripts/cisco/ios/vlan",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Créer un VLAN", 1), archiveDiagnostic(t, "1.0.0"))
	if _, err := CopierSource(context.Background(), d, element, admin.ID); err != nil {
		t.Fatal(err)
	}
	return
}

var reLigne = regexp.MustCompile(`<tr data-sel="[^"]*" data-href="[^"]*" data-t="[^"]*" tabindex="0"[^>]*>\s*<td><a class="rl" href="[^"]*">([^<]*)</a>`)

// visibles returns the names of the displayed scripts (rows without
// hidden).
func visibles(corps string) []string {
	var noms []string
	for _, m := range reLigne.FindAllStringSubmatch(corps, -1) {
		if strings.Contains(m[0], " hidden") {
			continue
		}
		noms = append(noms, html.UnescapeString(m[1]))
	}
	slices.Sort(noms)
	return noms
}

// compte returns the number displayed next to the tree link, -1 if
// missing.
func compte(corps, lien string) int {
	m := regexp.MustCompile(`href="` + regexp.QuoteMeta(strings.ReplaceAll(lien, "&", "&amp;")) +
		`"[^>]*>[^<]*<small>(\d+)</small>`).FindStringSubmatch(corps)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// TestCatalogueArbreUnique: a single tree, Tout, Mes scripts and each
// active source with its folders, counts included; by default, everything.
func TestCatalogueArbreUnique(t *testing.T) {
	d, _, tech, atelier, relais := arborescence(t)
	a, r := strconv.FormatInt(atelier, 10), strconv.FormatInt(relais, 10)
	corps := obtenir(d, "/scripts", tech).Body.String()
	for lien, n := range map[string]int{
		"/scripts":                                6,
		"/scripts?o=mine":                         2,
		"/scripts?o=mine&path=cisco":              1,
		"/scripts?o=mine&path=cisco%2Fios":        1,
		"/scripts?o=" + a:                         3,
		"/scripts?o=" + a + "&path=cisco":         2,
		"/scripts?o=" + a + "&path=cisco%2Fios":   1,
		"/scripts?o=" + a + "&path=cisco%2Fiosxe": 1,
		"/scripts?o=" + a + "&path=network":       1,
		"/scripts?o=" + r:                         1,
		"/scripts?o=" + r + "&path=cisco":         1,
	} {
		if c := compte(corps, lien); c != n {
			t.Errorf("%s : compte %d, %d attendu", lien, c, n)
		}
	}
	if strings.Contains(corps, "Ancien dépôt") {
		t.Error("source désactivée dans l'arbre")
	}
	if strings.Count(corps, `class="card tree"`) != 1 {
		t.Error("plus d'un arbre")
	}
	if v := visibles(corps); len(v) != 6 {
		t.Errorf("Tout : %q", v)
	}
	if !strings.Contains(corps, `href="/scripts" aria-current="page"`) {
		t.Error("Tout non marqué par défaut")
	}
	corps = obtenir(d, "/scripts?o="+a+"&path=cisco", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Diagnostic", "Récupérer la config"}) {
		t.Errorf("Atelier › cisco : %q", v)
	}
	if !strings.Contains(corps, `href="/scripts?o=`+a+`&amp;path=cisco" aria-current="page"`) {
		t.Error("nœud courant non marqué")
	}
	if !strings.Contains(corps, "Atelier › cisco/iosxe") || !strings.Contains(corps, "lecture seule") {
		t.Error("origine ou état d'un script de source absent")
	}
	if v := visibles(obtenir(d, "/scripts?o=mine&path=cisco", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic"}) {
		t.Errorf("Mes scripts › cisco : %q", v)
	}
	// An unknown node falls back to Tout.
	if v := visibles(obtenir(d, "/scripts?o=999", tech).Body.String()); len(v) != 6 {
		t.Errorf("nœud inconnu : %q", v)
	}
}

// TestCatalogueRecherche: the search ignores accents and case, covers the
// name, the slug, the description and the compatibility, within the node;
// the chips filter the audience.
func TestCatalogueRecherche(t *testing.T) {
	d, _, tech, atelier, _ := arborescence(t)
	a := strconv.FormatInt(atelier, 10)
	corps := obtenir(d, "/scripts?q=RECUPERER", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Récupérer la config"}) {
		t.Errorf("recuperer : %q", v)
	}
	if !strings.Contains(corps, `name="q" value="RECUPERER"`) {
		t.Error("recherche non reprise dans le champ")
	}
	for _, puce := range []string{">Client <b>", ">Technicien <b>", ">Publiés <b>"} {
		if !strings.Contains(corps, puce) {
			t.Errorf("puce %q absente", puce)
		}
	}
	for q, veut := range map[string][]string{
		"joignabilite": {"Ping étendu"},
		"sauvegarde":   {"Récupérer la config"},
		"ios-xe":       {"Créer un VLAN", "Diagnostic", "Diagnostic", "Récupérer la config"},
	} {
		if v := visibles(obtenir(d, "/scripts?q="+q, tech).Body.String()); !slices.Equal(v, veut) {
			t.Errorf("%s : %q, %q attendu", q, v, veut)
		}
	}
	if v := visibles(obtenir(d, "/scripts?o=mine&q=diagnostic", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic"}) {
		t.Errorf("Mes scripts : %q", v)
	}
	if v := visibles(obtenir(d, "/scripts?o="+a+"&path=network&q=diagnostic", tech).Body.String()); len(v) != 0 {
		t.Errorf("hors du dossier courant : %q", v)
	}
	if v := visibles(obtenir(d, "/scripts?p=client", tech).Body.String()); !slices.Equal(v, []string{"Ping étendu"}) {
		t.Errorf("public client : %q", v)
	}
	if v := visibles(obtenir(d, "/scripts?p=publies", tech).Body.String()); len(v) != 0 {
		t.Errorf("publiés : %q", v)
	}
	// A hostile search comes out escaped.
	corps = obtenir(d, `/scripts?q=%22%3E%3Cimg+src%3Dx%3E`, tech).Body.String()
	if strings.Contains(corps, `"><img src=x>`) {
		t.Error("recherche non échappée")
	}
}

// TestPanneauScript: ?sel= opens the script's panel; "Lancer sur" is only
// offered for a signed hub script; an unknown value opens nothing.
func TestPanneauScript(t *testing.T) {
	d, admin, tech, _, _ := arborescence(t)
	var id int64
	d.DB.QueryRow(`SELECT id FROM scripts WHERE slug = 'reset-poe'`).Scan(&id)
	if id == 0 {
		d.DB.QueryRow(`SELECT id FROM scripts WHERE nom = 'Reset ports PoE'`).Scan(&id)
	}
	sel := "m" + strconv.FormatInt(id, 10)
	corps := obtenir(d, "/scripts?sel="+sel, tech).Body.String()
	if !strings.Contains(corps, `class="drawer open"`) || !strings.Contains(corps, "Coupe puis rallume") || !strings.Contains(corps, "Ports") {
		t.Fatalf("panneau absent ou incomplet\n%s", corps)
	}
	if !strings.Contains(corps, `href="/scripts/`+strconv.FormatInt(id, 10)+`"`) {
		t.Error("« Ouvrir le script » absent")
	}
	if strings.Contains(corps, `action="/scripts/`+strconv.FormatInt(id, 10)+`/runs/new"`) {
		t.Error("« Lancer sur » pour un script non signé")
	}
	signerEtPublierEnBase(t, d, id)
	d.DB.Exec(`INSERT INTO boitiers (id, nom, version_agent) VALUES (7, 'Relais-07', '0.7.0')`)
	d.Agents.(interface{ Connecter(int64) }).Connecter(7)
	corps = obtenir(d, "/scripts?sel="+sel, admin).Body.String()
	if !strings.Contains(corps, `action="/scripts/`+strconv.FormatInt(id, 10)+`/runs/new"`) || !strings.Contains(corps, "Relais-07") {
		t.Error("« Lancer sur » absent pour un script signé")
	}
	if strings.Contains(obtenir(d, "/scripts?sel=m999", tech).Body.String(), `class="drawer open"`) {
		t.Error("panneau ouvert pour un script inconnu")
	}
	if strings.Contains(obtenir(d, `/scripts?sel=%22%3E%3Cb%3E`, tech).Body.String(), `"><b>`) {
		t.Error("sel non échappé")
	}
}

func TestListeDroits(t *testing.T) {
	d, admin, tech, _, _ := arborescence(t)
	if strings.Contains(obtenir(d, "/scripts", tech).Body.String(), `name="archive"`) {
		t.Error("import proposé au technicien")
	}
	if !strings.Contains(obtenir(d, "/scripts", admin).Body.String(), `name="archive"`) {
		t.Error("import absent pour l'admin")
	}
}

func TestFilDAriane(t *testing.T) {
	d, admin, _, atelier, _ := arborescence(t)
	a := strconv.FormatInt(atelier, 10)
	var element, copie int64
	d.DB.QueryRow(`SELECT id FROM source_elements WHERE chemin = 'scripts/cisco/ios/diagnostic'`).Scan(&element)
	d.DB.QueryRow(`SELECT id FROM scripts WHERE dossier = 'cisco/ios'`).Scan(&copie)

	corps := obtenir(d, "/scripts/sources/"+strconv.FormatInt(element, 10), admin).Body.String()
	for _, lien := range []string{`href="/scripts"`, `href="/scripts?o=` + a + `&amp;path=cisco%2Fios"`} {
		if !strings.Contains(corps, lien) {
			t.Errorf("fiche de source : %s absent", lien)
		}
	}
	if !strings.Contains(corps, "Copier dans mes scripts") {
		t.Error("copie absente")
	}
	corps = obtenir(d, "/scripts/"+strconv.FormatInt(copie, 10), admin).Body.String()
	if !strings.Contains(corps, `href="/scripts?o=mine&amp;path=cisco%2Fios"`) {
		t.Error("fiche : retour au dossier absent")
	}
	if !strings.Contains(corps, "copié de Atelier") || !strings.Contains(corps, "Retirer") {
		t.Error("badge de copie ou retrait absent")
	}
}

func TestArbreCatalogueParConstructeur(t *testing.T) {
	d, admin, _, _, _ := catalogue(t)
	s := source(t, d, "Bibliothèque", true)
	elementScript(t, d, s, "cisco/scripts/ios/base-config",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Config de base", 1), archiveDiagnostic(t, "1.0.0"))
	elementScript(t, d, s, "network/scripts/discovery",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Découverte", 1), archiveDiagnostic(t, "1.0.0"))
	elementScript(t, d, s, "network/ping",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Ping", 1), archiveDiagnostic(t, "1.0.0"))
	id := strconv.FormatInt(s, 10)
	corps := obtenir(d, "/scripts?o="+id, admin).Body.String()
	for lien, n := range map[string]int{
		"/scripts?o=" + id:                       3,
		"/scripts?o=" + id + "&path=cisco":       1,
		"/scripts?o=" + id + "&path=cisco%2Fios": 1,
		"/scripts?o=" + id + "&path=network":     2,
	} {
		if c := compte(corps, lien); c != n {
			t.Errorf("%s : compte %d, %d attendu", lien, c, n)
		}
	}
	if strings.Contains(corps, "path=cisco%2Fscripts") || strings.Contains(corps, "path=network%2Fscripts") {
		t.Error("segment technique scripts/ dans l'arbre")
	}
	if !strings.Contains(corps, "Bibliothèque › cisco/ios") {
		t.Error("dossier affiché de base-config incorrect")
	}
}
