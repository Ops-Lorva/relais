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

// arborescence rend le catalogue de test complété : « Mes scripts » porte
// Reset ports PoE et une copie de Diagnostic (cisco/ios) ; Atelier porte
// Diagnostic, Récupérer la config et Ping étendu ; Relais porte Créer un
// VLAN.
func arborescence(t *testing.T) (d *app.Deps, admin, tech *app.Utilisateur, atelier, relais int64) {
	t.Helper()
	d, admin, tech, element, _ := catalogue(t)
	d.DB.QueryRow(`SELECT source_id FROM source_elements WHERE id = ?`, element).Scan(&atelier)
	elementScript(t, d, atelier, "scripts/cisco/iosxe/sauvegarde",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Récupérer la config", 1), archiveDiagnostic(t, "1.0.0"))
	elementScript(t, d, atelier, "scripts/network/ping",
		strings.NewReplacer("nom: Diagnostic", "nom: Ping étendu", "Relevé en lecture seule.", "Teste la joignabilité d'une cible.",
			"compatibilite: [IOS 15.2, IOS-XE]", "compatibilite: tous").Replace(manifesteDiagnostic), archiveDiagnostic(t, "1.0.0"))
	relais = source(t, d, "Relais", true)
	elementScript(t, d, relais, "scripts/cisco/ios/vlan",
		strings.Replace(manifesteDiagnostic, "nom: Diagnostic", "nom: Créer un VLAN", 1), archiveDiagnostic(t, "1.0.0"))
	if _, err := CopierSource(context.Background(), d, element, admin.ID); err != nil {
		t.Fatal(err)
	}
	return
}

var reLigne = regexp.MustCompile(`<tr data-o="[^"]*" data-s="[^"]*" data-d="[^"]*" data-t="[^"]*">\s*<td><a href="[^"]*">([^<]*)</a>`)

// visibles rend les noms des scripts affichés (lignes sans hidden).
func visibles(corps string) []string {
	var noms []string
	for _, m := range reLigne.FindAllStringSubmatch(corps, -1) {
		noms = append(noms, html.UnescapeString(m[1]))
	}
	slices.Sort(noms)
	return noms
}

// compte rend le nombre affiché à côté du lien de l'arbre, -1 s'il manque.
func compte(corps, lien string) int {
	m := regexp.MustCompile(`href="` + regexp.QuoteMeta(strings.ReplaceAll(lien, "&", "&amp;")) +
		`"[^>]*>[^<]*(?:</a>)?\s*<small class="badge">(\d+)</small>`).FindStringSubmatch(corps)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func TestArbreComptes(t *testing.T) {
	d, _, tech, atelier, relais := arborescence(t)
	a, r := strconv.FormatInt(atelier, 10), strconv.FormatInt(relais, 10)
	corps := obtenir(d, "/scripts?tab=sources", tech).Body.String()
	for lien, n := range map[string]int{
		"/scripts?tab=mine":                                        2,
		"/scripts?tab=sources":                                     4,
		"/scripts?tab=sources&source=" + a:                         3,
		"/scripts?tab=sources&source=" + a + "&path=cisco":         2,
		"/scripts?tab=sources&source=" + a + "&path=cisco%2Fios":   1,
		"/scripts?tab=sources&source=" + a + "&path=cisco%2Fiosxe": 1,
		"/scripts?tab=sources&source=" + a + "&path=network":       1,
		"/scripts?tab=sources&source=" + r:                         1,
		"/scripts?tab=sources&source=" + r + "&path=cisco":         1,
	} {
		if c := compte(corps, lien); c != n {
			t.Errorf("%s : compte %d, %d attendu", lien, c, n)
		}
	}
	if strings.Contains(corps, "Ancien dépôt") {
		t.Error("source désactivée dans l'arbre")
	}
	corps = obtenir(d, "/scripts?tab=mine", tech).Body.String()
	for lien, n := range map[string]int{"/scripts?tab=mine": 2, "/scripts?tab=mine&path=cisco": 1, "/scripts?tab=mine&path=cisco%2Fios": 1} {
		if c := compte(corps, lien); c != n {
			t.Errorf("%s : compte %d, %d attendu", lien, c, n)
		}
	}
	if strings.Contains(corps, "path=network") {
		t.Error("dossier d'une source dans l'arbre de « Mes scripts »")
	}
}

func TestSelectionNoeud(t *testing.T) {
	d, _, tech, atelier, _ := arborescence(t)
	a := strconv.FormatInt(atelier, 10)
	// Par défaut : « Mes scripts », qui en contient.
	if v := visibles(obtenir(d, "/scripts", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic", "Reset ports PoE"}) {
		t.Errorf("défaut : %q", v)
	}
	corps := obtenir(d, "/scripts?tab=sources&source="+a+"&path=cisco", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Diagnostic", "Récupérer la config"}) {
		t.Errorf("Atelier › cisco : %q", v)
	}
	if !strings.Contains(corps, `href="/scripts?tab=sources&amp;source=`+a+`&amp;path=cisco" aria-current="page"`) {
		t.Error("nœud courant non marqué")
	}
	// Onglet Sources sans source : la première.
	if v := visibles(obtenir(d, "/scripts?tab=sources", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic", "Ping étendu", "Récupérer la config"}) {
		t.Errorf("Sources : %q", v)
	}
	if v := visibles(obtenir(d, "/scripts?tab=mine&path=cisco", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic"}) {
		t.Errorf("Mes scripts › cisco : %q", v)
	}
}

func TestSourcesParDefautSansMesScripts(t *testing.T) {
	d, admin, _, _, _ := catalogue(t)
	if _, err := d.DB.Exec(`DELETE FROM scripts`); err != nil {
		t.Fatal(err)
	}
	corps := obtenir(d, "/scripts", admin).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Diagnostic"}) {
		t.Errorf("défaut sans « Mes scripts » : %q", v)
	}
	if !strings.Contains(corps, `class="on" href="/scripts?tab=sources"`) {
		t.Error("onglet Sources non sélectionné")
	}
}

func TestRechercheSansAccent(t *testing.T) {
	d, _, tech, _, _ := arborescence(t)
	corps := obtenir(d, "/scripts?tab=sources&q=RECUPERER", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Récupérer la config"}) {
		t.Errorf("recuperer : %q", v)
	}
	if !strings.Contains(corps, "Atelier › cisco/iosxe") {
		t.Error("source et dossier du résultat absents")
	}
	if !strings.Contains(corps, `name="q" value="RECUPERER"`) {
		t.Error("recherche non reprise dans le champ")
	}
	// Description, slug et compatibilité.
	for q, veut := range map[string][]string{
		"joignabilite": {"Ping étendu"},
		"sauvegarde":   {"Récupérer la config"},
		"ios-xe":       {"Créer un VLAN", "Diagnostic", "Récupérer la config"},
	} {
		if v := visibles(obtenir(d, "/scripts?tab=sources&q="+q, tech).Body.String()); !slices.Equal(v, veut) {
			t.Errorf("%s : %q, %q attendu", q, v, veut)
		}
	}
}

func TestRechercheLimiteeALOnglet(t *testing.T) {
	d, _, tech, atelier, _ := arborescence(t)
	a := strconv.FormatInt(atelier, 10)
	corps := obtenir(d, "/scripts?tab=mine&q=diagnostic", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Diagnostic"}) || !strings.Contains(corps, "Mes scripts › cisco/ios") {
		t.Errorf("onglet Mes scripts : %q", v)
	}
	corps = obtenir(d, "/scripts?tab=mine&q=diagnostic&all=1", tech).Body.String()
	if v := visibles(corps); !slices.Equal(v, []string{"Diagnostic", "Diagnostic"}) || !strings.Contains(corps, "Atelier › cisco/ios") {
		t.Errorf("partout : %q", v)
	}
	if !strings.Contains(corps, `name="all" value="1" checked`) {
		t.Error("case « partout » non reprise")
	}
	// Le lien vers la fiche porte l'état de retour.
	if !strings.Contains(corps, `href="/scripts/sources/`) || !strings.Contains(corps, `?q=diagnostic&amp;all=1"`) {
		t.Error("paramètres de retour absents des liens")
	}
	if v := visibles(obtenir(d, "/scripts?tab=sources&source="+a+"&path=network&q=diagnostic", tech).Body.String()); !slices.Equal(v, []string{"Diagnostic"}) {
		t.Errorf("onglet Sources hors du dossier courant : %q", v)
	}
	if v := visibles(obtenir(d, "/scripts?tab=sources&q=introuvable", tech).Body.String()); len(v) != 0 {
		t.Errorf("recherche vide : %q", v)
	}
}

func TestListeDroits(t *testing.T) {
	d, admin, tech, _, _ := arborescence(t)
	for _, onglet := range []string{"mine", "sources"} {
		if strings.Contains(obtenir(d, "/scripts?tab="+onglet, tech).Body.String(), `name="archive"`) {
			t.Errorf("%s : import proposé au technicien", onglet)
		}
		if !strings.Contains(obtenir(d, "/scripts?tab="+onglet, admin).Body.String(), `name="archive"`) {
			t.Errorf("%s : import absent pour l'admin", onglet)
		}
	}
}

func TestFilDAriane(t *testing.T) {
	d, admin, _, atelier, _ := arborescence(t)
	a := strconv.FormatInt(atelier, 10)
	var element, copie int64
	d.DB.QueryRow(`SELECT id FROM source_elements WHERE chemin = 'scripts/cisco/ios/diagnostic'`).Scan(&element)
	d.DB.QueryRow(`SELECT id FROM scripts WHERE dossier = 'cisco/ios'`).Scan(&copie)

	corps := obtenir(d, "/scripts/sources/"+strconv.FormatInt(element, 10)+"?q=diag&all=1", admin).Body.String()
	for _, lien := range []string{
		`href="/scripts"`,
		`href="/scripts?tab=sources&amp;q=diag&amp;all=1"`,
		`href="/scripts?tab=sources&amp;source=` + a + `&amp;q=diag&amp;all=1"`,
		`href="/scripts?tab=sources&amp;source=` + a + `&amp;path=cisco&amp;q=diag&amp;all=1"`,
		`href="/scripts?tab=sources&amp;source=` + a + `&amp;path=cisco%2Fios&amp;q=diag&amp;all=1"`,
	} {
		if !strings.Contains(corps, lien) {
			t.Errorf("fiche de source : %s absent", lien)
		}
	}
	if strings.Contains(corps, `class="btn" href="/scripts"`) || !strings.Contains(corps, "Copier dans ma bibliothèque") {
		t.Error("bouton « Scripts » isolé présent, ou copie absente")
	}

	corps = obtenir(d, "/scripts/"+strconv.FormatInt(copie, 10), admin).Body.String()
	for _, lien := range []string{`href="/scripts?tab=mine"`, `href="/scripts?tab=mine&amp;path=cisco"`, `href="/scripts?tab=mine&amp;path=cisco%2Fios"`} {
		if !strings.Contains(corps, lien) {
			t.Errorf("fiche : %s absent", lien)
		}
	}
	if strings.Contains(corps, `class="btn" href="/scripts"`) || !strings.Contains(corps, "copié de Atelier") || !strings.Contains(corps, "Retirer") {
		t.Error("bouton isolé présent, ou badge / retrait absent")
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
	corps := obtenir(d, "/scripts?tab=sources&source="+id, admin).Body.String()
	for lien, n := range map[string]int{
		"/scripts?tab=sources&source=" + id:                       3,
		"/scripts?tab=sources&source=" + id + "&path=cisco":       1,
		"/scripts?tab=sources&source=" + id + "&path=cisco%2Fios": 1,
		"/scripts?tab=sources&source=" + id + "&path=network":     2,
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
