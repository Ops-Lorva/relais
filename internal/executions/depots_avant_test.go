package executions

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestDepotAvantLocale: the file of a local execution dropped before its
// execution.locale is kept without being filed; it is filed on the
// execution's arrival, in the name of whoever launched it, or of the hub
// for a technician of the box.
func TestDepotAvantLocale(t *testing.T) {
	b := nouveauBanc(t)
	h := HandlerDepots(b.d)
	rapport := []byte("# Rapport\n")
	for _, exec := range []string{"l-00000000000a", "l-00000000000b"} {
		if w := deposer(h, "jeton-1", exec, exec+".md", "site", rapport, somme(rapport)); w.Code != 201 {
			t.Fatalf("%s : %d %s", exec, w.Code, w.Body)
		}
	}
	var range_, refus int
	b.d.DB.QueryRow(`SELECT COUNT(fichier_id), COUNT(erreur_rangement) FROM depots`).Scan(&range_, &refus)
	if range_ != 0 || refus != 0 {
		t.Fatalf("rangé avant l'exécution : %d rangé(s), %d refus", range_, refus)
	}
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-00000000000a", Slug: "diagnostic", Version: "1.0.0",
		UtilisateurID: lea.ID, Origine: agentproto.OrigineWeb, Destination: "site"})
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-00000000000b", Slug: "diagnostic", Version: "1.0.0",
		Technicien: "tech-boitier", Origine: agentproto.OrigineSSH, Destination: "site"})
	for exec, par := range map[string]any{"l-00000000000a": lea.ID, "l-00000000000b": nil} {
		var site, ajoutePar any
		var erreur string
		if err := b.d.DB.QueryRow(`SELECT d.site_id, f.ajoute_par, IFNULL(p.erreur_rangement, '') FROM depots p
			JOIN fichiers f ON f.id = p.fichier_id JOIN dossiers d ON d.id = f.dossier_id WHERE p.execution_id = ?`, exec).Scan(&site, &ajoutePar, &erreur); err != nil {
			t.Fatalf("%s : non rangé (%v)", exec, err)
		}
		if site != int64(1) || ajoutePar != par || erreur != "" {
			t.Errorf("%s : site %v, ajouté par %v, erreur %q", exec, site, ajoutePar, erreur)
		}
	}
}
