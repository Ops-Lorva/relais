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

// TestDepotType: a typed drop (relais_deposer --type) stays attached to
// the execution and also becomes a file in the site's Configurations
// folder, named after the hostname; an unknown type is refused; without a
// type, no configuration.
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
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM depots p JOIN fichiers f ON f.id = p.fichier_id JOIN dossiers o ON o.id = f.dossier_id
		WHERE p.execution_id = ? AND p.nom = 'running.txt' AND f.nom LIKE 'sw-coeur\_%.cfg' ESCAPE '\'
			AND o.nom = 'Configurations' AND o.site_id = 1 AND o.sensible = 1`, id).Scan(&configs)
	if depots != 2 || configs != 1 {
		t.Fatalf("%d dépôt(s), %d configuration(s) ; 2 et 1 attendus", depots, configs)
	}
}

// TestDepotConfigHorsBibliotheque (red team J6, high): a running or
// startup typed drop is never filed at the requested destination, where
// it would be downloaded in clear without elevation; it only goes into
// the site's sensitive Configurations folder (download under elevation).
// An "autre" drop is filed as before. Holds for a hub execution as for a
// local execution dropped before its execution.locale.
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
		var sensible, erreur any
		if err := b.d.DB.QueryRow(`SELECT o.sensible, p.erreur_rangement FROM depots p JOIN fichiers f ON f.id = p.fichier_id
			JOIN dossiers o ON o.id = f.dossier_id WHERE p.nom = ?`, nom).Scan(&sensible, &erreur); err != nil {
			t.Fatalf("%s : %v", nom, err)
		}
		if sensible != int64(1) || erreur != nil {
			t.Errorf("%s : dossier sensible %v, erreur %v", nom, sensible, erreur)
		}
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id
		WHERE f.nom LIKE '%.cfg' AND f.nom <> 'autre.cfg' AND o.sensible = 0`).Scan(&n)
	if n != 0 {
		t.Errorf("%d configuration(s) hors d'un dossier sensible", n)
	}
	var autre any
	b.d.DB.QueryRow(`SELECT fichier_id FROM depots WHERE nom = 'autre.cfg'`).Scan(&autre)
	if autre == nil {
		t.Error("dépôt « autre » non rangé")
	}
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM fichiers f JOIN dossiers o ON o.id = f.dossier_id
		WHERE o.nom = 'Configurations' AND o.sensible = 1 AND f.nom LIKE 'sw-coeur\_%' ESCAPE '\'`).Scan(&n)
	if n != 4 { // running, startup, autre and the local execution's running
		t.Errorf("%d configuration(s) rangée(s), 4 attendues", n)
	}
}

// TestDepotTypeEleve (red team J6, high): downloading a running or
// startup drop from an execution's tracking is downloading the
// configuration in clear: under elevation, admin or technician of the
// execution's site, with a configs.audit.secrets_downloaded line; seeing
// the execution and being elevated is not enough. An "autre" drop does
// not change.
func TestDepotTypeEleve(t *testing.T) {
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

	// Léa, technician of the site, elevated: in clear, logged as
	// "Télécharger en clair".
	if w := obtenir(b.hub(lea), chemin(running)); w.Code != http.StatusOK || w.Body.String() != string(config) {
		t.Fatalf("Léa : %d", w.Code)
	}
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 1 || j[0] != id+" running.txt (running)" {
		t.Fatalf("journal %q", j)
	}

	// The box leaves the site: Marc (site 2) sees the execution, not site 1's
	// configuration.
	b.d.DB.Exec(`UPDATE boitiers SET site_id = 2 WHERE id = 1`)
	for _, depot := range []int64{running, startup} {
		if w := obtenir(b.hub(marc), chemin(depot)); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "MotDePasseEnClair") {
			t.Errorf("Marc, dépôt %d : %d", depot, w.Code)
		}
	}
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 1 {
		t.Fatalf("journal d'un refus : %q", j)
	}
	// An "autre" drop: unchanged (see the execution, elevation).
	if w := obtenir(b.hub(marc), chemin(autre)); w.Code != http.StatusOK {
		t.Errorf("Marc, dépôt autre : %d", w.Code)
	}
	if j := b.journal("executions.audit.file_downloaded"); len(j) != 1 || !strings.HasSuffix(j[0], " notes.txt") {
		t.Errorf("journal du dépôt autre : %q", j)
	}
	// Box without a site: technician refused, its executions are the
	// admin's only (404, as an invisible execution).
	b.d.DB.Exec(`UPDATE boitiers SET site_id = NULL WHERE id = 1`)
	if w := obtenir(b.hub(marc), chemin(startup)); w.Code != http.StatusNotFound {
		t.Errorf("Marc, boîtier sans site : %d", w.Code)
	}
	// The admin: in clear, logged.
	if w := obtenir(b.hub(bruno), chemin(startup)); w.Code != http.StatusOK {
		t.Fatalf("admin : %d", w.Code)
	}
	if j := b.journal("configs.audit.secrets_downloaded"); len(j) != 2 || !strings.HasSuffix(j[1], "(startup)") {
		t.Fatalf("journal de l'admin : %q", j)
	}
	// Without elevation: refusal before anything.
	if w := obtenir(b.hubSession(b.session(bruno.ID, "totp")), chemin(running)); w.Code == http.StatusOK {
		t.Fatal("sans élévation")
	}
}
