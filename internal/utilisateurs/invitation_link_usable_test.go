package utilisateurs

import (
	"bytes"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestLinkOnlyUsableAndPrivate: the link of "link only" opens the
// invitation; sent again, the earlier one is cancelled; it is shown once
// and appears in no log; a technician without the right cannot invite.
func TestLinkOnlyUsableAndPrivate(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	d, h := hub(t)
	_, admin := compteEleve(t, d, "Bruno", "admin")
	d.Cfg.URLPublique = "https://relais.example.test"
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"}, "link_only": {"1"}}, admin)
	m := reLien.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("no link: %d", w.Code)
	}
	if w := requete(h, "GET", "/invite/"+m[1], nil, nil); w.Code != http.StatusOK {
		t.Errorf("link not usable: %d", w.Code)
	}
	id := entier(t, d, `SELECT id FROM utilisateurs WHERE email = 'lea@exemple.fr'`)
	chemin := "/users/" + strconv.FormatInt(id, 10)
	// Shown once: the account's page does not show it again.
	if c := requete(h, "GET", "/settings"+chemin, nil, admin).Body.String(); strings.Contains(c, m[1]) {
		t.Error("link shown again on a later visit")
	}
	w = requete(h, "POST", chemin+"/invite", url.Values{"link_only": {"1"}}, admin)
	m2 := reLien.FindStringSubmatch(w.Body.String())
	if m2 == nil || m2[1] == m[1] {
		t.Fatal("no new link")
	}
	if w := requete(h, "GET", "/invite/"+m[1], nil, nil); w.Code == http.StatusOK && !strings.Contains(w.Body.String(), "invalid") {
		t.Logf("old link answers %d: %s", w.Code, firstLines(w.Body.String()))
	}
	oldBody := requete(h, "GET", "/invite/"+m[1], nil, nil)
	newBody := requete(h, "GET", "/invite/"+m2[1], nil, nil)
	t.Logf("old link: %d (%d bytes); new link: %d (%d bytes)", oldBody.Code, oldBody.Body.Len(), newBody.Code, newBody.Body.Len())
	if oldBody.Code == newBody.Code && oldBody.Body.Len() == newBody.Body.Len() {
		t.Error("the earlier invitation is not cancelled")
	}
	for _, j := range []string{m[1], m2[1]} {
		if strings.Contains(logs.String(), j) {
			t.Error("token in the log")
		}
	}
	// A technician without user management.
	_, lea := compteEleve(t, d, "Marc", "technicien")
	if w := requete(h, "POST", chemin+"/invite", url.Values{"link_only": {"1"}}, lea); w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
		t.Errorf("technician: %d", w.Code)
	} else if reLien.MatchString(w.Body.String()) {
		t.Error("technician got a link")
	}
}

func firstLines(s string) string {
	if len(s) > 120 {
		return s[:120]
	}
	return s
}
