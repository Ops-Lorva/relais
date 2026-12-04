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

// TestLancerPourCoffre (décision du 04/12) : une relecture ou une
// suppression demandée par un humain autorisé, vers une connexion
// déclarée, emporte l'identifiant du coffre que prendrait la relecture
// automatique (IdentifiantPour) ; vers une connexion seulement découverte,
// aucun. L'identifiant est journalisé au nom du demandeur ; sa valeur
// n'est ni en base, ni au journal, ni sur la page de l'exécution.
func TestLancerPourCoffre(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	ctx := context.Background()
	if _, err := b.d.DB.Exec(`INSERT INTO candidats (site_id, boitier_id, adresse, source) VALUES (1, 1, '203.0.113.10', 'scan')`); err != nil {
		t.Fatal(err)
	}

	// Utilisateur non autorisé : refus, coffre fermé.
	if _, err := LancerPour(ctx, b.d, marc, 1, scriptSauvegard, nil, "console:console1"); !errors.Is(err, ErrRefuse) {
		t.Fatalf("Marc : %v", err)
	}
	if j := b.journal("journal.credential_used"); len(j) != 0 {
		t.Fatalf("coffre ouvert pour un refus : %q", j)
	}

	// Connexion déclarée : l'identifiant part.
	id, err := LancerPour(ctx, b.d, lea, 1, scriptSauvegard, nil, "console:console1")
	if err != nil {
		t.Fatal(err)
	}
	l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer)
	if len(l) != 1 || l[0].ID != id || l[0].UtilisateurID != lea.ID ||
		l[0].Secrets["RELAIS_ACCES_USER"] != "admin-global" || l[0].Secrets["RELAIS_ACCES_PASS"] != "MotDePasseDuCoffre" {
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

	// Connexion non déclarée (hôte du scan) : rien ne part.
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
	if corps := obtenir(b.hub(lea), "/executions/"+id).Body.String(); strings.Contains(corps, "MotDePasseDuCoffre") || !strings.Contains(corps, "admin-global") {
		t.Errorf("page de l'exécution : secret affiché ou identifiant absent")
	}
}
