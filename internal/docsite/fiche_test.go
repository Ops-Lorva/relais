package docsite

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestFicheEquipement : la fiche n'a plus de champ Adresse ; ses adresses
// vivent dans la liste « Ports et interfaces », interfaces logiques en
// tête, l'une marquée principale ; l'identifiant se choisit par son nom ;
// la colonne de droite montre la baie, le relevé. Sans le droit : ni
// enregistrement, ni ajout, ni retrait.
func TestFicheEquipement(t *testing.T) {
	d, envoyer := hub(t)
	for _, f := range []url.Values{
		{"nom": {"Bureaux"}, "vlan": {"10"}, "sous_reseau": {"192.168.9.0/24"}},
		{"nom": {"Vidéo"}, "vlan": {"20"}, "sous_reseau": {"10.60.0.0/24"}},
	} {
		if w := envoyer("POST", "/sites/1/networks/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	for _, f := range []url.Values{
		{"fenetre": {"1"}, "nom": {"SW-A"}, "type": {"switch"}, "marque": {"ACME"}, "adresse": {"192.168.9.2"}, "ports": {"4"}},
		{"fenetre": {"1"}, "nom": {"cam-0001"}, "type": {"camera"}, "adresse": {"10.60.0.11"}},
	} {
		if w := envoyer("POST", "/sites/1/equipment/new", f, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d", f.Get("nom"), w.Code)
		}
	}
	// L'adresse de la fenêtre fait la première ligne : une interface sans
	// nom pour le switch, le port unique de la caméra.
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND adresse = '192.168.9.2' AND interfaces = '[{"nom":"","adresse":"192.168.9.2"}]'`); n != 1 {
		t.Error("première ligne du switch")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements e JOIN site_ports p ON p.equipement_id = e.id AND p.numero = 1 AND p.adresse = '10.60.0.11'
		WHERE e.id = 2 AND e.ports = 1 AND e.adresse = '10.60.0.11' AND e.interfaces = '[]'`); n != 1 {
		t.Error("première ligne de la caméra")
	}
	corps := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	contient(t, "fiche", corps, `<span class="tape">SW-A</span><span class="badge">Switch</span>`, `<div class="ecran deux-cinq">`, `<fieldset class="champs c4 fs0">`,
		`name="identifiant_nom" value="" list="eq-identifiants"`, `<datalist id="eq-identifiants"><option value="Clé Wi-Fi invités"></datalist>`,
		`<aside class="cote posee">`, `<section class="pan plein" id="ports"><header><h2>Ports et interfaces</h2>`, `<tr class="groupe"><td colspan="8">Interfaces</td></tr>`,
		`name="interfaces" value="1"`, `<input class="princ" type="radio" name="principale" value="i0" checked`, `name="iadr_0" value="192.168.9.2"`,
		`<td class="muted">Bureaux · 10</td>`, `name="principale" value="p1"`, `name="na_1" value=""`, `list="eq-cibles"`, `<datalist id="eq-cibles"><option value="cam-0001"></datalist>`,
		`name="ajout" value="ports" form="f-ports"`, `name="ajout" value="interface" form="f-ports"`, `name="x_4"`, `name="ix_0"`, `form="f-ports">Enregistrer les ports</button>`)
	exclut(t, "fiche", corps, `name="adresse"`, `name="ports"`, `name="if_nom"`, `<select class="sel" name="identifiant"`)
	if strings.Index(corps, ">Interfaces</td>") > strings.Index(corps, `name="l_1"`) {
		t.Error("interfaces après les ports")
	}

	ports := func(f url.Values, code int) string {
		t.Helper()
		w := envoyer("POST", "/sites/1/equipment/1/ports", f, "marc")
		if w.Code != code {
			t.Fatalf("ports %v : %d\n%s", f, w.Code, w.Body)
		}
		return w.Body.String()
	}
	// + Interface : la liste revient enregistrée, avec la nouvelle ligne.
	ports(url.Values{"interfaces": {"1"}, "inom_0": {"vlan10"}, "ilib_0": {"Administration"}, "iadr_0": {"192.168.9.2"}, "principale": {"i0"},
		"ajout": {"interface"}, "ajout_nom": {"vlan20"}}, http.StatusSeeOther)
	// Branché sur : un équipement du site par son nom (port 1 de la
	// caméra, son seul port) ; du texte libre, le port à la suite.
	ports(url.Values{"interfaces": {"2"}, "inom_0": {"vlan10"}, "iadr_0": {"192.168.9.2"}, "inom_1": {"vlan20"}, "iadr_1": {"10.60.0.2"}, "principale": {"i1"},
		"na_1": {"Prise B1-01"}, "pa_1": {"3"}, "na_2": {"CAM-0001"}, "pa_2": {""}}, http.StatusSeeOther)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND adresse = '10.60.0.2' AND interfaces = '[{"nom":"vlan10","adresse":"192.168.9.2"},{"nom":"vlan20","adresse":"10.60.0.2"}]'`); n != 1 {
		t.Error("interfaces et principale")
	}
	lien := func(eq, n int) string {
		t.Helper()
		var v string
		if err := d.DB.QueryRow(`SELECT IFNULL(vers_equipement_id || ':' || vers_port, vers_texte) FROM site_ports WHERE equipement_id = ? AND numero = ? AND face = 'avant'`, eq, n).Scan(&v); err != nil {
			t.Fatalf("%d:%d : %v", eq, n, err)
		}
		return v
	}
	if a, b, c := lien(1, 1), lien(1, 2), lien(2, 1); a != "Prise B1-01 3" || b != "2:1" || c != "1:2" {
		t.Errorf("liens : %q %q %q", a, b, c)
	}
	// La liste des équipements suit la principale, la caméra ses autres
	// adresses.
	liste := envoyer("GET", "/sites/1/equipment", nil, "marc").Body.String()
	contient(t, "liste", liste, `<span class="mono">10.60.0.2</span> <span class="muted">Vidéo</span><br><span class="mono">192.168.9.2</span> <span class="muted">Bureaux</span>`)
	// Port inconnu de l'équipement nommé ; adresse sur deux lignes.
	ports(url.Values{"na_1": {"cam-0001"}, "pa_1": {"7"}}, http.StatusBadRequest)
	ports(url.Values{"interfaces": {"1"}, "inom_0": {"vlan10"}, "iadr_0": {"192.168.9.2"}, "ad_3": {"192.168.9.2"}}, http.StatusBadRequest)

	// + 2 ports, puis retrait du port 1 : les suivants prennent son
	// numéro, avec leurs liens tenus des deux côtés.
	ports(url.Values{"na_2": {"cam-0001"}, "va_2": {"2:avant"}, "pa_2": {"1"}, "ajout": {"ports"}, "ajout_n": {"2"}}, http.StatusSeeOther)
	if n := compter(t, d, `SELECT ports FROM site_equipements WHERE id = 1`); n != 6 {
		t.Fatalf("%d ports après l'ajout", n)
	}
	ports(url.Values{"x_1": {"1"}, "l_1": {"Supprimé"}, "na_2": {"cam-0001"}, "va_2": {"2:avant"}, "pa_2": {"1"}, "l_3": {"Bureau 3"}, "ad_3": {"192.168.9.30"}, "principale": {"p3"}}, http.StatusSeeOther)
	if n := compter(t, d, `SELECT ports FROM site_equipements WHERE id = 1`); n != 5 {
		t.Fatalf("%d ports après le retrait", n)
	}
	if a, c := lien(1, 1), lien(2, 1); a != "2:1" || c != "1:1" {
		t.Errorf("liens renumérotés : %q %q", a, c)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 2 AND libelle = 'Bureau 3' AND adresse = '192.168.9.30'`); n != 1 {
		t.Error("port 3 devenu 2")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 6 AND libelle = '' AND adresse = '' AND vers_equipement_id IS NULL AND vers_texte = ''`); n != 1 {
		t.Error("dernière ligne vidée")
	}
	// Principale sur un port ; interfaces non postées : gardées.
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND adresse = '192.168.9.30' AND interfaces LIKE '%vlan20%'`); n != 1 {
		t.Error("principale sur un port")
	}
	fiche := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	contient(t, "fiche", fiche, `name="principale" value="p2" checked`, `name="na_1" value="cam-0001"`, `name="va_1" value="2:avant"`, `<a class="ic" href="/sites/1/equipment/2"`)
	// Retirer la ligne principale : la première adresse qui reste prend
	// sa place.
	ports(url.Values{"x_2": {"1"}, "na_1": {"cam-0001"}, "va_1": {"2:avant"}, "pa_1": {"1"}}, http.StatusSeeOther)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND adresse = '192.168.9.2' AND ports = 4`); n != 1 {
		t.Error("principale après retrait")
	}

	// Identifiant par son nom ; inconnu : refusé ; vide : aucun.
	ident := func(nom string, code int) {
		t.Helper()
		if w := envoyer("POST", "/sites/1/equipment/1", url.Values{"nom": {"SW-A"}, "type": {"switch"}, "identifiant": {"0"}, "identifiant_nom": {nom}}, "marc"); w.Code != code {
			t.Errorf("identifiant %q : %d", nom, w.Code)
		}
	}
	ident("clé wi-fi invités", http.StatusSeeOther)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND identifiant_id = 7 AND adresse = '192.168.9.2' AND ports = 4`); n != 1 {
		t.Error("identifiant par son nom, ou fiche qui perd ses lignes")
	}
	ident("Clé Est", http.StatusBadRequest)
	ident("", http.StatusSeeOther)
	if n := compter(t, d, `SELECT COUNT(*) FROM site_equipements WHERE id = 1 AND identifiant_id IS NULL`); n != 1 {
		t.Error("identifiant vidé")
	}

	// Lecture seule : rien ne s'écrit.
	lecture := envoyer("GET", "/sites/1/equipment/1", nil, "zoe").Body.String()
	contient(t, "lecture", lecture, `<fieldset class="champs c4 fs0" disabled>`, `<fieldset class="fs0" disabled>`, "Ports et interfaces")
	exclut(t, "lecture", lecture, "Enregistrer les ports", `name="ajout"`, `name="x_1"`, `name="ix_0"`, "/retire")
}

