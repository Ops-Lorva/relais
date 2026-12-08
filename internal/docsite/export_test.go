package docsite

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

// TestExport : le classeur a sa vue d'ensemble, une feuille par réseau et
// par baie, et le brassage.
func TestExport(t *testing.T) {
	d, envoyer := hub(t)
	for _, f := range []struct {
		chemin string
		v      url.Values
	}{
		{"/sites/1/networks/new", url.Values{"nom": {"Bureaux"}, "vlan": {"10"}, "sous_reseau": {"192.168.9.0/24"}, "passerelle": {"192.168.9.1"}}},
		{"/sites/1/networks/new", url.Values{"nom": {"Vidéo"}, "vlan": {"20"}, "sous_reseau": {"10.60.0.0/24"}}},
		{"/sites/1/networks/1/reserve", url.Values{"adresse": {"192.168.9.50"}, "libelle": {"Imprimante"}}},
		{"/sites/1/racks/new", url.Values{"nom": {"IDF-10"}, "hauteur": {"6"}, "emplacement": {"Local technique"}}},
		{"/sites/1/equipment/new", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "marque": {"ACME"}, "modele": {"S8"}, "adresse": {"192.168.9.2"}, "ports": {"8"}}},
		{"/sites/1/equipment/new", url.Values{"nom": {"cam-0001"}, "type": {"camera"}, "adresse": {"10.60.0.21"}, "ports": {"1"}}},
		{"/sites/1/equipment/new", url.Values{"nom": {"OND-01"}, "type": {"onduleur"}}},
		{"/sites/1/racks/1/place", url.Values{"equipement": {"1"}, "u": {"5"}, "a": {"6"}}},
		{"/sites/1/racks/1/reserve", url.Values{"libelle": {"Switch 2027"}, "u": {"2"}}},
		{"/sites/1/equipment/1/ports", url.Values{"l_1": {"Cam hall"}, "c_1": {"rj45"}, "m_1": {"acces"}, "r_1": {"2"}, "va_1": {"2:avant"}, "pa_1": {"1"}, "ta_2": {"Borne accueil"}}},
	} {
		if w := envoyer("POST", f.chemin, f.v, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d", f.chemin, w.Code)
		}
	}
	if w := envoyer("GET", "/sites/2/export.xlsx", nil, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("site d'un autre : %d", w.Code)
	}
	// Lecture seule : l'export est ouvert à qui voit le site.
	w := envoyer("GET", "/sites/1/export.xlsx", nil, "zoe")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="clinique-nord-`) {
		t.Fatalf("export : %d %s", w.Code, w.Header().Get("Content-Disposition"))
	}
	if dossier := os.Getenv("DUMP"); dossier != "" {
		os.WriteFile(dossier+"/export.xlsx", w.Body.Bytes(), 0o644)
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var tout strings.Builder
	for _, f := range z.File {
		r, _ := f.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		tout.WriteString(f.Name + "\n" + string(b) + "\n")
	}
	c := tout.String()
	for _, m := range []string{
		`<sheet name="Vue d&#39;ensemble"`, `<sheet name="Réseaux"`, `<sheet name="VLAN 10 Bureaux"`, `<sheet name="VLAN 20 Vidéo"`, `<sheet name="Équipements sans réseau"`,
		`<sheet name="Baie IDF-10"`, `<sheet name="Brassage hors baie"`,
		`location="&#39;Baie IDF-10&#39;!A1"`, `location="&#39;VLAN 20 Vidéo&#39;!A1"`, `location="&#39;Vue d&#39;&#39;ensemble&#39;!A1"`,
		`>192.168.9.0/24<`, `>Imprimante<`, `>Local technique<`, `>Switch 2027<`, `>Réservé<`, `>Cam hall<`, `>cam-0001<`, `>Borne accueil<`, `>OND-01<`, `>Onduleur<`,
	} {
		if !strings.Contains(c, m) {
			t.Errorf("classeur sans %q", m)
		}
	}
	if strings.Contains(c, "Clé Wi-Fi invités") {
		t.Error("identifiant dans l'export")
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.site_exported'`).Scan(&n)
	if n != 1 {
		t.Errorf("export journalisé %d fois", n)
	}
	// Le bouton est dans l'en-tête du site.
	if p := envoyer("GET", "/sites/1/equipment", nil, "zoe").Body.String(); !strings.Contains(p, `href="/sites/1/export.xlsx"`) {
		t.Error("bouton d'export absent")
	}
}
