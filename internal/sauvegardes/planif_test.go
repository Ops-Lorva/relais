package sauvegardes

import (
	"strings"
	"testing"
	"time"
)

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// TestCronInvalide: the parser refuses anything that is not an expression
// of 5 bounded fields (*, n, a-b, a,b, */p, a-b/p).
func TestCronInvalide(t *testing.T) {
	for _, expr := range []string{
		"0 25 * * *", "0 3 * *", "*/0 * * * *", "0 3 * * * *", "", "   ",
		"60 * * * *", "-1 * * * *", "a * * * *", "5-1 * * * *", "0 0 0 * *", "0 0 32 * *",
		"0 0 * 0 *", "0 0 * 13 *", "0 0 * * 8", "1,,2 * * * *", ",1 * * * *", "1- * * * *",
		"*/ * * * *", "1/2/3 * * * *", "99999999999999999999 * * * *", "0 3 * * 1 # x",
		"<script>alert(1)</script> * * * *", strings.Repeat("1,", 60) + "1 * * * *",
	} {
		if _, err := AnalyserCron(expr); err == nil {
			t.Errorf("%q accepté", expr)
		}
	}
	for _, expr := range []string{
		"30 2 * * 1-5", "0 */6 * * *", "0 3 */2 * *", "0 3 * * 7", "0 3 * * 5-7", "0,30 8-18/2 1,15 1-12 *", " 0  3 * * 0 ",
		"5/15 * * * *",
	} {
		if _, err := AnalyserCron(expr); err != nil {
			t.Errorf("%q refusé : %v", expr, err)
		}
	}
}

// TestCronProchaine: `30 2 * * 1-5` on Saturday 05/12 at 02:40 gives
// Monday 07/12 at 02:30 (like the prototype); day of month and day of week
// both restricted: either one; 7 = Sunday.
func TestCronProchaine(t *testing.T) {
	loc := paris(t)
	depart := time.Date(2026, 12, 5, 2, 40, 0, 0, loc)
	for expr, attendu := range map[string]time.Time{
		"30 2 * * 1-5":   time.Date(2026, 12, 7, 2, 30, 0, 0, loc),
		"0 3 * * 7":      time.Date(2026, 12, 6, 3, 0, 0, 0, loc),
		"0 3 * * 0":      time.Date(2026, 12, 6, 3, 0, 0, 0, loc),
		"0 3 10 * 1":     time.Date(2026, 12, 7, 3, 0, 0, 0, loc),  // Monday 07 before the 10th
		"0 3 6 * 3":      time.Date(2026, 12, 6, 3, 0, 0, 0, loc),  // the 6th before Wednesday
		"0 3 */2 * *":    time.Date(2026, 12, 5, 3, 0, 0, 0, loc),  // odd days
		"*/15 * * * *":   time.Date(2026, 12, 5, 2, 45, 0, 0, loc), // strictly after
		"40 2 * * *":     time.Date(2026, 12, 6, 2, 40, 0, 0, loc),
		"0 0 29 2 *":     time.Date(2028, 2, 29, 0, 0, 0, 0, loc),
		"0 0 1 1 *":      time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		"5/20 3 * * *":   time.Date(2026, 12, 5, 3, 5, 0, 0, loc),
		"0 8-18/5 * * *": time.Date(2026, 12, 5, 8, 0, 0, 0, loc),
	} {
		c, err := AnalyserCron(expr)
		if err != nil {
			t.Fatalf("%q : %v", expr, err)
		}
		if got, ok := c.prochaine(depart, loc); !ok || !got.Equal(attendu) {
			t.Errorf("%q : %v (%v), %v attendu", expr, got, ok, attendu)
		}
	}
	// Never: 31 February does not exist.
	c, _ := AnalyserCron("0 0 31 2 *")
	if got, ok := c.prochaine(depart, loc); ok {
		t.Errorf("31 février : %v", got)
	}
}

