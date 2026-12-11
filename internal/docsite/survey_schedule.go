package docsite

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/outils"
	"github.com/Ops-Lorva/relais/internal/sauvegardes"
)

// SurveySchedule is a network's automatic survey: every night at Time
// ("HH:MM", in the hub's time zone, reglages.Fuseau) by box BoxID, named
// BoxName. An empty Time: never. It runs what "Survey from <box>" runs,
// never the port scan, and creates no sheet.
type SurveySchedule struct {
	Time    string
	BoxID   int64
	BoxName string
}

// Enabled says whether the survey runs every night.
func (s SurveySchedule) Enabled() bool { return s.Time != "" }

// planif returns the schedule as a backup rhythm: every day at Time.
func (s SurveySchedule) planif() sauvegardes.Planif {
	return sauvegardes.Planif{Rythme: sauvegardes.RythmeJour, Heure: s.Time}
}

// surveyBoxes returns the site's boxes that can run a survey, online or
// not: any full box, a lite box only while it announces the scan.
func surveyBoxes(ctx context.Context, d *app.Deps, siteID int64) ([]boitierChoix, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, siteID)
	if err != nil {
		return nil, err
	}
	// Read every row and release the connection before asking the gateway:
	// CanSurvey queries the database for an offline box, and the store has a
	// single connection, so asking inside the loop would block the whole hub.
	var all []boitierChoix
	for rows.Next() {
		var b boitierChoix
		if err := rows.Scan(&b.ID, &b.Nom); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var l []boitierChoix
	for _, b := range all {
		if outils.CanSurvey(d, b.ID) {
			l = append(l, b)
		}
	}
	return l, nil
}

// checkSurveySchedule checks the automatic survey of network x of site
// siteID, with the same limits as the button: an IPv4 subnet of a /22 at
// most, a box of the site that can scan. Returns it cleaned, with the
// box's name.
func checkSurveySchedule(ctx context.Context, d *app.Deps, siteID int64, x Reseau, sched SurveySchedule) (SurveySchedule, error) {
	sched.Time = strings.TrimSpace(sched.Time)
	if !sched.Enabled() {
		return SurveySchedule{}, nil
	}
	if !relevable(x) {
		return sched, ErrSaisie{"sitedoc.error.survey_network"}
	}
	if sched.planif().Valider() != nil {
		return sched, ErrSaisie{"sitedoc.error.survey_time"}
	}
	boxes, err := surveyBoxes(ctx, d, siteID)
	if err != nil {
		return sched, err
	}
	k := slices.IndexFunc(boxes, func(b boitierChoix) bool { return b.ID == sched.BoxID })
	if k < 0 {
		return sched, ErrSaisie{"sitedoc.error.survey_box"}
	}
	sched.BoxName = boxes[k].Nom
	return sched, nil
}

// saveSurveySchedule sets the automatic survey of network x of site s
// (checkSurveySchedule).
func saveSurveySchedule(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, x Reseau, sched SurveySchedule) error {
	sched, err := checkSurveySchedule(ctx, d, s.ID, x, sched)
	if err != nil {
		return err
	}
	var box any
	if sched.Enabled() {
		box = sched.BoxID
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE site_reseaux SET survey_time = ?, survey_box_id = ?, modifie_le = ? WHERE id = ? AND site_id = ? AND retire_le IS NULL`,
		sched.Time, box, time.Now().Unix(), x.ID, s.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrIntrouvable
	}
	if sched.Enabled() {
		noter(ctx, d, u, "journal.site_network_survey_scheduled", x.Nom, s, sched.Time, sched.BoxName)
	} else {
		noter(ctx, d, u, "journal.site_network_survey_unscheduled", x.Nom, s)
	}
	return nil
}

// surveyWindow is the automatic survey's window of a network's page.
type surveyWindow struct {
	Open bool
	SurveySchedule
	// Boxes: those that can run it; Zone: the hub's time zone.
	Boxes []boitierChoix
	Zone  string
}

// surveySchedulePage serves GET …/survey/schedule: without a script, the
// network's page with the window open.
func surveySchedulePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	afficherReseauVueAvec(w, r, d, s, x, saisieDuReseau(x, false), surveyWindow{Open: true, SurveySchedule: x.Survey}, nil)
}

// surveyScheduleSave serves POST …/survey/schedule.
func surveyScheduleSave(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, objet(r))
	if err != nil {
		echec(w, r, err)
		return
	}
	var sched SurveySchedule
	switch r.PostFormValue("schedule") {
	case "never":
	case "nightly":
		sched.Time = r.PostFormValue("time")
		sched.BoxID, _ = strconv.ParseInt(r.PostFormValue("box"), 10, 64)
		if strings.TrimSpace(sched.Time) == "" {
			err = ErrSaisie{"sitedoc.error.survey_time"}
		}
	default:
		err = ErrSaisie{"sitedoc.error.survey_time"}
	}
	if err == nil {
		err = saveSurveySchedule(r.Context(), d, app.UtilisateurDe(r.Context()), s, x, sched)
	}
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		afficherReseauVueAvec(w, r, d, s, x, saisieDuReseau(x, false), surveyWindow{Open: true, SurveySchedule: sched}, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(x.ID, 10), http.StatusSeeOther)
	}
}
