package equipements

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/lignes"
)

// TestLignesHostiles (Review Focus 4, partie T1) : injection HTML dans
// description et nom, rangée telle quelle et échappée à l'affichage ;
// valeur énorme, caractère de contrôle, VLAN hors bornes ou type inconnu
// écartés au hub même si l'agent les laisse passer ; 100 000 lignes en
// plusieurs parties bornées à 10 000 pour l'exécution.
func TestLignesHostiles(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true,
		`@equipement serie=FOC1 nom="<img src=x onerror=alert(1)>"`,
		`@interface nom=Gi1/0/1 etat=up description="<script>alert('x')</script>"`)
	id := b.id("FOC1")
	w := b.faire(lea, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("fiche : %d", w.Code)
	}
	corps := w.Body.String()
	if strings.Contains(corps, "<script>alert") || strings.Contains(corps, "<img src=x") {
		t.Fatal("HTML injecté non échappé")
	}
	if !strings.Contains(corps, "&lt;script&gt;alert(&#39;x&#39;)&lt;/script&gt;") {
		t.Fatalf("description absente de la fiche")
	}

	enorme := strings.Repeat("A", lignes.TailleValeurMax+1)
	b.exec("h-2", 1, "console:console1")
	b.brut(1, agentproto.ExecutionDonnees{ID: "h-2", Partie: 1, Derniere: true, Lignes: []lignes.Ligne{
		{Type: "equipement", Champs: map[string]string{"serie": "FOC1"}},
		{Type: "interface", Champs: map[string]string{"nom": "Gi1/0/2", "description": enorme}},
		{Type: "interface", Champs: map[string]string{"nom": "Gi1/0/3\x1b[2J"}},
		{Type: "vlan", Champs: map[string]string{"id": "5000"}},
		{Type: "inconnu", Champs: map[string]string{"nom": "x"}},
		{Type: "interface", Champs: map[string]string{"nom": "Gi1/0/4", "cle_inconnue": "y"}},
	}})
	if n := b.entier(`SELECT COUNT(*) FROM equipement_interfaces WHERE nom != 'Gi1/0/1'`); n != 1 {
		t.Fatalf("%d interfaces gardées, 1 attendue", n)
	}
	if n := b.entier(`SELECT COUNT(*) FROM equipement_vlans`); n != 0 {
		t.Fatalf("VLAN hors bornes rangé")
	}

	b.exec("h-3", 1, "console:console1")
	for p := 1; p <= 10; p++ {
		l := make([]lignes.Ligne, lignes.ParExecutionMax)
		for i := range l {
			l[i] = lignes.Ligne{Type: "vlan", Champs: map[string]string{"id": "10"}}
		}
		if p == 1 {
			l[0] = lignes.Ligne{Type: "equipement", Champs: map[string]string{"serie": "FOC1"}}
		}
		b.brut(1, agentproto.ExecutionDonnees{ID: "h-3", Partie: p, Derniere: p == 10, Lignes: l})
	}
	b.brut(1, agentproto.ExecutionDonnees{ID: "h-3", Partie: 11, Derniere: true, Lignes: make([]lignes.Ligne, lignes.ParExecutionMax+1)})
	if n := b.entier(`SELECT COUNT(*) FROM equipement_vlans`); n != lignes.ParExecutionMax-1 {
		t.Fatalf("%d VLAN rangés, %d attendus", n, lignes.ParExecutionMax-1)
	}
}

