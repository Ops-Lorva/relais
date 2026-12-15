package ecranweb

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// barControls are the bar's controls, in their order on screen.
var barControls = []string{
	`data-action="arriere"`, `data-action="avant"`, `data-action="actualiser"`,
	`name="url"`, `data-unverified`, `type="submit"`,
	`data-favoris`, `data-identifiants`, `data-action="fermer"`,
}

// webBar returns the web bar of the page of box id, seen by u.
func webBar(t *testing.T, b *hubBench, u *app.Utilisateur, id string) string {
	t.Helper()
	w := b.get(u, "/devices/"+id+"/web")
	if w.Code != http.StatusOK {
		t.Fatalf("box %s: %d", id, w.Code)
	}
	p := w.Body.String()
	i := strings.Index(p, "data-web-barre")
	if i < 0 {
		t.Fatalf("box %s: no bar:\n%s", id, p)
	}
	j := strings.Index(p[i:], "</form>")
	return p[i : i+j]
}

// openingTag returns the tag carrying attr in s, or "".
func openingTag(s, attr string) string {
	i := strings.Index(s, attr)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(s[:i], "<")
	return s[start : i+strings.Index(s[i:], ">")+1]
}

// summaryOf returns the summary tag of the menu carrying attr in s.
func summaryOf(s, attr string) string {
	i := strings.Index(s, attr)
	if i < 0 {
		return ""
	}
	s = s[i:]
	i = strings.Index(s, "<summary")
	if i < 0 {
		return ""
	}
	return s[i : i+strings.Index(s[i:], ">")+1]
}

func inactive(tag string) bool {
	return strings.Contains(tag, " disabled") && strings.Contains(tag, `aria-disabled="true"`)
}

// checkBar checks that every control in want is in bar, in order, none
// of them hidden, and that the others are absent.
func checkBar(t *testing.T, name, bar string, want []string) {
	t.Helper()
	last := -1
	for _, c := range barControls {
		i := strings.Index(bar, c)
		if !slices.Contains(want, c) {
			if i >= 0 {
				t.Errorf("%s: %s present", name, c)
			}
			continue
		}
		if i < 0 {
			t.Errorf("%s: %s missing", name, c)
			continue
		}
		if i < last {
			t.Errorf("%s: %s out of order", name, c)
		}
		last = i
		if c != `data-unverified` && strings.Contains(openingTag(bar, c), " hidden") {
			t.Errorf("%s: %s hidden: %s", name, c, openingTag(bar, c))
		}
	}
	if strings.Contains(bar, `data-nav hidden`) {
		t.Errorf("%s: navigation group hidden", name)
	}
	// One back and one reload: the keyboard buttons of the box's screen
	// are the same ones.
	for _, a := range []string{`data-action="retour"`, `data-action="recharger"`} {
		if strings.Contains(bar, a) {
			t.Errorf("%s: second button %s", name, a)
		}
	}
}

// withoutCredentials is barControls less the credentials menu.
func withoutCredentials() []string {
	return slices.DeleteFunc(slices.Clone(barControls), func(c string) bool { return c == `data-identifiants` })
}

// TestWebBarBeforeOpening: before a page is opened, the bar already holds
// every button it will have once opened, in the same order; those that
// need a page are disabled and out of the tab order.
func TestWebBarBeforeOpening(t *testing.T) {
	b := newHubBench(t, false)
	bar := webBar(t, b, bruno, "1")
	checkBar(t, "admin", bar, barControls)
	for _, a := range []string{`data-action="arriere"`, `data-action="avant"`, `data-action="actualiser"`, `data-action="fermer"`} {
		if tag := openingTag(bar, a); !inactive(tag) {
			t.Errorf("%s not disabled: %s", a, tag)
		}
	}
	s := summaryOf(bar, "data-identifiants")
	if !strings.Contains(s, `aria-disabled="true"`) || !strings.Contains(s, `tabindex="-1"`) {
		t.Errorf("credentials usable without a page: %s", s)
	}
	if s := summaryOf(bar, "data-favoris"); strings.Contains(s, "aria-disabled") || strings.Contains(s, "tabindex") {
		t.Errorf("bookmarks disabled before opening: %s", s)
	}
	if tag := openingTag(bar, `type="submit"`); strings.Contains(tag, "disabled") {
		t.Errorf("open disabled: %s", tag)
	}
	// The certificate badge keeps its place out of the flow.
	if tag := openingTag(bar, "data-unverified"); !strings.Contains(tag, " hidden") {
		t.Errorf("certificate badge shown before opening: %s", tag)
	}
	if !strings.Contains(bar, `class="webadr"`) || strings.Index(bar, `class="webadr"`) > strings.Index(bar, `name="url"`) {
		t.Errorf("address field not wrapped with its badge")
	}
}

// TestWebBarRights: a button the account may not use stays absent; the
// others keep their order.
func TestWebBarRights(t *testing.T) {
	b := newHubBench(t, false)
	checkBar(t, "without identifiants.voir", webBar(t, b, lea, "1"), withoutCredentials())
	fill := &app.Utilisateur{ID: 2, Nom: "Lea", Role: "technicien",
		Droits: map[string]bool{droits.WebOuvrir: true, droits.IdentifiantsVoir: true}, Sites: []int64{1}}
	checkBar(t, "with identifiants.voir", webBar(t, b, fill, "1"), barControls)
}

// TestWebBarOffline: an offline box shows the same bar, all of it
// disabled.
func TestWebBarOffline(t *testing.T) {
	b := newHubBench(t, true)
	if _, err := b.d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, version_agent, cree_le) VALUES (5, 'Relais-05', 1, '1.5.1', 0)`); err != nil {
		t.Fatal(err)
	}
	bar := webBar(t, b, bruno, "5")
	checkBar(t, "offline", bar, barControls)
	for _, a := range []string{`data-action="arriere"`, `data-action="avant"`, `data-action="actualiser"`, `data-action="fermer"`} {
		if tag := openingTag(bar, a); !inactive(tag) {
			t.Errorf("offline: %s not disabled: %s", a, tag)
		}
	}
	for _, m := range []string{"data-favoris", "data-identifiants"} {
		if s := summaryOf(bar, m); !strings.Contains(s, `aria-disabled="true"`) || !strings.Contains(s, `tabindex="-1"`) {
			t.Errorf("offline: %s usable: %s", m, s)
		}
	}
	checkBar(t, "offline without identifiants.voir", webBar(t, b, lea, "5"), withoutCredentials())
}
