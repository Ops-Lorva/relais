package ecranweb

import (
	"slices"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// TestHTTPAuthRelease: a page's HTTP authentication with nothing to offer
// (an account without identifiants.voir, or no credential attached to its
// host) is given to the browser's own box at once (OpRelease); with
// credentials it waits, until the tab asks to type it (auth-release). An
// older relais-screen, without the feature, gets none.
func TestHTTPAuthRelease(t *testing.T) {
	for _, c := range []struct {
		name     string
		u        *app.Utilisateur
		features []string
		auth     string
		auto     bool // released by the hub
		asked    bool // released when the tab asks
	}{
		{"no credential of the host", leaFill, []string{screenproto.FeatureAuthRelease}, "http://192.168.1.10:9091", true, true},
		{"a credential of the host", leaFill, []string{screenproto.FeatureAuthRelease}, "http://192.168.1.1", false, true},
		{"without identifiants.voir", lea, []string{screenproto.FeatureAuthRelease}, "http://192.168.1.1", true, true},
		{"older relais-screen", lea, nil, "http://192.168.1.10:9091", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newNavBench(t)
			b.screen.features = c.features
			if _, err := b.d.DB.Exec(`INSERT INTO site_equipements (site_id, nom, type, adresse, identifiant_id, cree_le, modifie_le) VALUES (1, 'Pare-feu', 'pare-feu', '192.168.1.1', 10, 0, 0)`); err != nil {
				t.Fatal(err)
			}
			srv := b.server(t, c.u)
			openTab(t, srv, 2, "http://192.168.1.10:9091/", nonce)
			nav, _ := navOf(t, srv, 2, nonce)
			navUntil(t, nav, "first state", func(m navMessage) bool { return m.State != nil })
			token := b.screen.sessions()[0].Token
			release := func(cmd screenproto.Command) bool {
				return cmd == screenproto.Command{Op: screenproto.OpRelease, Origin: c.auth}
			}
			b.screen.state(token, screenproto.State{URL: c.auth + "/x", Auth: c.auth, Realm: "R"})
			navUntil(t, nav, "auth asked", func(m navMessage) bool { return m.State != nil && m.State.Auth != "" })
			time.Sleep(200 * time.Millisecond)
			if got := slices.ContainsFunc(b.screen.received(), release); got != c.auto {
				t.Fatalf("released by the hub: %v (%+v)", got, b.screen.received())
			}
			navSend(t, nav, map[string]string{"op": screenproto.OpRelease})
			time.Sleep(200 * time.Millisecond)
			n := 0
			for _, cmd := range b.screen.received() {
				if release(cmd) {
					n++
				}
			}
			want := 0
			if c.auto {
				want++
			}
			if c.asked {
				want++
			}
			if n != want {
				t.Fatalf("%d releases, want %d: %+v", n, want, b.screen.received())
			}
			// The same challenge seen again: not released twice by the hub.
			b.screen.state(token, screenproto.State{URL: c.auth + "/x", Auth: c.auth, Realm: "R", Loading: true})
			time.Sleep(200 * time.Millisecond)
			if m := len(slices.DeleteFunc(b.screen.received(), func(cmd screenproto.Command) bool { return !release(cmd) })); m != n {
				t.Errorf("released again: %d", m)
			}
		})
	}
}