// TestAutreSite : un technicien ne voit ni la fiche, ni la liste, ni les
// connexions d'un équipement d'un autre site, et n'y ajoute rien ; un
// équipement qui change de site garde, dans ses exécutions, le site de
// l'époque.
func TestAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW-NORD`)
	id := b.id("FOC1")
	for _, c := range []struct {
		methode, chemin string
		form            url.Values
	}{
		{http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil},
		{http.MethodGet, "/sites/1/equipment", nil},
		{http.MethodPost, "/sites/1/equipment", url.Values{"adresse": {"192.0.2.60"}}},
		{http.MethodPost, fmt.Sprintf("/equipment/%d/reread", id), url.Values{}},
	} {
		if w := b.faire(marc, c.methode, c.chemin, c.form); w.Code != http.StatusNotFound {
			t.Errorf("%s %s : %d", c.methode, c.chemin, w.Code)
		}
	}
	if n := b.entier(`SELECT COUNT(*) FROM candidats`); n != 0 {
		t.Fatal("candidat ajouté depuis un autre site")
	}
	if w := b.faire(lea, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SW-NORD") {
		t.Fatalf("Léa : %d", w.Code)
	}
	// Le switch part au site 2 : l'exécution d'avant garde le site 1.
	b.exec("h-2", 2, "console:console1")
	b.donnees(2, "h-2", 1, true, `@equipement serie=FOC1 nom=SW-NORD`)
	if s := b.texte(`SELECT group_concat(site_id, ',') FROM (SELECT site_id FROM equipement_executions WHERE equipement_id = ? ORDER BY lu_le)`, id); s != "1,2" {
		t.Fatalf("sites des exécutions : %s", s)
	}
	if w := b.faire(lea, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil); w.Code != http.StatusNotFound {
		t.Fatalf("Léa après le départ : %d", w.Code)
	}
	if w := b.faire(marc, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil); w.Code != http.StatusOK {
		t.Fatalf("Marc après l'arrivée : %d", w.Code)
	}
}

// TestAjoutManuel : un technicien du site ajoute un équipement à la main
// (adresse vérifiée, nom libre) ; il apparaît dans la liste du site, est
// déclaré pour le coffre et se retire sans être supprimé.
func TestAjoutManuel(t *testing.T) {
	b := nouveauBanc(t)
	for _, a := range []string{"pas-une-adresse", "127.0.0.1", "0.0.0.0", "224.0.0.1"} {
		if w := b.faire(lea, http.MethodPost, "/sites/1/equipment", url.Values{"adresse": {a}}); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s : %d", a, w.Code)
		}
	}
	w := b.faire(lea, http.MethodPost, "/sites/1/equipment", url.Values{"adresse": {" 192.0.2.60 "}, "nom": {"Switch <b>bureau</b>"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/sites/1/equipment" {
		t.Fatalf("ajout : %d %s", w.Code, w.Body.String())
	}
	if w := b.faire(lea, http.MethodPost, "/sites/1/equipment", url.Values{"adresse": {"192.0.2.60"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("doublon : %d", w.Code)
	}
	corps := b.faire(lea, http.MethodGet, "/sites/1/equipment", nil).Body.String()
	if !strings.Contains(corps, "192.0.2.60") || !strings.Contains(corps, "Switch &lt;b&gt;bureau&lt;/b&gt;") {
		t.Fatalf("liste du site sans l'ajout")
	}
	if s := b.texte(`SELECT source || ' ' || ajoute_par FROM candidats WHERE adresse = '192.0.2.60'`); s != "manuel 1" {
		t.Fatalf("candidat %q", s)
	}
	if l, err := Connexions(context.Background(), b.d, lea, 1); err != nil || indice(valeurs(l), "ssh:192.0.2.60") < 0 {
		t.Fatalf("connexion proposée : %v %v", valeurs(l), err)
	}
	cid := b.entier(`SELECT id FROM candidats WHERE adresse = '192.0.2.60'`)
	if w := b.faire(marc, http.MethodPost, fmt.Sprintf("/sites/1/equipment/candidates/%d/retire", cid), url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("retrait par un autre site : %d", w.Code)
	}
	if w := b.faire(lea, http.MethodPost, fmt.Sprintf("/sites/1/equipment/candidates/%d/retire", cid), url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("retrait : %d", w.Code)
	}
	if n := b.entier(`SELECT COUNT(*) FROM candidats WHERE adresse = '192.0.2.60' AND retire_le IS NOT NULL`); n != 1 {
		t.Fatal("candidat non retiré (ou supprimé)")
	}
	if n := b.entier(`SELECT COUNT(*) FROM journal WHERE action IN ('equipements.audit.added', 'equipements.audit.removed')`); n != 2 {
		t.Fatalf("journal : %d", n)
	}
}

// TestParc : /equipment liste les équipements des sites visibles, et
// ?device= ceux d'un boîtier.
func TestParc(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW-NORD`)
	b.exec("h-2", 2, "console:console1")
	b.donnees(2, "h-2", 1, true, `@equipement serie=FOC2 nom=SW-EST`)
	nord, est := b.id("FOC1"), b.id("FOC2")
	w := b.faire(lea, http.MethodGet, "/equipment", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("parc : %d", w.Code)
	}
	if corps := w.Body.String(); !strings.Contains(corps, fmt.Sprintf(`href="/equipment/%d"`, nord)) || strings.Contains(corps, "SW-EST") ||
		!strings.Contains(corps, "Clinique Nord") {
		t.Fatalf("parc de Léa :\n%s", corps)
	}
	corps := b.faire(bruno, http.MethodGet, "/equipment?device=2", nil).Body.String()
	if !strings.Contains(corps, fmt.Sprintf(`href="/equipment/%d"`, est)) || strings.Contains(corps, "SW-NORD") {
		t.Fatalf("parc du boîtier 2 :\n%s", corps)
	}
	if corps := b.faire(lea, http.MethodGet, "/equipment?device=2", nil).Body.String(); strings.Contains(corps, "SW-EST") {
		t.Fatal("boîtier d'un autre site listé")
	}
}

// TestFicheLiens : les boutons de la fiche mènent à des routes qui
// existent (historique des configurations, stockage).
func TestFicheLiens(t *testing.T) {
	b := nouveauBanc(t)
	b.exec("h-1", 1, "console:console1")
	b.donnees(1, "h-1", 1, true, `@equipement serie=FOC1 nom=SW-NORD`)
	id := b.id("FOC1")
	corps := b.faire(lea, http.MethodGet, fmt.Sprintf("/equipment/%d", id), nil).Body.String()
	for _, l := range []string{fmt.Sprintf(`href="/configs?equipment=%d"`, id), fmt.Sprintf(`href="/equipment/%d/storage"`, id)} {
		if !strings.Contains(corps, l) {
			t.Errorf("lien %s absent", l)
		}
	}
}
