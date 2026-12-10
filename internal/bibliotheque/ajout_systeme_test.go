package bibliotheque

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestAjoutParLeSysteme: a file added without a user (parID 0, drop of an
// execution started on the box) is kept, ajoute_par NULL.
func TestAjoutParLeSysteme(t *testing.T) {
	d, _ := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	id, err := AjouterFichier(context.Background(), d, cisco, "rapport.md", strings.NewReader("# Rapport"), 0)
	if err != nil {
		t.Fatalf("ajout sans utilisateur : %v", err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND ajoute_par IS NULL`, id); n != 1 {
		t.Error("ajoute_par n'est pas NULL")
	}
}

// TestDeposeParLeReseau: a file arrived through the network (TFTP),
// outside any hub action, is marked; the list and the panel show it with
// a badge, in fr, en and es (M2 of the v1 audit). An ordinary file has
// none.
func TestDeposeParLeReseau(t *testing.T) {
	d, mux := hub(t)
	cisco := dossier(t, d, nil, "Cisco")
	id, err := AjouterDepotReseau(context.Background(), d, cisco, "sw-01.cfg", strings.NewReader("hostname sw-01"))
	if err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM fichiers WHERE id = ? AND depose_reseau = 1 AND ajoute_par IS NULL`, id); n != 1 {
		t.Fatal("dépôt réseau non marqué")
	}
	autre, err := AjouterFichier(context.Background(), d, cisco, "notes.txt", strings.NewReader("x"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	liste := servir(mux, httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d", cisco), nil), admin).Body.String()
	if strings.Count(liste, "Déposé par le réseau") != 1 {
		t.Errorf("liste : %d puces, 1 attendue", strings.Count(liste, "Déposé par le réseau"))
	}
	panneau := servir(mux, httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d&sel=%d", cisco, id), nil), admin).Body.String()
	if strings.Count(panneau, "Déposé par le réseau") != 2 {
		t.Errorf("panneau du dépôt : %d puces, 2 attendues (liste et panneau)", strings.Count(panneau, "Déposé par le réseau"))
	}
	panneau = servir(mux, httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d&sel=%d", cisco, autre), nil), admin).Body.String()
	if strings.Count(panneau, "Déposé par le réseau") != 1 {
		t.Error("puce sur un fichier ordinaire")
	}
	for langue, texte := range map[string]string{"en": "Dropped over the network", "es": "Depositado por la red"} {
		r := apptest.EnLangue(apptest.ConnecterComme(httptest.NewRequest("GET", fmt.Sprintf("/library?folder=%d", cisco), nil), admin), langue)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), texte) {
			t.Errorf("%s : %q absent", langue, texte)
		}
	}
}