// TestRythmes: predefined rhythms; "6 h" and "12 h" start from the given
// time; the deadline is always strictly after.
func TestRythmes(t *testing.T) {
	loc := paris(t)
	le := func(j, h, m int) time.Time { return time.Date(2026, 12, j, h, m, 0, 0, loc) }
	for _, c := range []struct {
		p       Planif
		apres   time.Time
		attendu time.Time
	}{
		{Planif{Rythme: RythmeHeure}, le(5, 10, 15), le(5, 11, 0)},
		{Planif{Rythme: Rythme6h, Heure: "03:00"}, le(5, 10, 15), le(5, 15, 0)},
		{Planif{Rythme: Rythme6h, Heure: "03:00"}, le(5, 21, 0), le(6, 3, 0)},
		{Planif{Rythme: Rythme6h, Heure: "05:30"}, le(5, 0, 0), le(5, 5, 30)},
		{Planif{Rythme: Rythme6h, Heure: "05:30"}, le(5, 5, 30), le(5, 11, 30)},
		{Planif{Rythme: Rythme12h, Heure: "03:00"}, le(5, 10, 15), le(5, 15, 0)},
		{Planif{Rythme: Rythme12h, Heure: "03:00"}, le(5, 15, 0), le(6, 3, 0)},
		{Planif{Rythme: RythmeJour, Heure: "03:00"}, le(5, 2, 59), le(5, 3, 0)},
		{Planif{Rythme: RythmeJour, Heure: "03:00"}, le(5, 3, 0), le(6, 3, 0)},
		{Planif{Rythme: RythmeSemaine, Jour: 0, Heure: "03:00"}, le(5, 2, 40), le(6, 3, 0)},
		{Planif{Rythme: RythmeSemaine, Jour: 1, Heure: "22:15"}, le(7, 22, 15), le(14, 22, 15)},
		{Planif{Rythme: RythmeCron, Cron: "30 2 * * 1-5"}, le(5, 2, 40), le(7, 2, 30)},
	} {
		if err := c.p.Valider(); err != nil {
			t.Fatalf("%+v : %v", c.p, err)
		}
		if got, ok := c.p.Prochaine(c.apres, loc); !ok || !got.Equal(c.attendu) {
			t.Errorf("%+v après %v : %v (%v), %v attendu", c.p, c.apres, got, ok, c.attendu)
		}
	}
	if got, ok := (Planif{Rythme: RythmeJamais}).Prochaine(le(5, 0, 0), loc); ok {
		t.Errorf("jamais : %v", got)
	}
	for _, p := range []Planif{
		{Rythme: "toujours"}, {Rythme: RythmeJour, Heure: "24:00"}, {Rythme: RythmeJour, Heure: "3h"}, {Rythme: RythmeJour},
		{Rythme: Rythme6h, Heure: "03:60"}, {Rythme: RythmeSemaine, Jour: 7, Heure: "03:00"}, {Rythme: RythmeSemaine, Jour: -1, Heure: "03:00"},
		{Rythme: RythmeCron, Cron: "0 25 * * *"}, {Rythme: RythmeCron},
	} {
		if err := p.Valider(); err == nil {
			t.Errorf("%+v accepté", p)
		}
	}
}

// TestChangementDHeure (Europe/Paris): a time that does not exist (spring
// night) becomes the first valid minute after; a doubled time (autumn
// night) only counts at its first occurrence.
func TestChangementDHeure(t *testing.T) {
	loc := paris(t)
	jour := Planif{Rythme: RythmeJour, Heure: "02:30"}
	// 28/03/2027: 02:00 → 03:00.
	got, ok := jour.Prochaine(time.Date(2027, 3, 27, 12, 0, 0, 0, loc), loc)
	if attendu := time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC); !ok || !got.Equal(attendu) {
		t.Errorf("printemps : %v, %v (03:00 CEST) attendu", got, attendu)
	}
	if suite, _ := jour.Prochaine(got, loc); !suite.Equal(time.Date(2027, 3, 29, 2, 30, 0, 0, loc)) {
		t.Errorf("après le printemps : %v", suite)
	}
	// 25/10/2026: 03:00 → 02:00, 02:30 happens twice.
	got, ok = jour.Prochaine(time.Date(2026, 10, 24, 12, 0, 0, 0, loc), loc)
	if attendu := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC); !ok || !got.Equal(attendu) {
		t.Errorf("automne : %v, %v (02:30 CEST) attendu", got, attendu)
	}
	if suite, _ := jour.Prochaine(got, loc); !suite.Equal(time.Date(2026, 10, 26, 2, 30, 0, 0, loc)) {
		t.Errorf("seconde occurrence prise : %v", suite)
	}
	// Every hour in spring: 01:00, then 03:00 (02:00 does not exist), then
	// 04:00, without a duplicate.
	heure := Planif{Rythme: RythmeHeure}
	t0 := time.Date(2027, 3, 28, 0, 30, 0, 0, loc)
	var suite []string
	for range 4 {
		t0, _ = heure.Prochaine(t0, loc)
		suite = append(suite, t0.In(loc).Format("15:04 -0700"))
	}
	if strings.Join(suite, " ") != "01:00 +0100 03:00 +0200 04:00 +0200 05:00 +0200" {
		t.Errorf("toutes les heures au printemps : %v", suite)
	}
	// A cron expression follows the same rule.
	c, _ := AnalyserCron("30 2 * * *")
	if got, _ := c.prochaine(time.Date(2027, 3, 27, 12, 0, 0, 0, loc), loc); !got.Equal(time.Date(2027, 3, 28, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("cron au printemps : %v", got)
	}
}

