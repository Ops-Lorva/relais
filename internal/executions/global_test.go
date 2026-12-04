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

// TestLancerSystemeRefuseGlobal (red team J6) : une relecture automatique
// (DeclencheurSysteme) n'emporte jamais un identifiant global, même si on
// le lui passe ; une opération préparée (DeclencheurClient) emporte celui
// qu'un humain a choisi à la préparation, global compris.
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

// TestFormulaireGlobalNonPreselectionne (red team J6) : dans le formulaire
// de lancement, le global reste proposé mais n'est jamais la valeur par
// défaut ; un formulaire envoyé sans choix n'emporte pas le global. Le
// choisir explicitement, session élevée, le fait partir.
func TestFormulaireGlobalNonPreselectionne(t *testing.T) {
	b := nouveauBanc(t)
	g := b.identifiant("admin-global", "global", nil, nil, nil, "admin-global", "MotDePasseDuCoffre")
	corps := obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String()
	if !strings.Contains(corps, fmt.Sprintf(`<option value="%d">admin-global</option>`, g)) {
		t.Fatalf("global absent ou présélectionné :\n%s", corps)
	}
	if !strings.Contains(corps, `<select name="acces"><option value="">—</option>`) {
		t.Errorf("pas de choix vide en tête de la liste des identifiants")
	}
	// Envoyé sans choix : le global ne part pas (identifiant requis : refus).
	if w := poster(b.hub(lea), "/devices/1/scripts/11", url.Values{"_connexion": {"console:console1"}}); w.Code != 422 {
		t.Errorf("sans choix : %d", w.Code)
	}
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 0 {
		t.Fatalf("global parti sans choix : %+v", l)
	}
	// Un identifiant de site, lui, est proposé par défaut.
	nord := b.identifiant("nord", "site", 1, nil, nil, "nord", "MotDePasseNord")
	corps = obtenir(b.hub(lea), "/devices/1/scripts/11").Body.String()
	if !strings.Contains(corps, fmt.Sprintf(`<option value="%d" selected>nord</option>`, nord)) {
		t.Errorf("identifiant de site non proposé par défaut")
	}
	// Choisi explicitement, session élevée : le global part.
	b.lancer(lea, 1, scriptSauvegard, url.Values{"acces": {fmt.Sprint(g)}, "_connexion": {"console:console1"}})
	if l := envois[agentproto.ExecutionLancer](b, agentproto.TExecutionLancer); len(l) != 1 || l[0].Secrets["RELAIS_ACCES_PASS"] != "MotDePasseDuCoffre" {
		t.Fatalf("global choisi : %+v", l)
	}
}
