package ui

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// horlogeFixe fige l'heure au 02/12/2026 18:00:00 à Paris le temps du test.
func horlogeFixe(t *testing.T) time.Time {
	t.Helper()
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	ref := time.Date(2026, 12, 2, 18, 0, 0, 0, paris)
	ancienM, ancienF := maintenant, fuseau
	maintenant = func() time.Time { return ref }
	fuseau = func() *time.Location { return paris }
	t.Cleanup(func() { maintenant, fuseau = ancienM, ancienF })
	return ref
}

func TestDepuis(t *testing.T) {
	ref := horlogeFixe(t)
	paris := ref.Location()
	cas := []struct {
		v    any
		veut string
	}{
		{ref.Add(-2 * time.Second).Unix(), "à l'instant"},
		{ref.Add(-4 * time.Second).Unix(), "il y a 4 s"},
		{ref.Add(-5 * time.Minute).Unix(), "il y a 5 min"},
		{ref.Add(-2 * time.Hour).Unix(), "il y a 2 h"},
		{time.Date(2026, 12, 1, 17, 2, 0, 0, paris).Unix(), "hier 17:02"},
		{time.Date(2026, 11, 24, 10, 15, 0, 0, paris).Unix(), "24/11 10:15"},
		{time.Date(2025, 11, 24, 10, 15, 0, 0, paris).Unix(), "24/11/2025 10:15"},
		{int64(0), "jamais"},
		{0, "jamais"},
		{(*int64)(nil), "jamais"},
		{sql.NullInt64{}, "jamais"},
		{sql.NullInt64{Int64: ref.Add(-4 * time.Second).Unix(), Valid: true}, "il y a 4 s"},
		{ref.Add(-4 * time.Second), "il y a 4 s"},
	}
	for _, c := range cas {
		if got := depuis("fr", c.v); got != c.veut {
			t.Errorf("depuis(%v) = %q, veut %q", c.v, got, c.veut)
		}
	}
}

func TestDepuisTraduit(t *testing.T) {
	ref := horlogeFixe(t)
	hier := time.Date(2026, 12, 1, 17, 2, 0, 0, ref.Location()).Unix()
	cas := []struct {
		langue string
		v      any
		veut   string
	}{
		{"en", ref.Add(-2 * time.Second).Unix(), "just now"},
		{"en", ref.Add(-4 * time.Second).Unix(), "4 s ago"},
		{"en", ref.Add(-5 * time.Minute).Unix(), "5 min ago"},
		{"en", ref.Add(-2 * time.Hour).Unix(), "2 h ago"},
		{"en", hier, "yesterday 17:02"},
		{"en", int64(0), "never"},
		{"es", ref.Add(-2 * time.Second).Unix(), "ahora mismo"},
		{"es", ref.Add(-4 * time.Second).Unix(), "hace 4 s"},
		{"es", ref.Add(-5 * time.Minute).Unix(), "hace 5 min"},
		{"es", ref.Add(-2 * time.Hour).Unix(), "hace 2 h"},
		{"es", hier, "ayer 17:02"},
		{"es", int64(0), "nunca"},
	}
	for _, c := range cas {
		if got := depuis(c.langue, c.v); got != c.veut {
			t.Errorf("depuis(%s, %v) = %q, veut %q", c.langue, c.v, got, c.veut)
		}
	}
}

func TestDate(t *testing.T) {
	ref := horlogeFixe(t)
	v := time.Date(2026, 12, 2, 9, 44, 0, 0, ref.Location()).Unix()
	if got := date(v); got != "02/12 09:44" {
		t.Errorf("date = %q", got)
	}
	// Un instant UTC s'affiche dans le fuseau local.
	if got := date(time.Date(2026, 12, 2, 8, 44, 0, 0, time.UTC).Unix()); got != "02/12 09:44" {
		t.Errorf("date UTC = %q", got)
	}
	if got := date(int64(0)); got != "—" {
		t.Errorf("date(0) = %q", got)
	}
}

func TestTaille(t *testing.T) {
	cas := []struct {
		v    any
		veut string
	}{
		{int64(536870912), "512 Mo"},
		{int64(1717986918), "1,6 Go"},
		{int64(12582912), "12 Mo"},
		{int64(900), "900 o"},
		{1536, "1,5 Ko"},
		{int64(0), "0 o"},
		{int64(1073741824), "1 Go"},
	}
	for _, c := range cas {
		if got := taille("fr", c.v); got != c.veut {
			t.Errorf("taille(%v) = %q, veut %q", c.v, got, c.veut)
		}
	}
}

func TestTailleTraduite(t *testing.T) {
	cas := []struct {
		langue string
		v      any
		veut   string
	}{
		{"en", int64(1717986918), "1.6 GB"},
		{"en", int64(536870912), "512 MB"},
		{"en", int64(900), "900 B"},
		{"en", 1536, "1.5 KB"},
		{"es", int64(1717986918), "1,6 GB"},
		{"es", int64(900), "900 B"},
		{"es", int64(1099511627776), "1 TB"},
	}
	for _, c := range cas {
		if got := taille(c.langue, c.v); got != c.veut {
			t.Errorf("taille(%s, %v) = %q, veut %q", c.langue, c.v, got, c.veut)
		}
	}
}

func TestCable(t *testing.T) {
	cas := map[string]string{"repond": "on", "muet": "idle", "absent": "none", "": "none"}
	for etat, veut := range cas {
		if got := cable(etat); got != veut {
			t.Errorf("cable(%q) = %q, veut %q", etat, got, veut)
		}
	}
}

func TestEstAdmin(t *testing.T) {
	if !estAdmin(&app.Utilisateur{Role: "admin"}) {
		t.Error("admin non reconnu")
	}
	if estAdmin(&app.Utilisateur{Role: "technicien"}) || estAdmin(nil) {
		t.Error("technicien ou anonyme vu admin")
	}
}