// TestPlanifDepuisIntervalle: without a schedule setting (hub from before
// 0.7 whose migration wrote nothing), the interval is read as migration
// 750 translates it: exact rhythm for a divisor of 24 or a multiple of 24,
// otherwise the closest rhythm that never spaces further apart than the
// original interval.
func TestPlanifDepuisIntervalle(t *testing.T) {
	for h, attendu := range map[int]Planif{
		0:   {Rythme: RythmeJamais},
		1:   {Rythme: RythmeHeure},
		5:   {Rythme: RythmeCron, Cron: "0 */4 * * *"},
		6:   {Rythme: Rythme6h, Heure: "03:00"},
		8:   {Rythme: RythmeCron, Cron: "0 */8 * * *"},
		12:  {Rythme: Rythme12h, Heure: "03:00"},
		24:  {Rythme: RythmeJour, Heure: "03:00"},
		25:  {Rythme: RythmeJour, Heure: "03:00"},
		36:  {Rythme: RythmeJour, Heure: "03:00"},
		48:  {Rythme: RythmeCron, Cron: "0 3 */2 * *"},
		72:  {Rythme: RythmeCron, Cron: "0 3 */3 * *"},
		168: {Rythme: RythmeCron, Cron: "0 3 */7 * *"},
	} {
		if got := planifDepuisIntervalle(h); got != attendu {
			t.Errorf("%d h : %+v, %+v attendu", h, got, attendu)
		}
		if err := planifDepuisIntervalle(h).Valider(); err != nil {
			t.Errorf("%d h : %v", h, err)
		}
	}
	// Never more spaced than the original interval, whatever it is (over a
	// year, in UTC so as not to count the clock changes).
	debut := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for h := 1; h <= 24*40; h++ {
		p := planifDepuisIntervalle(h)
		if err := p.Valider(); err != nil {
			t.Fatalf("%d h : %+v : %v", h, p, err)
		}
		avant, ok := p.Prochaine(debut, time.UTC)
		for ok && avant.Before(debut.AddDate(1, 0, 0)) {
			suivante, encore := p.Prochaine(avant, time.UTC)
			if !encore {
				t.Fatalf("%d h : plus d'échéance après %v", h, avant)
			}
			if ecart := suivante.Sub(avant); ecart > time.Duration(h)*time.Hour {
				t.Fatalf("%d h : %+v : %v entre %v et %v", h, p, ecart, avant, suivante)
			}
			avant, ok = suivante, encore
		}
	}
}

// TestCronNomsEtAlias: names of days and months (three letters, any case)
// and aliases @hourly, @daily (@midnight), @weekly, @monthly, @yearly
// (@annually), as in cron; the preview computes them.
func TestCronNomsEtAlias(t *testing.T) {
	loc := paris(t)
	depart := time.Date(2026, 12, 5, 2, 40, 0, 0, loc) // Saturday
	for expr, attendu := range map[string]time.Time{
		"30 2 * * mon-fri":  time.Date(2026, 12, 7, 2, 30, 0, 0, loc),
		"0 3 * * SUN":       time.Date(2026, 12, 6, 3, 0, 0, 0, loc),
		"0 3 * * sat,sun":   time.Date(2026, 12, 5, 3, 0, 0, 0, loc),
		"0 0 1 jan *":       time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		"0 0 1 jan-mar/2 *": time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		"0 0 15 Dec *":      time.Date(2026, 12, 15, 0, 0, 0, 0, loc),
		"@hourly":           time.Date(2026, 12, 5, 3, 0, 0, 0, loc),
		"@daily":            time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
		"@midnight":         time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
		"@weekly":           time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
		"@monthly":          time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		"@yearly":           time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		" @DAILY ":          time.Date(2026, 12, 6, 0, 0, 0, 0, loc),
	} {
		c, err := AnalyserCron(strings.TrimSpace(expr))
		if err != nil {
			t.Errorf("%q : %v", expr, err)
			continue
		}
		if got, ok := c.prochaine(depart, loc); !ok || !got.Equal(attendu) {
			t.Errorf("%q : %v, %v attendu", expr, got, attendu)
		}
	}
	for _, expr := range []string{"0 3 * * lun", "0 3 jan * *", "0 3 * * monday", "0 3 * * fri-mon", "@reboot", "@daily 0", "0 3 * * */mon", "@"} {
		if _, err := AnalyserCron(expr); err == nil {
			t.Errorf("%q accepté", expr)
		}
	}
	// Page preview (same computation as the scheduler).
	if s, ok := apercuValide("fr", Planif{Rythme: RythmeCron, Cron: "30 2 * * mon-fri"}, depart, loc); !ok || !strings.Contains(s, "07/12") {
		t.Errorf("aperçu : %q %v", s, ok)
	}
}
