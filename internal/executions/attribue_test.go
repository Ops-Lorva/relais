package executions

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// TestLancerPour : un script de rôle lancé à la demande d'un utilisateur
// (relecture, suppression sur l'équipement) lui est attribué : ligne
// lance_par sans déclencheur système, journal à son nom, utilisateur dans
// execution.lancer. Seuls l'admin et le technicien du site du boîtier le
// peuvent ; jamais un script sans rôle.
func TestLancerPour(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard, scriptDiag)
	ctx := context.Background()
	id, err := LancerPour(ctx, b.d, lea, 1, scriptSauvegard, nil, "console:console1")
	if err != nil {
		t.Fatal(err)
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].ID != id || l[0].UtilisateurID != lea.ID || l[0].Origine != agentproto.OrigineHub || len(l[0].Secrets) != 0 {
		t.Fatalf("lancements %+v", l)
	}
	var lancePar sql.NullInt64
	var declencheur sql.NullString
	if err := b.d.DB.QueryRow(`SELECT lance_par, declencheur FROM executions WHERE id = ?`, id).Scan(&lancePar, &declencheur); err != nil {
		t.Fatal(err)
	}
	if lancePar.Int64 != lea.ID || declencheur.Valid {
		t.Fatalf("ligne : %v %v", lancePar, declencheur)
	}
	var acteur string
	var acteurID sql.NullInt64
	if err := b.d.DB.QueryRow(`SELECT acteur, acteur_id FROM journal WHERE action = 'executions.audit.started'`).Scan(&acteur, &acteurID); err != nil ||
		acteur != "Léa" || acteurID.Int64 != lea.ID {
		t.Fatalf("journal %q %v %v", acteur, acteurID, err)
	}

	for _, c := range []struct {
		nom     string
		u       *app.Utilisateur
		script  int64
		attendu error
	}{
		{"autre site", marc, scriptSauvegard, ErrRefuse},
		{"client", &app.Utilisateur{ID: 9, Nom: "Client", Role: "client", TousSites: true}, scriptSauvegard, ErrRefuse},
		{"lecture seule", &app.Utilisateur{ID: 9, Nom: "Lecteur", Role: "lecture", Sites: []int64{1}}, scriptSauvegard, ErrRefuse},
		{"sans utilisateur", nil, scriptSauvegard, ErrRefuse},
		{"script sans rôle", lea, scriptDiag, ErrDemande},
	} {
		t.Run(c.nom, func(t *testing.T) {
			if _, err := LancerPour(ctx, b.d, c.u, 1, c.script, nil, "console:console1"); !errors.Is(err, c.attendu) {
				t.Fatalf("erreur %v, %v attendue", err, c.attendu)
			}
		})
	}
	if _, err := LancerPour(ctx, b.d, bruno, 1, scriptSauvegard, nil, "console:console1"); err != nil {
		t.Fatalf("admin : %v", err)
	}
	if n := len(envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)); n != 2 {
		t.Fatalf("%d lancements, 2 attendus", n)
	}
}
