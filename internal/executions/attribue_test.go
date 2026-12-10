package executions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// TestLancerPour: a role script launched at a user's request (reread,
// deletion on the device) is attributed to them: lance_par row without a
// system trigger, log in their name, user in execution.lancer. Only the
// admin and the technician of the box's site can; never a script without
// a role.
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

// TestLancerPourCoffre (decision of 04/12): a reread or a deletion
// requested by an authorised human, to a declared connection, carries the
// vault credential the automatic reread would take (IdentifiantPour); to
// a merely discovered connection, none. The credential is logged in the
// requester's name; its value is neither in the database, nor in the log,
// nor on the execution's page.
func TestLancerPourCoffre(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-nord", "site", 1, nil, nil, "admin-nord", "MotDePasseDuCoffre")
	ctx := context.Background()
	if _, err := b.d.DB.Exec(`INSERT INTO archive_candidats (site_id, boitier_id, adresse, source) VALUES (1, 1, '203.0.113.10', 'scan')`); err != nil {
		t.Fatal(err)
	}

	// Unauthorised user: refusal, vault closed.
	if _, err := LancerPour(ctx, b.d, marc, 1, scriptSauvegard, nil, "console:console1"); !errors.Is(err, ErrRefuse) {
		t.Fatalf("Marc : %v", err)
	}
	if j := b.journal("journal.credential_used"); len(j) != 0 {
		t.Fatalf("coffre ouvert pour un refus : %q", j)
	}

	// Declared connection: the credential goes.
	id, err := LancerPour(ctx, b.d, lea, 1, scriptSauvegard, nil, "console:console1")
	if err != nil {
		t.Fatal(err)
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].ID != id || l[0].UtilisateurID != lea.ID ||
		l[0].Secrets["RELAIS_ACCES_USER"] != "admin-nord" || l[0].Secrets["RELAIS_ACCES_PASS"] != "MotDePasseDuCoffre" {
		t.Fatalf("lancement %+v", l)
	}
	var identifiant sql.NullInt64
	if err := b.d.DB.QueryRow(`SELECT identifiant_id FROM executions WHERE id = ?`, id).Scan(&identifiant); err != nil || identifiant.Int64 != g {
		t.Fatalf("identifiant %v %v", identifiant, err)
	}
	var acteurID sql.NullInt64
	if err := b.d.DB.QueryRow(`SELECT acteur_id FROM journal WHERE action = 'journal.credential_used'`).Scan(&acteurID); err != nil || acteurID.Int64 != lea.ID {
		t.Fatalf("journal de l'identifiant au nom de %v (%v)", acteurID, err)
	}
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: 0})

	// Undeclared connection (scan host): nothing goes.
	id2, err := LancerPour(ctx, b.d, lea, 1, scriptSauvegard, nil, "ssh:203.0.113.10")
	if err != nil {
		t.Fatal(err)
	}
	l = envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if x := l[len(l)-1]; x.ID != id2 || len(x.Secrets) != 0 {
		t.Fatalf("lancement non déclaré %+v", x)
	}
	if err := b.d.DB.QueryRow(`SELECT identifiant_id FROM executions WHERE id = ?`, id2).Scan(&identifiant); err != nil || identifiant.Valid {
		t.Fatalf("identifiant non déclaré %v %v", identifiant, err)
	}
	if j := b.journal("journal.credential_used"); len(j) != 1 {
		t.Fatalf("journal de l'identifiant %q", j)
	}

	for _, table := range []string{"executions", "journal"} {
		rows, err := b.d.DB.Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			v := make([]any, len(cols))
			p := make([]any, len(cols))
			for i := range v {
				p[i] = &v[i]
			}
			rows.Scan(p...)
			if ligne := fmt.Sprint(v...); strings.Contains(ligne, "MotDePasseDuCoffre") {
				t.Errorf("%s contient le secret : %s", table, ligne)
			}
		}
		rows.Close()
	}
	if corps := obtenir(b.hub(lea), "/executions/"+id).Body.String(); strings.Contains(corps, "MotDePasseDuCoffre") || !strings.Contains(corps, "admin-nord") {
		t.Errorf("page de l'exécution : secret affiché ou identifiant absent")
	}
}
