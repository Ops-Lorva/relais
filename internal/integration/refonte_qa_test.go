package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/acces"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/groupes"
)

// Q1 (QA of the substance of the 0.7 redesign).

const (
	configSensibleQA = "hostname sw-qa\nsnmp-server community COMMUNAUTE-QA-SECRETE RO\nend\n"
	manifesteFichier = "nom: Pousser un fichier QA\nversion: 1.0.0\npublic: technicien\n" +
		"parametres:\n  - id: image\n    type: fichier\n    libelle: Fichier\n    requis: true\n" +
		"etapes:\n  - Fichier\nduree_max: 2m\nexecutable: run.sh\n"
	runFichier = "#!/bin/sh\nexec 3>&1\necho \"@etape 1 ok\" >&3\n"
)

// TestQAFichierSensibleEnParametre: does a file from a sensitive folder
// (site configuration) passed as the "fichier" parameter of a script that
// does not touch a device (hence without elevation required at launch) go
// to the box, without the elevation its download and its "Envoyer vers…"
// require? The test observes: it fails if the hub does not check the
// sensitivity (the defect it documents).
func TestQAFichierSensibleEnParametre(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	lea := creerTechnicien(t, h, admin, "Lea", site)
	exiger(t, "clé créée", admin.post("/settings/signing/create", url.Values{"elevation": {admin.elever()}}), http.StatusSeeOther)
	b := lancerBoitierJ5(t, h, codeAppairage(t, admin, "Relais-QA", site))
	id := b.id

	script := importerSource(t, admin, "fichier-qa", manifesteFichier, runFichier)
	exiger(t, "publication", admin.post(fmt.Sprintf("/scripts/%d/publications/new", script),
		url.Values{"cible": {"tous"}, "elevation": {admin.elever()}}), http.StatusSeeOther)
	attendre(t, "script reçu par le boîtier", func() bool { return len(b.moteur.Lister(true)) == 1 })

	ctx := context.Background()
	dossier, err := bibliotheque.DossierSensibleDuSite(ctx, h.D, site, bibliotheque.DossierConfigurations)
	if err != nil {
		t.Fatal(err)
	}
	fichier, err := bibliotheque.AjouterFichier(ctx, h.D, dossier, "sw-qa_2026-12-05_0100.cfg", strings.NewReader(configSensibleQA), 0)
	if err != nil {
		t.Fatal(err)
	}

	// Reference: the direct download requires elevation.
	if r := lea.get(fmt.Sprintf("/library/files/%d/download", fichier)); r.Code != http.StatusForbidden {
		t.Fatalf("témoin : téléchargement sans élévation : %d", r.Code)
	}
	// The "Envoyer vers…" of a sensitive file also requires elevation.
	envoi := lea.post(fmt.Sprintf("/library/files/%d/send", fichier), url.Values{"device": {strconv.FormatInt(id, 10)}})
	t.Logf("« Envoyer vers… » sans élévation : %d", envoi.Code)
	if envoi.Code != http.StatusForbidden {
		t.Errorf("« Envoyer vers… » : %d, 403 attendu", envoi.Code)
	}

	// The script receives the same file as a parameter, without elevation.
	avant := compter(t, h, `SELECT COUNT(*) FROM transferts WHERE fichier_id = ?`, fichier)
	r := lea.post(fmt.Sprintf("/devices/%d/scripts/%d", id, script), url.Values{"image": {strconv.FormatInt(fichier, 10)}})
	t.Logf("lancement du script avec le fichier sensible, sans élévation : %d %s", r.Code, r.Location)
	apres := compter(t, h, `SELECT COUNT(*) FROM transferts WHERE fichier_id = ?`, fichier)
	t.Logf("transferts du fichier sensible vers le boîtier : %d → %d ; lancement : %d", avant, apres, r.Code)
	if apres > avant {
		t.Errorf("DÉFAUT : le fichier sensible %d part vers le boîtier %d par un paramètre de script, sans élévation, sans contrôle de sensibilité (code %d)", fichier, id, r.Code)
	}
}

