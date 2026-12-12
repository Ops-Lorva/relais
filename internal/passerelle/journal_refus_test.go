package passerelle

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/journal"
)

// lignesJournal returns "acteur|boîtier|détail" of the action's lines.
func lignesJournal(t *testing.T, h *hubTest, action string) []string {
	t.Helper()
	rows, err := h.d.DB.Query(`SELECT acteur, IFNULL(boitier_id, 0), detail FROM journal WHERE action = ? ORDER BY id`, action)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var acteur, detail string
		var boitier int64
		rows.Scan(&acteur, &boitier, &detail)
		l = append(l, strings.Join([]string{acteur, map[bool]string{true: "b", false: "-"}[boitier != 0], detail}, "|"))
	}
	return l
}

// TestJournalRefusJeton: an unknown or revoked token is written to the
// journal with the source address, at most once per address and minute.
func TestJournalRefusJeton(t *testing.T) {
	journal.OublierEchecs()
	t.Cleanup(journal.OublierEchecs)
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	h.composer(t, "jeton-inconnu")
	h.composer(t, "autre-jeton-inconnu")
	if l := lignesJournal(t, h, "gateway.audit.token_refused"); len(l) != 1 || l[0] != "|-|127.0.0.1" {
		t.Fatalf("jeton inconnu : %q", l)
	}
	journal.OublierEchecs()
	h.d.DB.Exec(`UPDATE boitiers SET revoque_le = 5 WHERE id = ?`, id)
	h.composer(t, jeton)
	if l := lignesJournal(t, h, "gateway.audit.token_refused"); len(l) != 2 || l[1] != "Relais-06|b|127.0.0.1" {
		t.Fatalf("boîtier révoqué : %q", l)
	}
}

// TestJournalConnexion: the connection line carries the version and the
// source address; a connection replaced by another with the same token
// is written.
func TestJournalConnexion(t *testing.T) {
	journal.OublierEchecs()
	t.Cleanup(journal.OublierEchecs)
	h := hubAgents(t)
	_, jeton := h.boitier(t, "Relais-06")
	premier := h.connecter(t, jeton)
	premier.saluer()
	// The line is written once the welcome is sent: wait for it.
	sousPeu(t, "connexion journalisée", func() bool {
		l := lignesJournal(t, h, "gateway.audit.connected")
		return len(l) == 1 && l[0] == "Relais-06|b|0.1.0 · 127.0.0.1"
	})
	second := h.connecter(t, jeton)
	second.saluer()
	sousPeu(t, "remplacement journalisé", func() bool {
		l := lignesJournal(t, h, "gateway.audit.connection_replaced")
		return len(l) == 1 && l[0] == "Relais-06|b|127.0.0.1 → 127.0.0.1"
	})
}

// TestJournalCodeRefuse: a refused pairing code is written with the
// source address and the announced host name.
func TestJournalCodeRefuse(t *testing.T) {
	journal.OublierEchecs()
	t.Cleanup(journal.OublierEchecs)
	d, srv := hubAppairage(t)
	appairer(t, srv, "ZZZZ-ZZZZ")
	appairer(t, srv, "YYYY-YYYY")
	ctx, annuler := context.WithTimeout(context.Background(), time.Second)
	defer annuler()
	var n int
	var detail string
	d.DB.QueryRowContext(ctx, `SELECT COUNT(*), IFNULL(MAX(detail), '') FROM journal WHERE action = 'gateway.audit.pairing_refused'`).Scan(&n, &detail)
	if n != 1 || detail != "127.0.0.1 · relais-06" {
		t.Fatalf("%d ligne(s), %q", n, detail)
	}
}
