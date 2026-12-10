package operations_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/operations"
)

// agentAvantJalon6 announces a 0.5.0 agent on the box: it serves the
// scripts but ignores the operation message.
func (b *banc) agentAvantJalon6(boitierID int64) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.0' WHERE id = ?`, boitierID); err != nil {
		b.t.Fatal(err)
	}
}

// TestPreparerRefuseUnAgentAvantLeJalon6 (QA 0.6.0): a 0.5.x agent
// ignores the operation message; the hub refuses to prepare, without
// recording or sending anything, instead of showing the operation "Sur le
// boîtier" until its deadline.
func TestPreparerRefuseUnAgentAvantLeJalon6(t *testing.T) {
	b := nouveauBanc(t)
	b.agentAvantJalon6(1)
	if _, err := operations.Preparer(context.Background(), b.d, lea, b.demande()); !errors.Is(err, operations.ErrAgentAncien) {
		t.Fatalf("préparation pour un agent 0.5.0 : %v", err)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&n)
	if n != 0 || len(envois[agentproto.Operation](b, 1, agentproto.TOperation)) != 0 {
		t.Fatalf("%d opération(s) inscrite(s) ou envoyée(s)", n)
	}
}

// TestPagePreparerAgentAvantLeJalon6: 409 refusal, message "à mettre à
// jour en 0.6.0".
func TestPagePreparerAgentAvantLeJalon6(t *testing.T) {
	b := nouveauBanc(t)
	b.agentAvantJalon6(1)
	v := url.Values{"device": {"1"}, "connection": {"console:console1"}, "script": {fmt.Sprint(scriptMaj)},
		"file": {fmt.Sprint(imageE11)}, "credential": {fmt.Sprint(b.acces)}, "days": {"3"}}
	w := b.posterSession("/operations", v, 1, "passkey")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "0.6.0") {
		t.Fatalf("préparation %d : %s", w.Code, w.Body.String())
	}
}

// TestEnvoiAgentAvantLeJalon6: an operation prepared with the box
// offline, which comes back with a 0.5.0 agent, is closed as a final
// refusal at connection (operation.echec); nothing is sent to it, it does
// not wait for its deadline.
func TestEnvoiAgentAvantLeJalon6(t *testing.T) {
	b := nouveauBanc(t)
	b.fa.Deconnecter(1)
	id := b.preparer(lea, b.demande())
	b.agentAvantJalon6(1)
	b.fa.Connecter(1)
	if ops := envois[agentproto.Operation](b, 1, agentproto.TOperation); len(ops) != 0 {
		t.Fatalf("operation envoyée à un agent 0.5.0 : %+v", ops)
	}
	if _, terminee, _, _, _, resultat := b.colonnes(id); terminee == 0 || resultat != operations.ResultatRefus {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	if e, vu := b.attendre(evenements.OperationEchec); !vu || e.Detail["operation"] != fmt.Sprint(id) {
		t.Fatalf("operation.echec %+v (%v)", e, vu)
	}
}
