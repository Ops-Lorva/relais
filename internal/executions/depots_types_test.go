package executions

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestDepotType : un dépôt typé (relais_deposer --type) reste attaché à
// l'exécution et devient en plus une version de configuration de
// l'équipement joint ; un type inconnu est refusé ; sans type, aucune
// configuration.
func TestDepotType(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.d.DB.Exec(`UPDATE executions SET connexion = 'ssh:192.0.2.2' WHERE id = ?`, id)
	config := []byte("hostname sw-coeur\nenable secret 9 $9$abc\n")
	typé := func(nom, typ string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots", strings.NewReader(string(config)))
		r.Header.Set("Authorization", "Bearer jeton-1")
		r.Header.Set(agentproto.EnteteExecution, id)
		r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
		r.Header.Set(agentproto.EnteteSHA256, somme(config))
		r.Header.Set(agentproto.EnteteTypeDepot, typ)
		return servir(h, r)
	}
	if w := typé("bizarre.txt", "brouillon"); w.Code != http.StatusBadRequest {
		t.Fatalf("type inconnu : %d", w.Code)
	}
	if w := typé("running.txt", agentproto.TypeDepotRunning); w.Code != http.StatusCreated {
		t.Fatalf("dépôt typé : %d %s", w.Code, w.Body.String())
	}
	if w := deposer(h, "jeton-1", id, "rapport.md", "", config, somme(config)); w.Code != http.StatusCreated {
		t.Fatalf("dépôt sans type : %d", w.Code)
	}
	var depots, configs int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM depots WHERE execution_id = ?`, id).Scan(&depots)
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM configs c JOIN equipements e ON e.id = c.equipement_id
		WHERE e.serie = 'FOC1' AND c.type = 'running' AND c.execution_id = ? AND c.origine = 'script'`, id).Scan(&configs)
	if depots != 2 || configs != 1 {
		t.Fatalf("%d dépôt(s), %d configuration(s) ; 2 et 1 attendus", depots, configs)
	}
}

// TestDepotConfigHorsBibliotheque (red team J6, élevé) : un dépôt typé
// running ou startup n'est jamais rangé dans la bibliothèque, où il se
// téléchargerait en clair sans élévation ; il ne vit que dans configs
// (masqué, clair sous élévation). Un dépôt « autre » est rangé comme
// avant. Vaut pour une exécution du hub comme pour une exécution locale
// déposée avant son execution.locale.
func TestDepotConfigHorsBibliotheque(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.d.DB.Exec(`UPDATE executions SET connexion = 'ssh:192.0.2.2' WHERE id = ?`, id)
	config := []byte("hostname sw-coeur\nenable secret 9 $9$abc\n")
	typé := func(exec, nom, typ string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots", strings.NewReader(string(config)))
		r.Header.Set("Authorization", "Bearer jeton-1")
		r.Header.Set(agentproto.EnteteExecution, exec)
		r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
		r.Header.Set(agentproto.EnteteDestination, "site")
		r.Header.Set(agentproto.EnteteSHA256, somme(config))
		r.Header.Set(agentproto.EnteteTypeDepot, typ)
		if w := servir(h, r); w.Code != http.StatusCreated {
			t.Fatalf("%s : %d %s", nom, w.Code, w.Body.String())
		}
	}
	typé(id, "running.cfg", agentproto.TypeDepotRunning)
	typé(id, "startup.cfg", agentproto.TypeDepotStartup)
	typé(id, "autre.cfg", agentproto.TypeDepotAutre)
	typé("l-00000000000c", "running-local.cfg", agentproto.TypeDepotRunning)
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-00000000000c", Slug: "diagnostic", Version: "1.0.0",
		UtilisateurID: lea.ID, Origine: agentproto.OrigineWeb, Destination: "site"})

	for _, nom := range []string{"running.cfg", "startup.cfg", "running-local.cfg"} {
		var fichier, erreur any
		if err := b.d.DB.QueryRow(`SELECT fichier_id, erreur_rangement FROM depots WHERE nom = ?`, nom).Scan(&fichier, &erreur); err != nil {
			t.Fatal(err)
		}
		if fichier != nil || erreur != nil {
			t.Errorf("%s rangé dans la bibliothèque : fichier %v, erreur %v", nom, fichier, erreur)
		}
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM fichiers WHERE nom IN ('running.cfg', 'startup.cfg', 'running-local.cfg')`).Scan(&n)
	if n != 0 {
		t.Errorf("%d configuration(s) en clair dans la bibliothèque", n)
	}
	var autre any
	b.d.DB.QueryRow(`SELECT fichier_id FROM depots WHERE nom = 'autre.cfg'`).Scan(&autre)
	if autre == nil {
		t.Error("dépôt « autre » non rangé")
	}
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM configs WHERE execution_id = ? AND type IN ('running', 'startup')`, id).Scan(&n)
	if n != 2 {
		t.Errorf("%d version(s) de configuration, 2 attendues", n)
	}
}