// TestFichePanneau : un seul type de panneau ; support par port, choisi
// aussi à l'ajout ; avant et arrière côte à côte.
func TestFichePanneau(t *testing.T) {
	d, envoyer := hub(t)
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"PP-A"}, "type": {"panneau"}, "ports": {"2"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND support = 'rj45'`); n != 2 {
		t.Errorf("%d ports RJ45", n)
	}
	if w := envoyer("POST", "/sites/1/equipment/1/ports", url.Values{"s_1": {"rj45"}, "s_2": {"rj45"}, "ajout": {"ports"}, "ajout_n": {"2"}, "ajout_s": {"fibre-duplex"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero IN (3, 4) AND support = 'fibre-duplex'`); n != 2 {
		t.Error("ports ajoutés en fibre duplex")
	}
	corps := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	contient(t, "panneau", corps, `<h2>Ports</h2>`, `<th class="c-sup">Support</th><th class="c-lien">Avant</th><th class="c-lien">Arrière</th>`,
		`name="ajout_s" form="f-ports"`, `name="s_4" aria-label="Support 4"><option value="rj45">RJ45</option><option value="fibre-simplex">Fibre simplex</option><option value="fibre-duplex" selected>Fibre duplex</option>`)
	exclut(t, "panneau", corps, `name="ajout_nom"`, `name="ad_1"`, `name="c_1"`, "Interfaces")
	// Brassé par le nom d'une face.
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"SW-A"}, "type": {"switch"}, "ports": {"2"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if w := envoyer("POST", "/sites/1/equipment/2/ports", url.Values{"na_1": {"PP-A · Arrière"}, "pa_1": {"3"}, "na_2": {"pp-a"}, "pa_2": {"4"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND ((numero = 3 AND face = 'arriere' AND vers_equipement_id = 2 AND vers_port = 1) OR (numero = 4 AND face = 'avant' AND vers_equipement_id = 2 AND vers_port = 2))`); n != 2 {
		t.Error("brassage par le nom d'une face")
	}
	contient(t, "switch", envoyer("GET", "/sites/1/equipment/2", nil, "marc").Body.String(), `name="na_1" value="PP-A · Arrière"`, `<option value="PP-A · Avant"><option value="PP-A · Arrière">`)
}
