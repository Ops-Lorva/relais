package bibliotheque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// TestSansFichiersSite: without fichiers.site, a site's folders and files
// do not exist in the library (404), nor for the lists outside it
// (FiltreDossiers, FichierVisible: script parameters, operations); the
// library's own folders stay.
func TestSansFichiersSite(t *testing.T) {
	d, mux, g := preparerGarde(t)
	sans := droits.Technicien()
	delete(sans, droits.FichiersSite)
	lou := &app.Utilisateur{ID: 3, Nom: "Lea", Role: "technicien", Droits: sans, Sites: []int64{1}}
	for _, p := range []string{
		"/library?folder=" + id(g.racine1),
		"/library/files/" + id(g.fichier1),
		"/library/files/" + id(g.fichier1) + "/download",
		"/library/files/" + id(g.fichier1) + "/download?view=1",
	} {
		w := lire(mux, p, lou)
		if b := w.Body.String(); w.Code != http.StatusNotFound || strings.Contains(b, "nord.md") || strings.Contains(b, "Clinique Nord") {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	f := url.Values{"boitier": {"4"}}
	if w := servir(mux, httptest.NewRequest("POST", "/library/files/"+id(g.fichier1)+"/send", strings.NewReader(f.Encode())), lou); w.Code != http.StatusNotFound {
		t.Errorf("send: %d", w.Code)
	}
	if w := lire(mux, "/library", lou); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "nord.md") {
		t.Errorf("/library: %d", w.Code)
	}
	if w := lire(mux, "/library?folder="+id(g.cisco), lou); w.Code != http.StatusOK {
		t.Errorf("library folder: %d", w.Code)
	}
	cisco, err := AjouterFichier(context.Background(), d, g.cisco, "ios.txt", strings.NewReader("ios"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if w := lire(mux, "/library/files/"+id(cisco)+"/download", lou); w.Code != http.StatusOK || w.Body.String() != "ios" {
		t.Errorf("library file: %d", w.Code)
	}
	ctx := context.Background()
	if FichierVisible(ctx, d, lou, g.fichier1) == nil || DossierVisible(ctx, d, lou, g.racine1) == nil {
		t.Error("site folder visible to the lists outside the library")
	}
	filtre, args := FiltreDossiers(lou, "d")
	var n int
	if err := d.DB.QueryRow(`SELECT COUNT(*) FROM dossiers d WHERE d.site_id IS NOT NULL AND `+filtre, args...).Scan(&n); err != nil || n != 0 {
		t.Errorf("FiltreDossiers: %d site folders, %v", n, err)
	}
	// The right gives them back.
	if FichierVisible(ctx, d, lea3, g.fichier1) != nil {
		t.Error("with fichiers.site: file of site 1 hidden")
	}
}