// TestDepotConfigClairDroitEtJournal (red team J6, élevé) : télécharger
// depuis le suivi d'une exécution un dépôt running ou startup, c'est
// télécharger la configuration en clair : même droit (admin, ou
// technicien du site de la configuration) et même entrée de journal
// (configs.audit.secrets_downloaded) que « Télécharger en clair » ; voir
// l'exécution et être élevé ne suffit pas. Un dépôt « autre » ne change
// pas.
func TestDepotConfigClairDroitEtJournal(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.d.DB.Exec(`UPDATE executions SET connexion = 'ssh:192.0.2.2' WHERE id = ?`, id)
	config := []byte("hostname sw-coeur\nenable secret 0 MotDePasseEnClair\n")
	typé := func(nom, typ string) int64 {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots", strings.NewReader(string(config)))
		r.Header.Set("Authorization", "Bearer jeton-1")
		r.Header.Set(agentproto.EnteteExecution, id)
		r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
		r.Header.Set(agentproto.EnteteSHA256, somme(config))
		r.Header.Set(agentproto.EnteteTypeDepot, typ)
		if w := servir(h, r); w.Code != http.StatusCreated {
			t.Fatalf("dépôt %s : %d", nom, w.Code)
		}
		var depot int64
		b.d.DB.QueryRow(`SELECT id FROM depots WHERE execution_id = ? AND nom = ?`, id, nom).Scan(&depot)
		return depot
	}
	running, startup, autre := typé("running.txt", agentproto.TypeDepotRunning), typé("startup.txt", agentproto.TypeDepotStartup),
		typé("notes.txt", agentproto.TypeDepotAutre)
	chemin := func(depot int64) string { return fmt.Sprintf("/executions/%s/files/%d", id, depot) }

	// Léa, technicienne du site, élevée : en clair, journalisé comme
	// « Télécharger en clair ».
	if w := obtenir(b.hub(lea), chemin(running)); w.Code != http.StatusOK || w.Body.String() != string(config) {
		t.Fatalf("Léa : %d", w.Code)
	}
	var version int64
	b.d.DB.QueryRow(`SELECT id FROM configs WHERE execution_id = ? AND type = 'running'`, id).Scan(&version)
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 1 || j[0] != fmt.Sprintf("sw-coeur FOC1 version %d (running)", version) {
		t.Fatalf("journal %q (version %d)", j, version)
	}

	// Le boîtier quitte le site : Marc (site 2) voit l'exécution, pas la
	// configuration du site 1.
	b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`)
	for _, depot := range []int64{running, startup} {
		if w := obtenir(b.hub(marc), chemin(depot)); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "MotDePasseEnClair") {
			t.Errorf("Marc, dépôt %d : %d", depot, w.Code)
		}
	}
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 1 {
		t.Fatalf("journal d'un refus : %q", j)
	}
	// Un dépôt « autre » : inchangé (voir l'exécution, élévation).
	if w := obtenir(b.hub(marc), chemin(autre)); w.Code != http.StatusOK {
		t.Errorf("Marc, dépôt autre : %d", w.Code)
	}
	if j := b.journal("executions.audit.file_downloaded"); len(j) != 1 || !strings.HasSuffix(j[0], " notes.txt") {
		t.Errorf("journal du dépôt autre : %q", j)
	}
	// Boîtier sans site : technicien refusé, comme une version sans site.
	b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`)
	if w := obtenir(b.hub(marc), chemin(startup)); w.Code != http.StatusForbidden {
		t.Errorf("Marc, boîtier sans site : %d", w.Code)
	}
	// L'admin : en clair, journalisé.
	if w := obtenir(b.hub(bruno), chemin(startup)); w.Code != http.StatusOK {
		t.Fatalf("admin : %d", w.Code)
	}
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 2 || !strings.HasSuffix(j[1], "(startup)") {
		t.Fatalf("journal de l'admin : %q", j)
	}
	// Sans élévation : refus avant tout.
	if w := obtenir(b.hubSession(b.session(bruno.ID, "totp")), chemin(running)); w.Code == http.StatusOK {
		t.Fatal("sans élévation")
	}
}
