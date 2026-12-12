package docsite

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// contient reports each expected piece absent from corps.
func contient(t *testing.T, quoi, corps string, morceaux ...string) {
	t.Helper()
	for _, m := range morceaux {
		if !strings.Contains(corps, m) {
			t.Errorf("%s sans %q", quoi, m)
		}
	}
}

// exclut reports each piece present in corps.
func exclut(t *testing.T, quoi, corps string, morceaux ...string) {
	t.Helper()
	for _, m := range morceaux {
		if strings.Contains(corps, m) {
			t.Errorf("%s avec %q", quoi, m)
		}
	}
}

// TestGabaritsSansLargeurBloquee: no page of a site's documentation locks
// its width any more.
func TestGabaritsSansLargeurBloquee(t *testing.T) {
	l, err := gabaritsFS.ReadDir("gabarits")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l {
		b, err := gabaritsFS.ReadFile("gabarits/" + f.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "max-width") {
			t.Errorf("%s : largeur bloquée", f.Name())
		}
	}
}

// TestFenetresReseaux: Réseaux and Wi-Fi side by side; "+ Réseau" and
// "+ Wi-Fi" open a window, a Wi-Fi is edited in the same one. Without a
// script, /new and /wifi/{id} return the list, window open; a refused
// input reopens it with what was entered. Without the right, neither
// button nor window.
func TestFenetresReseaux(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Bureaux"}, "vlan": {"10"}, "sous_reseau": {"192.168.9.0/24"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/wifi/new", url.Values{"ssid": {"Nord-Invités"}, "reseau": {"1"}, "securite": {"wpa2"}, "identifiant": {"7"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	corps := envoyer("GET", "/sites/1/networks", nil, "marc").Body.String()
	contient(t, "liste", corps, `<div class="ecran deux-cinq">`, `<section class="pan"><header><h2>Réseaux</h2><span class="badge">1</span>`,
		`href="/sites/1/networks/new" data-ouvre="nouveau-reseau"`, `<dialog class="dlg" id="nouveau-reseau" data-fenetre><form method="post" action="/sites/1/networks/new"`,
		`href="/sites/1/wifi/new" data-ouvre="wifi-0"`, `<dialog class="dlg" id="wifi-0" data-fenetre><form method="post" action="/sites/1/wifi/new"`,
		`href="/sites/1/wifi/1" data-ouvre="wifi-1"`, `<dialog class="dlg" id="wifi-1" data-fenetre><form method="post" action="/sites/1/wifi/1"`,
		`name="ssid" value="Nord-Invités"`, `formaction="/sites/1/wifi/1/retire" formnovalidate`, `<table class="t dense">`)
	exclut(t, "liste", corps, " open>", `class="badge ko"`)
	// Without a script: the window is returned open by the server.
	contient(t, "/networks/new", envoyer("GET", "/sites/1/networks/new", nil, "marc").Body.String(), `id="nouveau-reseau" data-fenetre open>`)
	ouvert := envoyer("GET", "/sites/1/wifi/1", nil, "marc").Body.String()
	contient(t, "/wifi/1", ouvert, `id="wifi-1" data-fenetre open>`, `id="wifi-0" data-fenetre>`)
	contient(t, "/wifi/new", envoyer("GET", "/sites/1/wifi/new", nil, "marc").Body.String(), `id="wifi-0" data-fenetre open>`)
	// Refusal: the window comes back open, the input kept, the message inside.
	w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Vidéo"}, "vlan": {"5000"}, "sous_reseau": {"10.60.0.0/24"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	refus := w.Body.String()
	contient(t, "refus", refus, `id="nouveau-reseau" data-fenetre open>`, `name="nom" value="Vidéo"`, `name="vlan" value="5000"`, `name="sous_reseau" value="10.60.0.0/24"`, `class="badge ko"`)
	if strings.Index(refus, `class="badge ko"`) < strings.Index(refus, `id="nouveau-reseau"`) {
		t.Error("message hors de la fenêtre")
	}
	w = envoyer("POST", "/sites/1/wifi/1", url.Values{"ssid": {""}, "securite": {"wpa3"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus Wi-Fi : %d", w.Code)
	}
	contient(t, "refus Wi-Fi", w.Body.String(), `id="wifi-1" data-fenetre open>`, `<option value="wpa3" selected>`)
	// Read-only: neither button nor window.
	lecture := envoyer("GET", "/sites/1/networks", nil, "zoe").Body.String()
	exclut(t, "lecture", lecture, `id="nouveau-reseau"`, `id="wifi-`, `data-ouvre="wifi-`, "/networks/new", "/wifi/")
}

// TestPageReseau: full-width fact strip with the gauge; map and lists
// side by side; map prefix only once, at the top; surveys in a menu;
// "Modifier" in a window, "Retirer" in its footer.
func TestPageReseau(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Vidéo"}, "vlan": {"20"}, "sous_reseau": {"10.60.0.0/24"}, "passerelle": {"10.60.0.1"}, "note": {"Caméras"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1)`); err != nil {
		t.Fatal(err)
	}
	d.Agents.(*apptest.FauxAgents).Connectes = map[int64]bool{1: true}
	corps := envoyer("GET", "/sites/1/networks/1", nil, "marc").Body.String()
	contient(t, "page", corps, `<div class="barre"><span class="titre"><a href="/sites/1/networks">Réseaux</a> /</span><span class="tape">Vidéo</span>`,
		`<dl class="bande">`, `<span class="jauge large"`, `<dd class="note">Caméras</dd>`, `<div class="rv2">`, `<h2>Plan d&#39;adressage</h2>`,
		`<details class="menu"><summary class="btn">Relever`, "Relever par Relais-01", "Analyser les ports par Relais-01",
		`href="/sites/1/networks/1/edit" data-ouvre="modifier-reseau"`, `<dialog class="dlg" id="modifier-reseau" data-fenetre><form method="post" action="/sites/1/networks/1"`,
		`formaction="/sites/1/networks/1/retire" formnovalidate`, `name="nom" value="Vidéo"`, `name="vlan" value="20"`, `name="nombre" value="1"`)
	if n := strings.Count(corps, ">10.60.0.</span>"); n != 1 {
		t.Errorf("préfixe du plan affiché %d fois", n)
	}
	exclut(t, "page", corps, `title="10.60.0.0"`, `title="10.60.0.255"`, `class="faits"`, "max-width")
	contient(t, "/edit", envoyer("GET", "/sites/1/networks/1/edit", nil, "marc").Body.String(), `id="modifier-reseau" data-fenetre open>`, `<dl class="bande">`)
	w := envoyer("POST", "/sites/1/networks/1", url.Values{"nom": {"Vidéo 2"}, "vlan": {"dix"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	contient(t, "refus", w.Body.String(), `id="modifier-reseau" data-fenetre open>`, `name="nom" value="Vidéo 2"`, `name="vlan" value="dix"`, `class="badge ko"`)
	lecture := envoyer("GET", "/sites/1/networks/1", nil, "zoe").Body.String()
	exclut(t, "lecture", lecture, `id="modifier-reseau"`, "/edit", "/retire", "/tools/scan")
	contient(t, "lecture", lecture, `<dl class="bande">`)
}

// TestListeEquipements: types as chips with their count, addresses
// column, "+ Équipement" in a short window that leads to the sheet.
func TestListeEquipements(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Vidéo"}, "sous_reseau": {"10.60.0.0/24"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	for _, f := range []url.Values{
		{"nom": {"cam-01"}, "type": {"camera"}, "adresse": {"10.60.0.11"}},
		{"nom": {"cam-02"}, "type": {"camera"}},
		{"nom": {"FW-01"}, "type": {"pare-feu"}, "marque": {"ACME"}, "adresse": {"192.168.9.1"}, "if_nom": {"OPT1"}, "if_adresse": {"10.60.0.1"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	corps := envoyer("GET", "/sites/1/equipment", nil, "marc").Body.String()
	contient(t, "liste", corps, `<input type="radio" name="type" value="" data-cle="type" checked>Tous <span class="muted mono">3</span>`,
		`<input type="radio" name="type" value="camera" data-cle="type">Caméra <span class="muted mono">2</span>`,
		`<input type="radio" name="type" value="pare-feu" data-cle="type">Pare-feu <span class="muted mono">1</span>`,
		`<th>Adresses</th>`, `<span class="mono">192.168.9.1</span><br><span class="mono">10.60.0.1</span> <span class="muted">Vidéo</span>`,
		`data-cle="marque"`, `data-cle="reseau"`, `href="/sites/1/equipment?add=1" data-ouvre="nouvel-equipement"`,
		`<dialog class="dlg" id="nouvel-equipement" data-fenetre><form method="post" action="/sites/1/equipment/new"`, `name="fenetre" value="1"`,
		`name="adresse"`, `<datalist id="eq-marques"><option value="ACME"></datalist>`)
	exclut(t, "liste", corps, `<select class="sel" data-cle="type"`, " open>")
	contient(t, "?add=1", envoyer("GET", "/sites/1/equipment?add=1", nil, "marc").Body.String(), `id="nouvel-equipement" data-fenetre open>`)
	w := envoyer("POST", "/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"cam-03"}, "type": {"camera"}, "adresse": {"dix"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	contient(t, "refus", w.Body.String(), `id="nouvel-equipement" data-fenetre open>`, `name="nom" value="cam-03"`, `name="adresse" value="dix"`, `<option value="camera" selected>`, `class="badge ko"`)
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"fenetre": {"1"}, "nom": {"cam-03"}, "type": {"camera"}, "adresse": {"10.60.0.13"}}, "marc"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/equipment/4" {
		t.Errorf("création : %d %s", w.Code, w.Header().Get("Location"))
	}
	lecture := envoyer("GET", "/sites/1/equipment?add=1", nil, "zoe").Body.String()
	exclut(t, "lecture", lecture, `id="nouvel-equipement"`, "add=1", "/equipment/new")
}

// TestListeBaies: occupancy U by U in each row; "+ Baie" and "Créer en
// série" in windows, the series with a preview of its names.
func TestListeBaies(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"IDF-10"}, "hauteur": {"6"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	for _, f := range []url.Values{
		{"mode": {"add"}, "nom": {"OND-01"}, "type": {"onduleur"}, "u": {"1"}, "a": {"2"}},
		{"mode": {"add"}, "nom": {"PP-A"}, "type": {"panneau"}, "u": {"4"}},
		{"mode": {"add"}, "nom": {"SW-01"}, "type": {"switch"}, "u": {"5"}},
		{"mode": {"reserve"}, "libelle": {"Opérateur"}, "u": {"6"}},
	} {
		if w := envoyer("POST", "/sites/1/racks/1/put", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("%v : %d", f, w.Code)
		}
	}
	corps := envoyer("GET", "/sites/1/racks", nil, "marc").Body.String()
	contient(t, "liste", corps, `<span class="ustrip" aria-hidden="true"><i class="a"></i><i class="a"></i><i></i><i class="p"></i><i class="e"></i><i class="r"></i></span>`,
		`<td class="num mono">5/6U</td>`, `<div class="legende">`,
		`href="/sites/1/racks/new" data-ouvre="nouvelle-baie"`, `href="/sites/1/racks/batch" data-ouvre="serie"`,
		`<dialog class="dlg" id="nouvelle-baie" data-fenetre><form method="post" action="/sites/1/racks/new"`,
		`<dialog class="dlg" id="serie" data-fenetre><form method="post" action="/sites/1/racks/batch"`, `data-serie`, `name="premier" value="1"`)
	exclut(t, "liste", corps, " open>")
	contient(t, "/racks/new", envoyer("GET", "/sites/1/racks/new", nil, "marc").Body.String(), `id="nouvelle-baie" data-fenetre open>`)
	contient(t, "/racks/batch", envoyer("GET", "/sites/1/racks/batch", nil, "marc").Body.String(), `id="serie" data-fenetre open>`)
	w := envoyer("POST", "/sites/1/racks/batch", url.Values{"nombre": {"32"}, "hauteur": {"99"}, "prefixe": {"IDF-"}, "premier": {"12"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	contient(t, "refus", w.Body.String(), `id="serie" data-fenetre open>`, `name="hauteur" value="99"`, `name="premier" value="12"`, ">IDF-12 … IDF-43</output>", `class="badge ko"`)
	w = envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"idf-10"}, "hauteur": {"12"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	contient(t, "refus", w.Body.String(), `id="nouvelle-baie" data-fenetre open>`, `name="nom" value="idf-10"`)
	lecture := envoyer("GET", "/sites/1/racks", nil, "zoe").Body.String()
	exclut(t, "lecture", lecture, `id="nouvelle-baie"`, `id="serie"`, "/racks/new", "/racks/batch", "serie.js")
	contient(t, "lecture", lecture, `<span class="ustrip"`)
}

// TestPageBaie: three columns, elevation | photos | location, note and
// contents; no banner or occupancy gauge (the diagram shows it); the
// location only once; "Modifier" in a window.
func TestPageBaie(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/racks/new", url.Values{"nom": {"IDF-10"}, "hauteur": {"6"}, "emplacement": {"Local RDC"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/racks/1/put", url.Values{"mode": {"add"}, "nom": {"SW-01"}, "type": {"switch"}, "u": {"5"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	corps := envoyer("GET", "/sites/1/racks/1", nil, "marc").Body.String()
	contient(t, "page", corps, `<div class="baie3">`, `<section class="pan"><header><h2>Photos</h2>`, `<label class="ajout">`, `<aside class="cote">`,
		`<details><summary>Contenu <span class="badge mono">1</span></summary>`, `<dt class="mono">U5</dt><dd>SW-01</dd>`,
		`href="/sites/1/racks/1/edit" data-ouvre="modifier-baie"`, `<dialog class="dlg" id="modifier-baie" data-fenetre><form method="post" action="/sites/1/racks/1"`,
		`formaction="/sites/1/racks/1/retire" formnovalidate`, `1/6U · 17 %`)
	exclut(t, "page", corps, "ustrip", "jauge", `class="bande"`, `class="faits"`)
	if n := strings.Count(corps, "Local RDC"); n != 1 {
		t.Errorf("emplacement affiché %d fois", n)
	}
	contient(t, "/edit", envoyer("GET", "/sites/1/racks/1/edit", nil, "marc").Body.String(), `id="modifier-baie" data-fenetre open>`)
	w := envoyer("POST", "/sites/1/racks/1", url.Values{"nom": {"IDF-11"}, "hauteur": {"2"}, "emplacement": {"Local RDC"}}, "marc")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("refus : %d", w.Code)
	}
	contient(t, "refus", w.Body.String(), `id="modifier-baie" data-fenetre open>`, `name="nom" value="IDF-11"`, `name="hauteur" value="2"`, `class="badge ko"`)
	lecture := envoyer("GET", "/sites/1/racks/1", nil, "zoe").Body.String()
	exclut(t, "lecture", lecture, `id="modifier-baie"`, "/edit", "/retire", `class="ajout"`)
	contient(t, "lecture", lecture, `<div class="baie3">`, "Local RDC")
}

// TestJaugeDHCP: the gauge's free DHCP range is not load (the percent
// counts the taken and seen addresses only); each segment says what it
// counts.
func TestJaugeDHCP(t *testing.T) {
	_, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/networks/new", url.Values{"nom": {"Bureaux"}, "sous_reseau": {"10.60.0.0/24"},
		"dhcp_debut": {"10.60.0.100"}, "dhcp_fin": {"10.60.0.199"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	for _, p := range []string{"/sites/1/networks", "/sites/1/networks/1"} {
		contient(t, p, envoyer("GET", p, nil, "marc").Body.String(),
			`<i class="pris" title="0 prise"`, `<i class="dhcp" title="100 en DHCP"`)
	}
}
