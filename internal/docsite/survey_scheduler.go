package docsite

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/outils"
	"github.com/Ops-Lorva/relais/internal/reglages"
)

// surveyStep is the interval of the scheduler's checks: the networks'
// schedules decide, read at each check, so that a change takes effect
// without a restart.
var surveyStep = time.Minute

// surveyLate: a time passed by more than this is not run (check held up,
// clock moved): a missed survey is never caught up.
const surveyLate = 5 * time.Minute

// Reasons of a skipped survey: i18n keys, kept as is in the journal's
// detail and translated on display.
const (
	skipOffline     = "sitedoc.survey.skipped.offline"
	skipRunning     = "sitedoc.survey.skipped.running"
	skipBusy        = "sitedoc.survey.skipped.busy"
	skipUnavailable = "sitedoc.survey.skipped.unavailable"
	skipBox         = "sitedoc.survey.skipped.box"
	skipNetwork     = "sitedoc.survey.skipped.network"
)

func init() {
	journal.TraduireDetail("journal.site_network_survey_skipped", func(langue, detail string) string {
		k := strings.LastIndex(detail, " · ")
		if k < 0 || !strings.HasPrefix(detail[k+len(" · "):], "sitedoc.survey.skipped.") {
			return detail
		}
		return detail[:k] + " · " + i18n.T(langue, detail[k+len(" · "):])
	})
}

// surveyScheduler runs the networks' nightly surveys.
type surveyScheduler struct {
	d *app.Deps
	// launch is outils.LaunchSurvey, replaced by the tests.
	launch func(ctx context.Context, d *app.Deps, boxID int64, target string) (string, error)
	// last is the previous check (the start, at first): a time after it
	// and up to the current check is due. A hub stopped at the time does
	// not catch it up when it comes back.
	last time.Time
}

func newSurveyScheduler(d *app.Deps, start time.Time) *surveyScheduler {
	return &surveyScheduler{d: d, launch: outils.LaunchSurvey, last: start}
}

// StartSurveys runs the networks' automatic surveys, until the end of ctx.
func StartSurveys(ctx context.Context, d *app.Deps) {
	p := newSurveyScheduler(d, time.Now())
	go func() {
		t := time.NewTicker(surveyStep)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				p.check(ctx, now)
			}
		}
	}()
}

// scheduledNetwork is a network with an automatic survey; BoxOK says
// whether its box is still a box of the site.
type scheduledNetwork struct {
	Reseau
	Site  string
	BoxOK bool
}

// check runs the surveys whose time falls after the previous check and
// up to now.
func (p *surveyScheduler) check(ctx context.Context, now time.Time) {
	since := p.last
	p.last = now
	loc := reglages.Fuseau(ctx, p.d)
	rows, err := p.d.DB.QueryContext(ctx, `SELECT r.id, r.site_id, r.nom, r.sous_reseau, r.survey_time, IFNULL(r.survey_box_id, 0), s.nom, b.id IS NOT NULL
		FROM site_reseaux r JOIN sites s ON s.id = r.site_id
		LEFT JOIN boitiers b ON b.id = r.survey_box_id AND b.site_id = r.site_id AND b.revoque_le IS NULL
		WHERE r.retire_le IS NULL AND r.survey_time != '' ORDER BY r.id`)
	if err != nil {
		log.Printf("docsite: scheduled surveys: %v", err)
		return
	}
	var due []scheduledNetwork
	for rows.Next() {
		var n scheduledNetwork
		if err := rows.Scan(&n.ID, &n.SiteID, &n.Nom, &n.SousReseau, &n.Survey.Time, &n.Survey.BoxID, &n.Site, &n.BoxOK); err != nil {
			log.Printf("docsite: scheduled surveys: %v", err)
			rows.Close()
			return
		}
		at, ok := n.Survey.planif().Prochaine(since, loc)
		if ok && !at.After(now) && now.Sub(at) <= surveyLate {
			due = append(due, n)
		}
	}
	rows.Close()
	for _, n := range due {
		p.run(ctx, n)
	}
}

// run launches network n's survey, or records why it is skipped.
func (p *surveyScheduler) run(ctx context.Context, n scheduledNetwork) {
	reason := ""
	switch {
	case !relevable(n.Reseau):
		reason = skipNetwork
	case !n.BoxOK:
		reason = skipBox
	}
	if reason == "" {
		_, _, running, err := outils.ScanEnCours(ctx, p.d, n.SiteID, n.SousReseau)
		if err != nil {
			log.Printf("docsite: scheduled survey of network %d: %v", n.ID, err)
			return
		}
		if running {
			reason = skipRunning
		}
	}
	if reason == "" {
		_, err := p.launch(ctx, p.d, n.Survey.BoxID, n.SousReseau)
		switch {
		case err == nil:
			return
		case errors.Is(err, outils.ErrSurveyOffline):
			reason = skipOffline
		case errors.Is(err, outils.ErrSurveyBusy):
			reason = skipBusy
		case errors.Is(err, outils.ErrSurveyUnavailable):
			reason = skipUnavailable
		case errors.Is(err, outils.ErrSurveyTarget):
			reason = skipNetwork
		default:
			log.Printf("docsite: scheduled survey of network %d: %v", n.ID, err)
			return
		}
	}
	var box *int64
	if n.BoxOK {
		box = &n.Survey.BoxID
	}
	if err := journal.Ecrire(ctx, p.d.DB, nil, "système", box, "journal.site_network_survey_skipped", n.Nom+" · "+n.Site+" · "+reason); err != nil {
		log.Printf("docsite: journal : %v", err)
	}
}
