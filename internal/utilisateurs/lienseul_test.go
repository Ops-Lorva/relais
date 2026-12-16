package utilisateurs

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/notifications"
)

// TestInvitationLinkOnly: "Link only" on the account's creation and on
// the invitation sent again: no mail queued, the link shown once, a
// journal line of its own without the link; unchecked, the mail goes as
// before.
func TestInvitationLinkOnly(t *testing.T) {
	d, h := hub(t)
	bruno, admin := compteEleve(t, d, "Bruno", "admin")
	if err := notifications.EcrireSMTP(context.Background(), d, &app.Utilisateur{ID: bruno, Nom: "Bruno"},
		notifications.ConfigSMTP{Hote: "smtp.example.test", Port: 587, Securite: "starttls", Expediteur: "relais@example.test"}); err != nil {
		t.Fatal(err)
	}
	d.Cfg.URLPublique = "https://relais.example.test"
	if c := requete(h, "GET", "/settings/users/new", nil, admin).Body.String(); !strings.Contains(c, `name="link_only"`) {
		t.Error("no link only box on the creation")
	}
	mails := func() int64 { return entier(t, d, `SELECT COUNT(*) FROM envois WHERE canal = 'mail'`) }
	lignes := func(action string) int64 {
		return entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = ?`, action)
	}
	w := requete(h, "POST", "/users", url.Values{"nom": {"Léa"}, "email": {"lea@exemple.fr"}, "role": {"technicien"}, "acces": {"tous"},
		"link_only": {"1"}}, admin)
	m := reLien.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m == nil || !strings.Contains(w.Body.String(), "https://relais.example.test/invite/"+m[1]) {
		t.Fatalf("creation: %d, link not shown", w.Code)
	}
	if n := mails(); n != 0 {
		t.Fatalf("%d mails queued", n)
	}
	if lignes("journal.invitation_link") != 1 || lignes("journal.invitation_sent") != 0 {
		t.Error("journal of the link")
	}
	id := entier(t, d, `SELECT id FROM utilisateurs WHERE email = 'lea@exemple.fr'`)
	chemin := "/users/" + strconv.FormatInt(id, 10)
	if c := requete(h, "GET", "/settings"+chemin, nil, admin).Body.String(); !strings.Contains(c, `name="link_only" value="1" form="f-invite"`) {
		t.Error("no link only box on the invitation sent again")
	}
	w = requete(h, "POST", chemin+"/invite", url.Values{"link_only": {"1"}}, admin)
	m2 := reLien.FindStringSubmatch(w.Body.String())
	if w.Code != http.StatusOK || m2 == nil || m2[1] == m[1] || mails() != 0 || lignes("journal.invitation_link") != 2 {
		t.Fatalf("sent again, link only: %d, %d mails", w.Code, mails())
	}
	// Unchecked: as before.
	w = requete(h, "POST", chemin+"/invite", url.Values{}, admin)
	if w.Code != http.StatusOK || reLien.MatchString(w.Body.String()) || mails() != 1 || lignes("journal.invitation_sent") != 1 {
		t.Fatalf("sent again by mail: %d, %d mails", w.Code, mails())
	}
	for _, jeton := range []string{m[1], m2[1]} {
		if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, jeton); n != 0 {
			t.Error("link in the journal")
		}
	}
}
