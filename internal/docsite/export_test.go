package docsite

import (
	"context"
	"net/http/httptest"

	"archive/zip"
	"bytes"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

// TestExport: the workbook has its overview, one sheet per network and
// per rack, and the patching.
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
		{"/sites/1/wifi/new", url.Values{"ssid": {"Clinique-Invités"}, "securite": {"wpa2"}, "mdp": {"wifi-s3cret"}}},
	} {
		if w := envoyer("POST", f.chemin, f.v, "marc"); w.Code != http.StatusSeeOther {
			t.Fatalf("%s : %d", f.chemin, w.Code)
		}
	}
	if w := envoyer("GET", "/sites/2/export.xlsx", nil, "marc"); w.Code != http.StatusNotFound {
		t.Errorf("site d'un autre : %d", w.Code)
	}
	// Read-only: the export is open to whoever sees the site.
	w := envoyer("GET", "/sites/1/export.xlsx", nil, "zoe")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="clinique-nord-`) {
		t.Fatalf("export : %d %s", w.Code, w.Header().Get("Content-Disposition"))
	}
	if dossier := os.Getenv("DUMP"); dossier != "" {
		os.WriteFile(dossier+"/export.xlsx", w.Body.Bytes(), 0o644)
	}
	c := lireClasseur(t, w.Body.Bytes())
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
	if strings.Contains(c, "Clé Wi-Fi invités") || strings.Contains(c, "wifi-s3cret") {
		t.Error("identifiant dans l'export")
	}
	if !strings.Contains(c, ">Clinique-Invités<") {
		t.Error("Wi-Fi absent de l'export")
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.site_exported'`).Scan(&n)
	if n != 1 {
		t.Errorf("export journalisé %d fois", n)
	}
	// The choice window is in the site's header; the credentials are only
	// offered there to whoever can display their values.
	p := envoyer("GET", "/sites/1/equipment", nil, "marc").Body.String()
	for _, m := range []string{`data-ouvre="exporter"`, `<dialog class="dlg fen" id="exporter"`, `name="feuille" value="baies" checked`, `name="identifiants" value="1"`, `data-elevation-si="identifiants=1"`} {
		if !strings.Contains(p, m) {
			t.Errorf("en-tête sans %s", m)
		}
	}
	// One choice: the racks alone, without patching.
	w = envoyer("POST", "/sites/1/export.xlsx", url.Values{"feuille": {"baies"}}, "marc")
	if w.Code != http.StatusOK {
		t.Fatalf("choix : %d", w.Code)
	}
	c = lireClasseur(t, w.Body.Bytes())
	for _, m := range []string{`<sheet name="Baie IDF-10"`, `<tabColor rgb="FFE0A100"/>`, `type="dataBar"`, `<autoFilter ref=`, `_xlnm._FilterDatabase`} {
		if !strings.Contains(c, m) {
			t.Errorf("choix sans %q", m)
		}
	}
	for _, m := range []string{`<sheet name="Réseaux"`, `<sheet name="VLAN 10 Bureaux"`, `>Cam hall<`, `<sheet name="Identifiants"`} {
		if strings.Contains(c, m) {
			t.Errorf("choix avec %q", m)
		}
	}
	// The credentials: refused without elevation.
	if w := envoyer("POST", "/sites/1/export.xlsx", url.Values{"feuille": {"baies"}, "identifiants": {"1"}}, "marc"); w.Code != http.StatusForbidden {
		t.Errorf("identifiants sans élévation : %d", w.Code)
	}
}

func lireClasseur(t *testing.T, b []byte) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	var tout strings.Builder
	for _, f := range z.File {
		r, _ := f.Open()
		x, _ := io.ReadAll(r)
		r.Close()
		tout.WriteString(f.Name + "\n" + string(x) + "\n")
	}
	return tout.String()
}

// TestExportIdentifiants: under elevation and with the right, the
// workbook carries the credentials and their values, and the export is
// logged; without elevation, nothing comes out.
func TestExportIdentifiants(t *testing.T) {
	d, _ := hub(t)
	scelle, err := d.Cles.Sceller([]byte("s3cret-invités"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE identifiants SET mdp = ? WHERE id = 7`, scelle); err != nil {
		t.Fatal(err)
	}
	// The Wi-Fi password goes with the credentials' values, nowhere else.
	wifi, err := d.Cles.Sceller([]byte("wifi-s3cret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO site_wifi (site_id, ssid, securite, mdp, cree_le, modifie_le) VALUES (1, 'Clinique-Invités', 'wpa2', ?, 1, 1), (2, 'Est-Invités', 'wpa2', ?, 1, 1)`, wifi, wifi); err != nil {
		t.Fatal(err)
	}
	admin := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin"}
	demande := func(ctx context.Context) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/sites/1/export.xlsx", nil).WithContext(app.AvecUtilisateur(ctx, admin))
		ecrireClasseur(w, r, d, site{ID: 1, Nom: "Clinique Nord"}, map[string]bool{}, true)
		return w
	}
	if w := demande(context.Background()); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "PK") {
		t.Fatalf("sans élévation : %d", w.Code)
	}
	w := demande(auth.MarquerEleve(context.Background()))
	if w.Code != http.StatusOK {
		t.Fatalf("export : %d", w.Code)
	}
	c := lireClasseur(t, w.Body.Bytes())
	for _, m := range []string{`<sheet name="Credentials"`, `>Clé Wi-Fi invités<`, `>s3cret-invités<`, `>Password<`, `<tabColor rgb="FFD64545"/>`, `>Clinique-Invités<`, `>wifi-s3cret<`} {
		if !strings.Contains(c, m) {
			t.Errorf("classeur sans %q", m)
		}
	}
	if strings.Contains(c, "Clé Est") || strings.Contains(c, "Est-Invités") {
		t.Error("identifiant d'un autre site")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credentials_exported'`); n != 1 {
		t.Errorf("export d'identifiants journalisé %d fois", n)
	}
}
