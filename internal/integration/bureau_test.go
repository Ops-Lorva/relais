package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/groupes"
)

// appairerAuBureau demande un code d'appairage sans choisir de site,
// lance l'agent de test et attend le boîtier en ligne.
func appairerAuBureau(t *testing.T, h *hub, admin *navigateur, nom string) *agentTest {
	t.Helper()
	r := exiger(t, "code d'appairage sans site", admin.post("/devices/new", url.Values{"nom": {nom}}), http.StatusOK)
	a := lancerAgent(t, h.URL, codeAffiche(t, r.Corps))
	attendre(t, nom+" en ligne", func() bool { return h.P.EnLigne(a.Rep.BoitierID) })
	attendre(t, "console1 de "+nom+" signalée", func() bool {
		var n int
		h.D.DB.QueryRow(`SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, a.Rep.BoitierID).Scan(&n)
		return n == 1
	})
	return a
}

// TestBureauDroits : le site par défaut, né à l'installation, reçoit le
// boîtier appairé sans site. Admin, technicien d'un site, technicien d'un
// autre site et technicien par groupe le voient tous et y agissent
// (fiche, filtre de la liste, console, dépôt de fichier) sans droit
// accordé ; ses identifiants se lisent sans secret par les techniciens et
// ne s'écrivent que par l'admin ; parti chez un client, le boîtier n'est
// plus vu que par les techniciens de ce site.
func TestBureauDroits(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	var bureau int64
	// Installation en français : le site par défaut s'appelle Bureau.
	if err := h.D.DB.QueryRow(`SELECT id FROM sites WHERE par_defaut = 1 AND nom = 'Bureau'`).Scan(&bureau); err != nil {
		t.Fatalf("site par défaut après l'installation : %v", err)
	}
	nord := creerSite(t, admin, "Clinique Nord")
	est := creerSite(t, admin, "Cabinet Est")
	marc := creerTechnicien(t, h, admin, "Marc", nord)
	nina := creerTechnicien(t, h, admin, "Nina", est)
	otto := creerTechnicien(t, h, admin, "Otto") // aucun site direct
	var ottoID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE email = 'otto@exemple.test'`).Scan(&ottoID); err != nil {
		t.Fatal(err)
	}
	bruno := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	ctx := context.Background()
	g, err := groupes.Creer(ctx, h.D, bruno, "Région Est")
	if err != nil {
		t.Fatal(err)
	}
	if err := groupes.AjouterSites(ctx, h.D, bruno, g, []int64{est}); err != nil {
		t.Fatal(err)
	}
	if err := groupes.Accorder(ctx, h.D, bruno, ottoID, g); err != nil {
		t.Fatal(err)
	}

	a := appairerAuBureau(t, h, admin, "Relais-B")
	var site int64
	h.D.DB.QueryRow(`SELECT site_id FROM boitiers WHERE id = ?`, a.Rep.BoitierID).Scan(&site)
	if site != bureau {
		t.Fatalf("boîtier appairé sans site : site %d, Bureau %d", site, bureau)
	}
	fiche := fmt.Sprintf("/devices/%d", a.Rep.BoitierID)
	pageSite := fmt.Sprintf("/sites/%d", bureau)

	// Un identifiant du Bureau, créé par l'admin sous élévation.
	exiger(t, "identifiant du Bureau", admin.post(pageSite+"/credentials/new", url.Values{
		"nom": {"Accès atelier"}, "utilisateur": {"atelier"}, "mdp": {"SECRET-ATELIER-42"}, "elevation": {admin.elever()},
	}), http.StatusSeeOther)
	var cid int64
	if err := h.D.DB.QueryRow(`SELECT id FROM identifiants WHERE nom = 'Accès atelier' AND site_id = ?`, bureau).Scan(&cid); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		nom  string
		n    *navigateur
		tech bool
	}{{"admin", admin, false}, {"Marc (Clinique Nord)", marc, true}, {"Nina (Cabinet Est)", nina, true}, {"Otto (groupe)", otto, true}} {
		// Voir : liste, filtre Bureau, fiche, site et ses onglets.
		parc := exiger(t, c.nom+" : liste", c.n.get("/devices"), http.StatusOK).Corps
		if !strings.Contains(parc, "Relais-B") || !strings.Contains(parc, `href="/devices?f=bureau"`) {
			t.Errorf("%s : boîtier ou puce Bureau absents de la liste", c.nom)
		}
		if l := exiger(t, c.nom+" : filtre Bureau", c.n.get("/devices?f=bureau"), http.StatusOK).Corps; !strings.Contains(l, "Relais-B") {
			t.Errorf("%s : filtre Bureau sans le boîtier", c.nom)
		}
		f := exiger(t, c.nom+" : fiche", c.n.get(fiche), http.StatusOK).Corps
		for _, onglet := range []string{"", "/files", "/profiles", "/credentials", "/access"} {
			exiger(t, c.nom+" : site"+onglet, c.n.get(pageSite+onglet), http.StatusOK)
		}
		// Les comptes sont en français (langue par défaut d'un compte).
		if acc := c.n.get(pageSite + "/access").Corps; !strings.Contains(acc, "Tous les techniciens") {
			t.Errorf("%s : l'onglet Accès ne dit pas « tous les techniciens »", c.nom)
		}
		// Agir : connexions (renommer, déclarer une adresse SSH : droit
		// ssh.libre du groupe Technicien livré), console, dépôt d'un
		// fichier au site.
		if !strings.Contains(f, fiche+"/connections/console:console1/name") || !strings.Contains(f, fiche+"/connections/ssh\"") {
			t.Errorf("%s : ne peut pas agir sur le boîtier du Bureau", c.nom)
		}
		tm, _, err := c.n.ouvrirTerminal(a.Rep.BoitierID, "console1")
		if err != nil {
			t.Fatalf("%s : console : %v", c.nom, err)
		}
		tm.taper("\r")
		attendre(t, c.nom+" : invite dans la console", func() bool { return strings.Contains(tm.Sortie(), "SW") })
		tm.fermer()
		sessionClose(t, h.D, a.Rep.BoitierID)
		nomFichier := "notes-" + strings.Fields(c.nom)[0] + ".txt"
		exiger(t, c.nom+" : dépôt au Bureau", c.n.envoyer(pageSite+"/files", [][2]string{{"dossier", "results"}}, "fichier", nomFichier, []byte("n")), http.StatusSeeOther)
		// Identifiants : nom visible ; secret jamais pour un technicien,
		// écriture à l'admin.
		ids := exiger(t, c.nom+" : identifiants", c.n.get(pageSite+"/credentials"), http.StatusOK).Corps
		if !strings.Contains(ids, "Accès atelier") || strings.Contains(ids, "SECRET-ATELIER-42") {
			t.Errorf("%s : identifiants du Bureau", c.nom)
		}
		if c.tech {
			if r := c.n.get(fmt.Sprintf("%s/credentials/%d", pageSite, cid)); r.Code == http.StatusOK || strings.Contains(r.Corps, "SECRET-ATELIER-42") {
				t.Errorf("%s : fiche d'identifiant ouverte (%d)", c.nom, r.Code)
			}
			if r := c.n.post(pageSite+"/credentials/new", url.Values{"nom": {"Pirate"}, "mdp": {"x"}}); r.Code == http.StatusSeeOther {
				t.Errorf("%s : identifiant créé", c.nom)
			}
		}
	}
	var n int
	h.D.DB.QueryRow(`SELECT COUNT(*) FROM identifiants WHERE nom = 'Pirate'`).Scan(&n)
	if n != 0 {
		t.Error("identifiant créé par un technicien")
	}

	// Parti chez un client : Clinique Nord. Seuls l'admin et Marc le voient.
	exiger(t, "départ vers Clinique Nord", admin.post(fiche+"/site", url.Values{"site_id": {fmt.Sprint(nord)}}), http.StatusSeeOther)
	exiger(t, "Marc après le départ", marc.get(fiche), http.StatusOK)
	for nom, n := range map[string]*navigateur{"Nina": nina, "Otto": otto} {
		exiger(t, nom+" après le départ", n.get(fiche), http.StatusNotFound)
		if l := n.get("/devices?f=bureau").Corps; strings.Contains(l, "Relais-B") {
			t.Errorf("%s : boîtier parti encore au filtre Bureau", nom)
		}
	}
}
