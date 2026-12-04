package executions

import (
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
