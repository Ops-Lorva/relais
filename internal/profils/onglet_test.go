package profils

import (
	"context"
	"github.com/Ops-Lorva/relais/internal/app"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestOngletReseau : l'onglet Réseau de la fiche montre le profil actif
// et les adresses remontées, puis les profils du boîtier (édition dans
// l'onglet, Activer en ligne, profil prévu à l'arrivée, Nouveau profil).
func TestOngletReseau(t *testing.T) {
	d, mux, nord, _, boitier, _, nina := bancPages(t)
	if _, err := d.DB.Exec(`UPDATE boitiers SET profil_actif = 'Atelier', profil_etat = 'actif',
		reseau_json = '{"adresses":["192.0.2.10/24"],"passerelle":"192.0.2.1","voisin":{"nom":"sw-coeur","port":"Gi1/0/12","protocole":"cdp"}}' WHERE id = ?`, boitier); err != nil {
		t.Fatal(err)
	}
	modeles, _ := ModelesDuSite(context.Background(), d, nord)
	d.Agents.(*apptest.FauxAgents).Connecter(boitier)
	base := "/devices/" + strconv.FormatInt(boitier, 10)
	w := requete(mux, nina, "GET", base+"/network", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	corps := w.Body.String()
	for _, m := range []string{`class="tabs"`, `aria-current="page">Réseau`, `class="tape">Relais-01`,
		"<b>Atelier</b>", "192.0.2.10/24", "192.0.2.1", "sw-coeur", "Gi1/0/12",
		`href="` + base + `/network/profiles/` + strconv.FormatInt(modeles[0].ID, 10) + `"`,
		`href="` + base + `/network/profiles/new"`, `action="` + base + `/profiles/planned"`, `data-soumettre`, `for="profil-prevu">Prévu à l&#39;arrivée<`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	// Le profil actif n'a pas de bouton Activer ; les autres l'ont, en ligne.
	if strings.Contains(corps, `name="nom" value="Atelier"><button`) {
		t.Error("Activer sur le profil actif")
	}
	if code := requete(mux, nina, "GET", "/devices/999/network", nil).Code; code != http.StatusNotFound {
		t.Errorf("boîtier inconnu : %d", code)
	}
}

// TestProfilsRedirige : les anciennes pages des profils mènent à
// l'onglet Réseau (301) ; les actions y reviennent.
func TestProfilsRedirige(t *testing.T) {
	d, mux, nord, _, boitier, _, nina := bancPages(t)
	modeles, _ := ModelesDuSite(context.Background(), d, nord)
	base := "/devices/" + strconv.FormatInt(boitier, 10)
	pid := strconv.FormatInt(modeles[0].ID, 10)
	for ancien, nouveau := range map[string]string{
		base + "/profiles":                  base + "/network",
		base + "/profiles/new":              base + "/network/profiles/new",
		base + "/profiles/" + pid + "/edit": base + "/network/profiles/" + pid,
	} {
		w := requete(mux, nina, "GET", ancien, nil)
		if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != nouveau {
			t.Errorf("%s : %d %q", ancien, w.Code, w.Header().Get("Location"))
		}
	}
	d.Agents.(*apptest.FauxAgents).Connecter(boitier)
	for _, a := range []struct{ chemin, nom string }{{"/profiles/activate", "Atelier"}, {"/profiles/planned", "Atelier"}} {
		w := requete(mux, nina, "POST", base+a.chemin, url.Values{"nom": {a.nom}})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != base+"/network" {
			t.Errorf("%s : %d %q", a.chemin, w.Code, w.Header().Get("Location"))
		}
	}
}

// TestEditeurDansLOnglet : l'éditeur d'un profil du boîtier s'ouvre dans
// l'onglet Réseau et y revient après enregistrement.
func TestEditeurDansLOnglet(t *testing.T) {
	_, mux, _, _, boitier, _, nina := bancPages(t)
	base := "/devices/" + strconv.FormatInt(boitier, 10)
	w := requete(mux, nina, "GET", base+"/network/profiles/new", nil)
	corps := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	for _, m := range []string{`aria-current="page">Réseau`, `action="` + base + `/profiles"`, `href="` + base + `/network"`, `name="if_0_nom" value="eth0"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	w = requete(mux, nina, "POST", base+"/profiles", url.Values{"nom": {"Bureau"}, "ancien": {"0"}, "if_0_nom": {"eth0"}, "if_0_mode": {"dhcp"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != base+"/network" {
		t.Fatalf("enregistrement : %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, u := range []string{base + "/network/profiles/999", base + "/network/profiles/x"} {
		if code := requete(mux, nina, "GET", u, nil).Code; code != http.StatusNotFound {
			t.Errorf("%s : %d", u, code)
		}
	}
}

// TestProfilsDuSite : onglet Profils réseau de la fiche du site. La
// technicienne du site voit les modèles sans pouvoir les modifier ;
// l'admin crée, modifie et retire, et revient à l'onglet.
func TestProfilsDuSite(t *testing.T) {
	d, mux, nord, sud, _, ada, nina := bancPages(t)
	base := "/sites/" + strconv.FormatInt(nord, 10) + "/profiles"
	modeles, _ := ModelesDuSite(context.Background(), d, nord)
	edit := base + "/" + strconv.FormatInt(modeles[0].ID, 10) + "/edit"

	b := requete(mux, nina, "GET", base, nil).Body.String()
	compteur := `aria-current="page">Profils réseau <span class="badge">` + strconv.Itoa(len(modeles)) + `</span>`
	for _, m := range []string{`<h1>Nord</h1>`, compteur, "Atelier", `<th>eth0</th>`, `<td class="mono">192.0.2.10/24</td>`, "Profils réseau du site"} {
		if !strings.Contains(b, m) {
			t.Errorf("onglet technicienne : %q absent", m)
		}
	}
	if strings.Contains(b, base+"/new") || strings.Contains(b, edit) {
		t.Error("technicienne : liens d'édition")
	}
	if w := requete(mux, nina, "GET", "/sites/"+strconv.FormatInt(sud, 10)+"/profiles", nil); w.Code != http.StatusNotFound {
		t.Errorf("autre site : %d", w.Code)
	}
	if w := requete(mux, ada, "GET", "/sites/99/profiles", nil); w.Code != http.StatusNotFound {
		t.Errorf("site inconnu : %d", w.Code)
	}

	b = requete(mux, ada, "GET", base, nil).Body.String()
	for _, m := range []string{`href="` + base + `/new"`, `href="` + edit + `"`, "Nouveau profil"} {
		if !strings.Contains(b, m) {
			t.Errorf("onglet admin : %q absent", m)
		}
	}
	// Éditeur dans la fiche du site, retour à l'onglet.
	b = requete(mux, ada, "GET", edit, nil).Body.String()
	for _, m := range []string{`<h1>Nord</h1>`, `aria-current="page">Profils réseau`, `href="` + base + `"`, `action="` + base + "/" + strconv.FormatInt(modeles[0].ID, 10) + `/retire"`} {
		if !strings.Contains(b, m) {
			t.Errorf("éditeur : %q absent", m)
		}
	}
	form := url.Values{"nom": {"Atelier"}, "ancien": {strconv.FormatInt(modeles[0].ID, 10)}, "if_0_nom": {"eth0"}, "if_0_mode": {"dhcp"}}
	if w := requete(mux, ada, "POST", base, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != base {
		t.Errorf("enregistrement : %d %q\n%s", w.Code, w.Header().Get("Location"), w.Body)
	}
	modeles, _ = ModelesDuSite(context.Background(), d, nord)
	if w := requete(mux, ada, "POST", base+"/"+strconv.FormatInt(modeles[0].ID, 10)+"/retire", url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != base {
		t.Errorf("retrait : %d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestProfilsDesBoitiersDansLeSite : l'onglet du site liste aussi les
// profils propres à ses boîtiers ; « Passer au site » en fait un profil du
// site, que tous ses boîtiers reçoivent, sans rien supprimer. Un profil
// créé depuis un boîtier va au site quand la case est cochée.
func TestProfilsDesBoitiersDansLeSite(t *testing.T) {
	d, mux, nord, sud, boitier, ada, nina := bancPages(t)
	ctx := context.Background()
	propre, err := Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, 0, profilFixe("Vidéo", "192.0.2.20"), "hub")
	if err != nil {
		t.Fatal(err)
	}
	base := "/sites/" + strconv.FormatInt(nord, 10) + "/profiles"
	adopter := base + "/" + strconv.FormatInt(propre.ID, 10) + "/adopt"
	corps := requete(mux, ada, "GET", base, nil).Body.String()
	for _, m := range []string{">Atelier<", ">Vidéo</a> <span class=\"badge\">Relais-01</span>", `action="` + adopter + `"`,
		`href="/devices/` + strconv.FormatInt(boitier, 10) + `/network/profiles/` + strconv.FormatInt(propre.ID, 10) + `"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("onglet du site : manque %q", m)
		}
	}
	// Sans le droit de gérer : la ligne, pas le bouton ; l'action est refusée.
	if c := requete(mux, nina, "GET", base, nil).Body.String(); !strings.Contains(c, ">Vidéo<") || strings.Contains(c, "/adopt") {
		t.Error("technicien : ligne absente ou bouton présent")
	}
	if w := requete(mux, nina, "POST", adopter, url.Values{}); w.Code != http.StatusForbidden {
		t.Errorf("technicien : %d", w.Code)
	}
	// Un profil d'un boîtier d'un autre site ne s'adopte pas ici.
	if w := requete(mux, ada, "POST", "/sites/"+strconv.FormatInt(sud, 10)+"/profiles/"+strconv.FormatInt(propre.ID, 10)+"/adopt", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("autre site : %d", w.Code)
	}
	if w := requete(mux, ada, "POST", adopter, url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("adopter : %d", w.Code)
	}
	modeles, _ := ModelesDuSite(ctx, d, nord)
	propres, _ := ProfilsDuBoitier(ctx, d, boitier)
	if len(modeles) != 2 || len(propres) != 0 {
		t.Fatalf("après adoption : %d modèles, %d propres", len(modeles), len(propres))
	}
	var lignes int
	d.DB.QueryRow(`SELECT COUNT(*) FROM profils_reseau WHERE id = ? AND remplace_le IS NOT NULL`, propre.ID).Scan(&lignes)
	if lignes != 1 {
		t.Error("le profil du boîtier n'est pas gardé en historique")
	}
	if ls, _, _ := Liste(ctx, d, boitier); len(ls) != 2 {
		t.Errorf("liste du boîtier : %d profils", len(ls))
	}
	// Même nom déjà pris au site : refusé, rien ne change.
	double, _ := Enregistrer(ctx, d, acteur(ada), Cible{BoitierID: &boitier}, 0, profilFixe("Atelier", "192.0.2.30"), "hub")
	if w := requete(mux, ada, "POST", base+"/"+strconv.FormatInt(double.ID, 10)+"/adopt", url.Values{}); w.Code != http.StatusConflict {
		t.Errorf("nom pris : %d", w.Code)
	}

	// Création depuis le boîtier : case cochée d'avance pour qui gère le site.
	nouveau := "/devices/" + strconv.FormatInt(boitier, 10) + "/network/profiles/new"
	if c := requete(mux, ada, "GET", nouveau, nil).Body.String(); !strings.Contains(c, `name="au_site" value="1" checked`) {
		t.Error("case « Profil du site » absente")
	}
	if c := requete(mux, nina, "GET", nouveau, nil).Body.String(); strings.Contains(c, `name="au_site"`) {
		t.Error("case proposée sans le droit")
	}
	form := func(nom string, auSite bool) url.Values {
		f := url.Values{"ancien": {"0"}, "nom": {nom}, "if_0_nom": {"eth0"}, "if_0_mode": {"dhcp"}}
		if auSite {
			f.Set("au_site", "1")
		}
		return f
	}
	poster := "/devices/" + strconv.FormatInt(boitier, 10) + "/profiles"
	for _, c := range []struct {
		qui     *app.Utilisateur
		nom     string
		auSite  bool
		modeles int
	}{{ada, "Invités", true, 3}, {ada, "Banc", false, 3}, {nina, "Chantier", true, 3}} {
		if w := requete(mux, c.qui, "POST", poster, form(c.nom, c.auSite)); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d\n%s", c.nom, w.Code, w.Body.String())
		}
		if m, _ := ModelesDuSite(ctx, d, nord); len(m) != c.modeles {
			t.Errorf("%s : %d profils du site, %d attendus", c.nom, len(m), c.modeles)
		}
	}
}