// TestQADeplacerHorsDossierSensible: moving a file out of a sensitive
// folder makes its download free (without elevation).
func TestQADeplacerHorsDossierSensible(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	ctx := context.Background()
	dossier, err := bibliotheque.DossierSensibleDuSite(ctx, h.D, site, bibliotheque.DossierConfigurations)
	if err != nil {
		t.Fatal(err)
	}
	fichier, err := bibliotheque.AjouterFichier(ctx, h.D, dossier, "sw-qa_2026-12-05_0100.cfg", strings.NewReader(configSensibleQA), 0)
	if err != nil {
		t.Fatal(err)
	}
	exiger(t, "dossier libre", admin.post("/library/folders", url.Values{"nom": {"Divers"}}), http.StatusSeeOther)
	var libre int64
	if err := h.D.DB.QueryRow(`SELECT id FROM dossiers WHERE nom = 'Divers'`).Scan(&libre); err != nil {
		t.Fatal(err)
	}
	dl := fmt.Sprintf("/library/files/%d/download", fichier)
	if r := admin.get(dl); r.Code != http.StatusForbidden {
		t.Fatalf("témoin : %d", r.Code)
	}
	// Move by the admin, without elevation.
	d := fmt.Sprintf("/library/files/%d/move", fichier)
	r := admin.post(d, url.Values{"dossier": {strconv.FormatInt(libre, 10)}})
	t.Logf("déplacement hors du dossier sensible sans élévation : %d", r.Code)
	if r.Code == http.StatusForbidden {
		return // fixed: elevation is required
	}
	if g := admin.get(dl); g.Code == http.StatusOK && strings.Contains(g.Corps, "COMMUNAUTE-QA-SECRETE") {
		t.Errorf("DÉFAUT : déplacement (%d) puis téléchargement sans élévation (%d) : la protection sensible tombe", r.Code, g.Code)
	}
}

// TestQAAccesParGroupe: a technician without a direct right sees a box
// through a site group (same access as a direct right), opens a real
// console on it; removing the group from the account closes the open
// console and closes the sheet (404), without waiting.
func TestQAAccesParGroupe(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.couper)
	ctxAcces, arreterAcces := context.WithCancel(context.Background())
	t.Cleanup(arreterAcces)
	acces.Demarrer(ctxAcces, h.D) // like cmd/relais-hub: closes what the rights removal removes
	admin := installer(t, h)
	site := creerSite(t, admin, "Clinique Nord")
	autre := creerSite(t, admin, "Cabinet Est")
	marc := creerTechnicien(t, h, admin, "Marc") // no direct site
	a := appairerBoitier(t, h, admin, "Relais-QA", site)
	fiche := fmt.Sprintf("/devices/%d", a.Rep.BoitierID)
	exiger(t, "fiche sans droit", marc.get(fiche), http.StatusNotFound)
	if _, _, err := marc.ouvrirTerminal(a.Rep.BoitierID, "console1"); err == nil {
		t.Fatal("console ouverte sans aucun droit")
	}

	var marcID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE email = 'marc@exemple.test'`).Scan(&marcID); err != nil {
		t.Fatal(err)
	}
	bruno := &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	ctx := context.Background()
	g, err := groupes.Creer(ctx, h.D, bruno, "Région")
	if err != nil {
		t.Fatal(err)
	}
	if err := groupes.AjouterSites(ctx, h.D, bruno, g, []int64{site, autre}); err != nil {
		t.Fatal(err)
	}
	if err := groupes.Accorder(ctx, h.D, bruno, marcID, g); err != nil {
		t.Fatal(err)
	}
	exiger(t, "fiche par groupe", marc.get(fiche), http.StatusOK)
	exiger(t, "site par groupe", marc.get(fmt.Sprintf("/sites/%d", site)), http.StatusOK)
	tm, _, err := marc.ouvrirTerminal(a.Rep.BoitierID, "console1")
	if err != nil {
		t.Fatalf("console par groupe : %v", err)
	}
	tm.taper("\r")
	attendre(t, "invite dans la console", func() bool { return strings.Contains(tm.Sortie(), "SW") })

	if err := groupes.RetirerAccord(ctx, h.D, bruno, marcID, g); err != nil {
		t.Fatal(err)
	}
	attendre(t, "console fermée par le retrait du groupe", func() bool {
		tm.mu.Lock()
		defer tm.mu.Unlock()
		return tm.fin
	})
	exiger(t, "fiche après retrait", marc.get(fiche), http.StatusNotFound)
	if _, _, err := marc.ouvrirTerminal(a.Rep.BoitierID, "console1"); err == nil {
		t.Error("console rouverte après retrait du groupe")
	}
}
