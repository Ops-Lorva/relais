package auth

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/journal"
)

// TestConnexionJournalisee: a password accepted is written to the journal
// with the client's address; a refusal too, the same way whether the
// address is an account's or not (no account linked, the typed address
// bounded), never the password, and at most once per address and minute.
// An elevation issued is written with the address.
func TestConnexionJournalisee(t *testing.T) {
	journal.OublierEchecs()
	t.Cleanup(journal.OublierEchecs)
	d, h := hub(t)
	id, secret, c := connecteTOTP(t, d, h, "lea@example.test")
	lignes := func(action string) []string {
		t.Helper()
		rows, err := d.DB.Query(`SELECT IFNULL(acteur_id, 0), acteur, detail FROM journal WHERE action = ? ORDER BY id`, action)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var l []string
		for rows.Next() {
			var a int64
			var acteur, detail string
			rows.Scan(&a, &acteur, &detail)
			l = append(l, strings.Join([]string{strings.Repeat("#", int(a)), acteur, detail}, "|"))
		}
		return l
	}
	if l := lignes("journal.login"); len(l) != 1 || !strings.HasPrefix(l[0], strings.Repeat("#", int(id))+"|") || !strings.HasSuffix(l[0], "|192.0.2.10") {
		t.Fatalf("connexion réussie : %q", l)
	}

	requete(h, "POST", "/login", url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"mauvais mot de passe secret"}})
	if l := lignes("journal.login_failed"); len(l) != 1 || l[0] != "||192.0.2.10 · lea@example.test" {
		t.Fatalf("échec, compte connu : %q", l)
	}
	// Same address within the minute: not written again.
	requete(h, "POST", "/login", url.Values{"email": {"inconnu@example.test"}, "mot_de_passe": {"x"}})
	if l := lignes("journal.login_failed"); len(l) != 1 {
		t.Fatalf("échec répété : %q", l)
	}
	journal.OublierEchecs()
	long := strings.Repeat("a", 300) + "\n@example.test"
	requete(h, "POST", "/login", url.Values{"email": {long}, "mot_de_passe": {"mauvais mot de passe secret"}})
	l := lignes("journal.login_failed")
	if len(l) != 2 || !strings.HasPrefix(l[1], "||192.0.2.10 · aaaa") || len(l[1]) > 120 || strings.Contains(l[1], "\n") {
		t.Fatalf("échec, adresse longue : %q", l)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE detail LIKE '%secret%' OR acteur LIKE '%secret%'`).Scan(&n)
	if n != 0 {
		t.Fatal("mot de passe au journal")
	}

	elever(t, h, c, secret)
	if l := lignes("journal.elevation"); len(l) != 1 || !strings.HasSuffix(l[0], "|192.0.2.10") {
		t.Fatalf("élévation : %q", l)
	}
}
