package modeles

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// png : le plus petit fichier que DetectContentType prend pour un PNG.
var png = []byte("\x89PNG\r\n\x1a\n0000")

// Bibliotheque monte une fausse bibliothèque et y branche le paquet ;
// appels compte les lectures par chemin.
func bibliotheque(t *testing.T) map[string]int {
	t.Helper()
	appels := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appels[r.URL.Path]++
		switch r.URL.Path {
		case "/api/device-types":
			w.Write([]byte(`{"tree":[{"path":"ACME","type":"tree"},{"path":"Acme Vidéo","type":"tree"},{"path":"Zeta","type":"tree"},{"path":"README.md","type":"blob"}]}`))
		case "/api/device-types/ACME":
			w.Write([]byte(`{"tree":[{"path":"S24P.yaml","type":"blob"},{"path":"R1.yml","type":"blob"},{"path":"notes.txt","type":"blob"}]}`))
		case "/brut/device-types/ACME/S24P.yaml":
			w.Write([]byte("manufacturer: ACME\nmodel: Switch 24 PoE\nslug: acme-s24p\npart_number: S24P\nu_height: 1\nfront_image: true\nrear_image: true\ninterfaces:\n" +
				strings.Repeat("  - name: p\n    type: 1000base-t\n", 24) + "  - name: mgmt\n    type: 1000base-t\n    mgmt_only: true\n  - name: sfp1\n    type: 10gbase-x-sfpp\n  - name: vlan1\n    type: virtual\n  - name: radio\n    type: ieee802.11ax\n  - name: usb\n    type: other\n"))
		case "/brut/elevation-images/ACME/acme-s24p.front.png":
			w.Write(png)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	api, brut := API, Brut
	API, Brut = srv.URL+"/api/", srv.URL+"/brut/"
	t.Cleanup(func() { API, Brut = api, brut })
	return appels
}

func TestCatalogue(t *testing.T) {
	appels := bibliotheque(t)
	d := apptest.Deps(t)
	ctx := context.Background()
	// Rien n'est lu tant que rien n'est demandé ; Echus lit les marques.
	Echus(ctx, d)
	if MarquesLe(ctx, d) == 0 || appels["/api/device-types"] != 1 {
		t.Fatalf("marques non lues : %v", appels)
	}
	Echus(ctx, d)
	if appels["/api/device-types"] != 1 {
		t.Error("marques relues avant un jour")
	}
	if l, _ := Chercher(ctx, d, "acm", 10); len(l) != 2 || l[0].Nom != "ACME" {
		t.Errorf("recherche : %+v", l)
	}
	if l, _ := Chercher(ctx, d, "", 10); l != nil {
		t.Error("recherche vide : rien à afficher")
	}
	if l, _ := Chercher(ctx, d, "%", 10); l != nil {
		t.Errorf("recherche d'un joker : %+v", l)
	}
	if err := Suivre(ctx, d, "Inconnue"); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("marque inconnue : %v", err)
	}
	if err := Suivre(ctx, d, "ACME"); err != nil {
		t.Fatal(err)
	}
	if c, _ := Choix(ctx, d); !slices.Equal(c, []Nom{{"ACME", "R1"}, {"ACME", "S24P"}}) {
		t.Errorf("choix : %v", c)
	}
	for nom, voulu := range map[string]string{"s24p": "ACME/S24P", " S24P ": "ACME/S24P", "S24": "", "": ""} {
		if ref, err := Trouver(ctx, d, "", nom); err != nil || ref != voulu {
			t.Errorf("Trouver(%q) = %q, %v", nom, ref, err)
		}
	}
	if l, _ := Chercher(ctx, d, "acm", 10); len(l) != 1 {
		t.Errorf("une marque suivie ne se propose plus : %+v", l)
	}
	Echus(ctx, d)
	if appels["/api/device-types/ACME"] != 1 {
		t.Error("modèles relus avant une heure")
	}
	if _, err := d.DB.Exec(`UPDATE modeles_marques SET modeles_maj_le = 1 WHERE nom = 'ACME'`); err != nil {
		t.Fatal(err)
	}
	Echus(ctx, d)
	if appels["/api/device-types/ACME"] != 2 {
		t.Error("modèles non relus après une heure")
	}
	// Choisir garde la définition et l'image ; la suite ne relit rien.
	x, err := Choisir(ctx, d, "ACME/S24P")
	if err != nil {
		t.Fatal(err)
	}
	if x.Marque != "ACME" || x.Modele != "Switch 24 PoE" || x.Reference != "S24P" || x.HauteurU != 1 || len(x.Ports) != 26 ||
		x.Ports[0] != "rj45" || x.Ports[24] != "sfp" || x.Ports[25] != "" || !x.Avant || x.Arriere {
		t.Errorf("définition : %+v", x)
	}
	if _, err := Choisir(ctx, d, "ACME/S24P"); err != nil || appels["/brut/device-types/ACME/S24P.yaml"] != 1 {
		t.Errorf("définition relue : %v %v", err, appels)
	}
	if mime, b, err := Image(ctx, d, "ACME/S24P", "avant"); err != nil || mime != "image/png" || len(b) != len(png) {
		t.Errorf("image : %s %v", mime, err)
	}
	if _, _, err := Image(ctx, d, "ACME/S24P", "arriere"); !errors.Is(err, ErrIntrouvable) {
		t.Errorf("image arrière : %v", err)
	}
	for _, ref := range []string{"ACME/Absent", "ACME", "../x", "ACME/../../x", ""} {
		if _, err := Choisir(ctx, d, ref); !errors.Is(err, ErrIntrouvable) {
			t.Errorf("%q : %v", ref, err)
		}
	}
	// Ne plus suivre : les noms partent, le modèle choisi reste.
	if err := NePlusSuivre(ctx, d, "ACME"); err != nil {
		t.Fatal(err)
	}
	if c, _ := Choix(ctx, d); len(c) != 0 {
		t.Errorf("choix après retrait : %v", c)
	}
	if _, err := Lire(ctx, d, "ACME/S24P"); err != nil {
		t.Errorf("modèle choisi perdu : %v", err)
	}
}

func TestBibliothequeInjoignable(t *testing.T) {
	bibliotheque(t)
	API = "http://127.0.0.1:1/"
	d := apptest.Deps(t)
	if err := RafraichirMarques(context.Background(), d); !errors.Is(err, ErrInjoignable) {
		t.Errorf("injoignable : %v", err)
	}
}
