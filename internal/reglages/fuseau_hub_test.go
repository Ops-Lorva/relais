package reglages

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFuseauHubParDefaut: never set, the notifications follow the
// process's time zone; the Hub card offers the server's zone, selected,
// and the list, American zones included.
func TestFuseauHubParDefaut(t *testing.T) {
	d, mux := hub(t)
	if loc := FuseauNotifications(context.Background(), d); loc != time.Local {
		t.Fatalf("défaut : %v", loc)
	}
	corps := lirePage(mux, admin).Body.String()
	for _, m := range []string{
		`action="/settings/hub/timezone"`, `<label for="f-fuseau_hub">Fuseau des notifications</label>`,
		`<option value="" selected>Serveur (`, `<option value="America/Chicago">America/Chicago</option>`,
	} {
		if !strings.Contains(corps, m) {
			t.Errorf("page sans %q", m)
		}
	}
	for _, z := range []string{"America/Chicago", "America/New_York", "America/Denver", "America/Phoenix", "America/Los_Angeles",
		"America/Anchorage", "Pacific/Honolulu", "America/Toronto", "America/Vancouver", "America/Halifax", "Europe/Paris", "UTC"} {
		if !slices.Contains(FuseauxHub, z) {
			t.Errorf("%s absent de la liste", z)
		}
		if _, err := time.LoadLocation(z); err != nil {
			t.Errorf("%s : %v", z, err)
		}
	}
}

// TestFuseauHubRegle: a zone of the list is recorded, logged, used by the
// notifications, and leaves the boxes' settings alone; outside the list,
// refused; empty, back to the server's zone.
func TestFuseauHubRegle(t *testing.T) {
	d, mux := hub(t)
	for _, v := range []string{"Mars/Olympus", "Local", "america/chicago"} {
		if w := poster(mux, "/settings/hub/timezone", url.Values{"fuseau_hub": {v}}, admin); w.Code != http.StatusBadRequest {
			t.Fatalf("%q : %d", v, w.Code)
		}
	}
	if w := poster(mux, "/settings/hub/timezone", url.Values{"fuseau_hub": {"America/Chicago"}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("Chicago : %d\n%s", w.Code, w.Body)
	}
	if loc := FuseauNotifications(context.Background(), d); loc.String() != "America/Chicago" {
		t.Fatalf("après Chicago : %v", loc)
	}
	var detail string
	if err := d.DB.QueryRow(`SELECT detail FROM journal WHERE action = 'settings.audit.hub_timezone'`).Scan(&detail); err != nil || detail != "America/Chicago" {
		t.Fatalf("journal : %q %v", detail, err)
	}
	if !strings.Contains(lirePage(mux, admin).Body.String(), `<option value="America/Chicago" selected>America/Chicago</option>`) {
		t.Error("Chicago non affiché")
	}
	// Hub only: the boxes keep their zone and their settings version.
	if r := courants(t, d); r.Version != 1 || r.Fuseau != "Europe/Paris" {
		t.Errorf("réglages des boîtiers : v%d %s", r.Version, r.Fuseau)
	}
	if w := poster(mux, "/settings/hub/timezone", url.Values{"fuseau_hub": {""}}, admin); w.Code != http.StatusSeeOther {
		t.Fatalf("serveur : %d", w.Code)
	}
	if loc := FuseauNotifications(context.Background(), d); loc != time.Local {
		t.Fatalf("retour au serveur : %v", loc)
	}
}

// TestFuseauHubSansDroit: an account without the settings right changes
// nothing.
func TestFuseauHubSansDroit(t *testing.T) {
	d, mux := hub(t)
	if w := poster(mux, "/settings/hub/timezone", url.Values{"fuseau_hub": {"America/Chicago"}}, tech); w.Code != http.StatusForbidden {
		t.Fatalf("technicien : %d", w.Code)
	}
	var n int
	d.DB.QueryRow(`SELECT COUNT(*) FROM reglages WHERE cle = 'fuseau_hub'`).Scan(&n)
	if n != 0 {
		t.Fatal("écrit")
	}
}
