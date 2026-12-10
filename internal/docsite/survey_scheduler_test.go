package docsite

import (
	"context"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/outils"
)

// launchCall is a survey the scheduler asked for.
type launchCall struct {
	box    int64
	target string
}

// schedulerBench: network 1 (192.0.2.0/24) of site 1 surveyed every
// night at 03:30 by box 1; the launches are recorded, answered by err.
func schedulerBench(t *testing.T, since time.Time) (*app.Deps, *surveyScheduler, *[]launchCall, *error) {
	t.Helper()
	d, _ := scheduleBench(t)
	if _, err := d.DB.Exec(`UPDATE site_reseaux SET survey_time = '03:30', survey_box_id = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	var calls []launchCall
	var err error
	p := newSurveyScheduler(d, since)
	p.launch = func(_ context.Context, _ *app.Deps, box int64, target string) (string, error) {
		calls = append(calls, launchCall{box, target})
		return "o-1", err
	}
	return d, p, &calls, &err
}

// paris returns the instant of the given day and time in the hub's
// default time zone.
func paris(t *testing.T, day, h, m int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(2026, 3, day, h, m, 20, 0, loc)
}

func skipped(t *testing.T, d *app.Deps) []string {
	t.Helper()
	rows, err := d.DB.Query(`SELECT detail FROM journal WHERE action = 'journal.site_network_survey_skipped' AND acteur_id IS NULL AND acteur = 'système' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		l = append(l, s)
	}
	return l
}

// TestSurveySchedulerRunsOncePerNight: the survey runs at its time, once,
// and again the next night.
func TestSurveySchedulerRunsOncePerNight(t *testing.T) {
	_, p, calls, _ := schedulerBench(t, paris(t, 10, 2, 0))
	ctx := context.Background()
	p.check(ctx, paris(t, 10, 3, 29))
	if len(*calls) != 0 {
		t.Fatalf("before the time: %v", *calls)
	}
	p.check(ctx, paris(t, 10, 3, 30))
	p.check(ctx, paris(t, 10, 3, 31))
	if len(*calls) != 1 || (*calls)[0] != (launchCall{1, "192.0.2.0/24"}) {
		t.Fatalf("at the time: %v", *calls)
	}
	p.check(ctx, paris(t, 11, 3, 30))
	if len(*calls) != 2 {
		t.Fatalf("next night: %v", *calls)
	}
}

// TestSurveySchedulerNoCatchUp: a hub started after the time, or a check
// that comes too late, does not run the missed survey.
func TestSurveySchedulerNoCatchUp(t *testing.T) {
	_, p, calls, _ := schedulerBench(t, paris(t, 10, 3, 45))
	p.check(context.Background(), paris(t, 10, 3, 46))
	_, q, calls2, _ := schedulerBench(t, paris(t, 10, 3, 0))
	q.check(context.Background(), paris(t, 10, 3, 50))
	if len(*calls) != 0 || len(*calls2) != 0 {
		t.Fatalf("caught up: %v %v", *calls, *calls2)
	}
}

// TestSurveySchedulerSkips: offline box, survey running on the network,
// box gone from the site, network too large: skipped, recorded, not
// caught up.
func TestSurveySchedulerSkips(t *testing.T) {
	d, p, calls, launchErr := schedulerBench(t, paris(t, 10, 2, 0))
	ctx := context.Background()
	*launchErr = outils.ErrSurveyOffline
	p.check(ctx, paris(t, 10, 3, 30))
	p.check(ctx, paris(t, 10, 3, 31))
	if l := skipped(t, d); len(l) != 1 || l[0] != "LAN · Clinique Nord · sitedoc.survey.skipped.offline" {
		t.Fatalf("offline: %v", l)
	}
	if got := journal.Detail("en", "journal.site_network_survey_skipped", skipped(t, d)[0]); got != "LAN · Clinique Nord · box offline" {
		t.Errorf("translated detail: %q", got)
	}
	*launchErr = nil
	// A survey of the network still running, by any box of the site.
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_le) VALUES ('o-run', 3, 'scan', '{"profil":"decouverte","cible":"192.0.2.0/24"}', 1)`); err != nil {
		t.Fatal(err)
	}
	p.check(ctx, paris(t, 11, 3, 30))
	if _, err := d.DB.Exec(`UPDATE outils_executions SET fini_le = 2 WHERE id = 'o-run'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE boitiers SET revoque_le = 3 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	p.check(ctx, paris(t, 12, 3, 30))
	if _, err := d.DB.Exec(`UPDATE boitiers SET revoque_le = NULL WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE site_reseaux SET sous_reseau = '192.0.0.0/20' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	p.check(ctx, paris(t, 13, 3, 30))
	l := skipped(t, d)
	want := []string{"sitedoc.survey.skipped.offline", "sitedoc.survey.skipped.running", "sitedoc.survey.skipped.box", "sitedoc.survey.skipped.network"}
	if len(l) != len(want) {
		t.Fatalf("skipped: %v", l)
	}
	for i, w := range want {
		if l[i] != "LAN · Clinique Nord · "+w {
			t.Errorf("skip %d: %q", i, l[i])
		}
	}
	if len(*calls) != 1 {
		t.Errorf("launches: %v", *calls)
	}
}

// TestSurveySchedulerNever: a network without a schedule, or removed, is
// never surveyed.
func TestSurveySchedulerNever(t *testing.T) {
	d, p, calls, _ := schedulerBench(t, paris(t, 10, 2, 0))
	if _, err := d.DB.Exec(`UPDATE site_reseaux SET retire_le = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	p.check(context.Background(), paris(t, 10, 3, 30))
	if len(*calls) != 0 || len(skipped(t, d)) != 0 {
		t.Fatalf("removed network: %v", *calls)
	}
}
