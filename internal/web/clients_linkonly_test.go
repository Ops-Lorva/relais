package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestClientInvitationLinkOnly: "Link only" on a site's client
// invitation and on the invitation sent again: no mail queued, the link
// shown once, journal.invitation_link without it; unchecked, the mail.
func TestClientInvitationLinkOnly(t *testing.T) {
	d, envoyer := clientHub(t)
	withSMTP(t, d)
	d.Cfg.URLPublique = "https://relais.example.test"
	compter := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if c := envoyer("GET", "/sites/11/access", nil, 1).Body.String(); !strings.Contains(c, `name="link_only"`) {
		t.Error("no link only box on the invitation")
	}
	reLien := regexp.MustCompile(`https://relais\.example\.test/invite/([A-Za-z0-9_-]+)`)
	w := envoyer("POST", "/sites/11/clients", url.Values{"email": {"seul@example.test"}, "link_only": {"1"}}, 1)
	m := reLien.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil || len(queuedMails(t, d)) != 0 {
		t.Fatalf("invitation, link only: %d, %d mails", w.Code, len(queuedMails(t, d)))
	}
	var id int64
	d.DB.QueryRow(`SELECT id FROM utilisateurs WHERE email = 'seul@example.test'`).Scan(&id)
	if c := envoyer("GET", "/sites/11/access", nil, 1).Body.String(); !strings.Contains(c, `action="/sites/11/clients/`+strconv.FormatInt(id, 10)+`/invite"><label class="case"><input type="checkbox" name="link_only"`) {
		t.Error("no link only box on the invitation sent again")
	}
	w = envoyer("POST", "/sites/11/clients/"+strconv.FormatInt(id, 10)+"/invite", url.Values{"link_only": {"1"}}, 1)
	m2 := reLien.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m2 == nil || m2[1] == m[1] || len(queuedMails(t, d)) != 0 {
		t.Fatalf("sent again, link only: %d", w.Code)
	}
	if compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.invitation_link' AND detail LIKE '%seul@example.test%'`) != 2 ||
		compter(`SELECT COUNT(*) FROM journal WHERE action = 'journal.invitation_sent' AND detail LIKE '%seul@example.test%'`) != 0 {
		t.Error("journal of the link")
	}
	// Unchecked: the mail.
	if w := envoyer("POST", "/sites/11/clients/"+strconv.FormatInt(id, 10)+"/invite", url.Values{}, 1); w.Code != http.StatusOK || reLien.MatchString(w.Body.String()) || len(queuedMails(t, d)) != 1 {
		t.Fatalf("sent again by mail: %d", w.Code)
	}
	for _, jeton := range []string{m[1], m2[1]} {
		if compter(`SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, jeton) != 0 {
			t.Error("link in the journal")
		}
	}
}
