package executions

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestIdentifiantPourSansGlobal (red team J6) : un appareil branché sur
// un port console ne récolte jamais l'identifiant global. La relecture
// automatique, « Relire » et « Supprimer » (IdentifiantPour) ne prennent
// que les portées port, boîtier, site ; le dernier identifiant utilisé
// sur la connexion n'est pas repris s'il est global ; sans identifiant
// de ces portées, aucun.
func TestIdentifiantPourSansGlobal(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	ctx := context.Background()
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	if id, err := IdentifiantPour(ctx, b.d, 1, scriptSauvegard, "console:console1"); err != nil || id != 0 {
		t.Fatalf("global seul : %d %v", id, err)
	}
	// Le global, choisi par un humain sur cette connexion, n'est pas repris.
	if _, err := b.d.DB.Exec(`INSERT INTO executions (id, boitier_id, site_id, slug, version, origine, connexion, identifiant_id, etat, debut)
		VALUES ('h-0000000000000001', 1, 1, 'sauvegarde', '2.0.0', 'hub', 'console:console1', ?, 'ok', 1)`, g); err != nil {
		t.Fatal(err)
	}
	if id, err := IdentifiantPour(ctx, b.d, 1, scriptSauvegard, "console:console1"); err != nil || id != 0 {
		t.Fatalf("dernier utilisé global : %d %v", id, err)
	}
	nord := b.identifiant("nord", "site", 1, nil, nil, "nord", "MotDePasseNord")
	if id, err := IdentifiantPour(ctx, b.d, 1, scriptSauvegard, "console:console1"); err != nil || id != nord {
		t.Fatalf("site attendu (%d) : %d %v", nord, id, err)
	}

	// Relecture automatique ou demandée : jamais le global.
	b2 := nouveauBanc(t)
	b2.publierTous(scriptSauvegard)
	b2.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	if _, err := LancerPour(ctx, b2.d, lea, 1, scriptSauvegard, nil, "console:console1"); err != nil {
		t.Fatal(err)
	}
	l := envois[agentproto.ExecutionLancer](b2, agentproto.TExecutionLancer)
	if len(l) != 1 || len(l[0].Secrets) != 0 {
		t.Fatalf("relecture demandée : %+v", l)
	}
	if j := b2.journal("journal.credential_used"); len(j) != 0 {
		t.Fatalf("coffre ouvert : %q", j)
	}
}

// TestLancerSystemeRefuseGlobal (red team J6) : une relecture
// automatique (DeclencheurSysteme) n'emporte jamais un identifiant global,
// même si on le lui passe. Depuis la 0.7, une opération préparée non plus
// (identifiants.SecretsPour refuse tout global : TestSecretsSysteme).
func TestLancerSystemeRefuseGlobal(t *testing.T) {
	b := nouveauBanc(t)
	b.publierTous(scriptSauvegard)
	ctx := context.Background()
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	if _, err := LancerSysteme(ctx, b.d, 1, scriptSauvegard, nil, g, "console:console1", DeclencheurSysteme); !errors.Is(err, ErrIdentifiant) {
		t.Fatalf("global en relecture automatique : %v", err)
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 || len(b.journal("journal.credential_used")) != 0 {
		t.Fatalf("global parti : %+v", l)
	}
}

// TestFormulaireSansGlobal (red team J6, refonte 0.7) : dans le
// formulaire de lancement, un global, archivé ou non, n'est jamais
// proposé ; posté quand même, il est refusé et ne part pas. L'identifiant
// du site est proposé par défaut.
func TestFormulaireSansGlobal(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	archive := b.identifiant("ancien-global", "global", nil, nil, nil, "ancien-global", "MotDePasseDuCoffre")
	if _, err := b.d.DB.Exec(`UPDATE identifiants SET archive_le = 1 WHERE id = ?`, archive); err != nil {
		t.Fatal(err)
	}
	corps := obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String()
	if strings.Contains(corps, "admin-global") || strings.Contains(corps, "ancien-global") {
		t.Fatalf("global proposé :\n%s", corps)
	}
	for _, id := range []int64{g, archive} {
		if w := poster(b.hub(lea), "/devices/1/scripts/11", url.Values{"acces": {fmt.Sprint(id)}, "_connexion": {"console:console1"}}); w.Code != 422 {
			t.Errorf("global %d posté : %d", id, w.Code)
		}
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 || len(b.journal("journal.credential_used")) != 0 {
		t.Fatalf("global parti : %+v", l)
	}
	nord := b.identifiant("nord", "site", 1, nil, nil, "nord", "MotDePasseNord")
	corps = obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String()
	if !strings.Contains(corps, fmt.Sprintf(`<option value="%d" selected>nord</option>`, nord)) {
		t.Errorf("identifiant de site non proposé par défaut")
	}
}
