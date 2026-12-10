package docsite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/modeles"
)

// TestModeleDuCatalogue: a template chosen on the sheet gives the brand,
// the model, the ports and their connector, and its image.
func TestModeleDuCatalogue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device-types":
			w.Write([]byte(`{"tree":[{"path":"ACME","type":"tree"}]}`))
		case "/api/device-types/ACME":
			w.Write([]byte(`{"tree":[{"path":"S8.yaml","type":"blob"}]}`))
		case "/brut/device-types/ACME/S8.yaml":
			w.Write([]byte("manufacturer: ACME\nmodel: Switch 8\nslug: acme-s8\npart_number: S8-POE\nu_height: 2\nfront_image: true\ninterfaces:\n" +
				strings.Repeat("  - name: p\n    type: 1000base-t\n", 8) + "  - name: s\n    type: 10gbase-x-sfpp\n"))
		case "/brut/elevation-images/ACME/acme-s8.front.png":
			w.Write([]byte("\x89PNG\r\n\x1a\n0000"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	api, brut := modeles.API, modeles.Brut
	modeles.API, modeles.Brut = srv.URL+"/api/", srv.URL+"/brut/"
	defer func() { modeles.API, modeles.Brut = api, brut }()

	d, envoyer := hub(t)
	ctx := context.Background()
	// Without a followed brand, the sheet offers no template.
	if c := envoyer("GET", "/sites/1/equipment/new", nil, "marc").Body.String(); strings.Contains(c, `list="modeles-catalogue"`) {
		t.Error("champ du catalogue sans marque suivie")
	}
	if err := modeles.RafraichirMarques(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := modeles.Suivre(ctx, d, "ACME"); err != nil {
		t.Fatal(err)
	}
	if c := envoyer("GET", "/sites/1/equipment/new", nil, "marc").Body.String(); !strings.Contains(c, `<option value="S8">ACME</option>`) || !strings.Contains(c, `list="marques-catalogue"`) || !strings.Contains(c, `<datalist id="marques-catalogue"><option value="ACME"></datalist>`) {
		t.Error("modèle absent de la fiche")
	}
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "modele": {"s8"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("création : %d", w.Code)
	}
	var marque, modele, ref string
	var ports, hauteur, rj, sfp int
	if err := d.DB.QueryRow(`SELECT marque, modele, modele_ref, ports, hauteur_u,
		(SELECT COUNT(*) FROM site_ports WHERE equipement_id = e.id AND connecteur = 'rj45'),
		(SELECT COUNT(*) FROM site_ports WHERE equipement_id = e.id AND connecteur = 'sfp' AND numero = 9)
		FROM site_equipements e WHERE nom = 'SW-01'`).Scan(&marque, &modele, &ref, &ports, &hauteur, &rj, &sfp); err != nil {
		t.Fatal(err)
	}
	if marque != "ACME" || modele != "S8-POE" || ref != "ACME/S8" || ports != 9 || hauteur != 2 || rj != 8 || sfp != 1 {
		t.Errorf("fiche : %s %s %s, %d ports, %dU, %d rj45, %d sfp", marque, modele, ref, ports, hauteur, rj, sfp)
	}
	c := envoyer("GET", "/sites/1/equipment/1", nil, "marc").Body.String()
	for _, m := range []string{`name="modele" value="S8-POE" list="modeles-catalogue"`, `src="/sites/1/equipment/1/image/front"`, `<option value="rj45" selected>`} {
		if !strings.Contains(c, m) {
			t.Errorf("fiche sans %q", m)
		}
	}
	if w := envoyer("GET", "/sites/1/equipment/1/image/front", nil, "zoe"); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
		t.Errorf("image : %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := envoyer("GET", "/sites/1/equipment/1/image/rear", nil, "zoe"); w.Code != http.StatusNotFound {
		t.Errorf("image arrière : %d", w.Code)
	}
	// Saving the sheet again does not reapply the template: a connector
	// corrected by hand stays.
	if _, err := d.DB.Exec(`UPDATE site_ports SET connecteur = 'sfp' WHERE equipement_id = 1 AND numero = 1`); err != nil {
		t.Fatal(err)
	}
	if w := envoyer("POST", "/sites/1/equipment/1", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "marque": {"ACME"}, "modele": {"S8-POE"}, "ports": {"9"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("réenregistrement : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM site_ports WHERE equipement_id = 1 AND numero = 1 AND connecteur = 'sfp'`).Scan(&n)
	if n != 1 {
		t.Error("modèle réappliqué à l'enregistrement")
	}
	d.DB.QueryRow(`SELECT modele_ref FROM site_equipements WHERE id = 1`).Scan(&ref)
	if ref != "ACME/S8" {
		t.Errorf("modèle perdu au réenregistrement : %q", ref)
	}
	// A model entered by hand, outside the catalog: the sheet no longer has
	// a catalog template.
	envoyer("POST", "/sites/1/equipment/1", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "marque": {"ACME"}, "modele": {"Maison"}, "ports": {"9"}}, "marc")
	d.DB.QueryRow(`SELECT modele_ref FROM site_equipements WHERE id = 1`).Scan(&ref)
	if ref != "" {
		t.Errorf("modèle hors catalogue : %q", ref)
	}
	// Changing the template keeps the documented ports, even beyond those of
	// the template: port 9 carries a label, the template has fewer.
	d.DB.Exec(`INSERT INTO site_ports (equipement_id, numero, face, libelle) VALUES (1, 9, 'avant', 'Montant')
		ON CONFLICT (equipement_id, numero, face) DO UPDATE SET libelle = 'Montant'`)
	envoyer("POST", "/sites/1/equipment/1", url.Values{"nom": {"SW-01"}, "type": {"switch"}, "marque": {"ACME"}, "modele": {"S8"}}, "marc")
	var nports int
	var lib string
	d.DB.QueryRow(`SELECT modele_ref, ports FROM site_equipements WHERE id = 1`).Scan(&ref, &nports)
	d.DB.QueryRow(`SELECT libelle FROM site_ports WHERE equipement_id = 1 AND numero = 9`).Scan(&lib)
	if ref != "ACME/S8" || nports != 9 || lib != "Montant" {
		t.Errorf("changement de modèle : ref %q, %d ports, port 9 %q", ref, nports, lib)
	}
	// A panel does not take a template.
	if w := envoyer("POST", "/sites/1/equipment/new", url.Values{"nom": {"PP-01"}, "type": {"panneau"}, "modele": {"S8"}, "ports": {"24"}}, "marc"); w.Code != http.StatusSeeOther {
		t.Fatalf("panneau : %d", w.Code)
	}
	d.DB.QueryRow(`SELECT modele_ref FROM site_equipements WHERE nom = 'PP-01'`).Scan(&ref)
	if ref != "" {
		t.Errorf("panneau avec modèle %q", ref)
	}
}
