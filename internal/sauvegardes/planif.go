package sauvegardes

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rhythms of the backup schedule.
const (
	RythmeJamais  = "jamais"
	RythmeHeure   = "heure"   // every hour, at minute 00
	Rythme6h      = "6h"      // every 6 h starting from Heure
	Rythme12h     = "12h"     // every 12 h starting from Heure
	RythmeJour    = "jour"    // every day at Heure
	RythmeSemaine = "semaine" // every week, Jour at Heure
	RythmeCron    = "cron"    // Cron expression
)

// Rythmes is the list of rhythms, in the form's order.
var Rythmes = []string{RythmeJamais, RythmeHeure, Rythme6h, Rythme12h, RythmeJour, RythmeSemaine, RythmeCron}

// Planif is the hub's backup schedule (sauvegarde_planif setting, JSON),
// computed in the hub's time zone (reglages.Fuseau). Only the rhythm's
// fields count: Heure "HH:MM" (6h, 12h, jour, semaine), Jour 0 (Sunday)
// to 6 (semaine), Cron (cron).
type Planif struct {
	Rythme string `json:"rythme"`
	Heure  string `json:"heure,omitempty"`
	Jour   int    `json:"jour,omitempty"`
	Cron   string `json:"cron,omitempty"`
}

// PlanifDefaut: every day at 03:00 (the old default was 24 h).
var PlanifDefaut = Planif{Rythme: RythmeJour, Heure: "03:00"}

// ErrPlanif: invalid schedule.
var ErrPlanif = errors.New("sauvegardes: planification invalide")

// nettoyer keeps only the rhythm's fields (Cron without edge spaces).
func (p Planif) nettoyer() Planif {
	switch p.Rythme {
	case RythmeJamais, RythmeHeure:
		return Planif{Rythme: p.Rythme}
	case Rythme6h, Rythme12h, RythmeJour:
		return Planif{Rythme: p.Rythme, Heure: p.Heure}
	case RythmeSemaine:
		return Planif{Rythme: p.Rythme, Heure: p.Heure, Jour: p.Jour}
	case RythmeCron:
		return Planif{Rythme: p.Rythme, Cron: strings.TrimSpace(p.Cron)}
	}
	return p
}

// lireHeure reads "HH:MM".
func lireHeure(s string) (h, m int, err error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, ErrPlanif
	}
	h, e1 := strconv.Atoi(s[:2])
	m, e2 := strconv.Atoi(s[3:])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 || s[0] == '+' || s[3] == '+' {
		return 0, 0, ErrPlanif
	}
	return h, m, nil
}

// cron returns the expression equivalent to the rhythm (RythmeJamais: ok
// false).
func (p Planif) cron() (c cron, ok bool, err error) {
	var h, m int
	switch p.Rythme {
	case RythmeJamais:
		return c, false, nil
	case RythmeHeure:
		c, err = AnalyserCron("0 * * * *")
		return c, err == nil, err
	case RythmeCron:
		c, err = AnalyserCron(p.Cron)
		return c, err == nil, err
	case Rythme6h, Rythme12h, RythmeJour, RythmeSemaine:
		if h, m, err = lireHeure(p.Heure); err != nil {
			return c, false, err
		}
	default:
		return c, false, ErrPlanif
	}
	expr := fmt.Sprintf("%d %d * * *", m, h)
	switch p.Rythme {
	case Rythme6h, Rythme12h:
		pas := map[string]int{Rythme6h: 6, Rythme12h: 12}[p.Rythme]
		expr = fmt.Sprintf("%d %d-23/%d * * *", m, h%pas, pas)
	case RythmeSemaine:
		if p.Jour < 0 || p.Jour > 6 {
			return c, false, ErrPlanif
		}
		expr = fmt.Sprintf("%d %d * * %d", m, h, p.Jour)
	}
	c, err = AnalyserCron(expr)
	return c, err == nil, err
}

// Valider checks the schedule.
func (p Planif) Valider() error {
	_, _, err := p.nettoyer().cron()
	return err
}

// Prochaine returns the first deadline strictly after apres, in time zone
// loc; false for "Jamais", an invalid schedule, or without a deadline
// within five years (31 February…). Nonexistent time (switch to summer
// time): first valid minute after; doubled time (back to winter time):
// its first occurrence only.
func (p Planif) Prochaine(apres time.Time, loc *time.Location) (time.Time, bool) {
	c, ok, err := p.nettoyer().cron()
	if !ok || err != nil {
		return time.Time{}, false
	}
	return c.prochaine(apres, loc)
}

// planifDepuisIntervalle translates the 0.6 interval in hours as
// migration 750 does (hub whose database has no sauvegarde_planif): a
// divisor of 24 keeps its exact rhythm, a multiple of 24 becomes "every k
// days" at 03:00, any other value the closest supported rhythm that never
// spaces further apart (table in the migration).
func planifDepuisIntervalle(h int) Planif {
	switch {
	case h <= 0:
		return Planif{Rythme: RythmeJamais}
	case h >= 48:
		return Planif{Rythme: RythmeCron, Cron: fmt.Sprintf("0 3 */%d * *", h/24)}
	case h >= 24:
		return Planif{Rythme: RythmeJour, Heure: "03:00"}
	case h >= 12:
		return Planif{Rythme: Rythme12h, Heure: "03:00"}
	case h >= 8:
		return Planif{Rythme: RythmeCron, Cron: "0 */8 * * *"}
	case h >= 6:
		return Planif{Rythme: Rythme6h, Heure: "03:00"}
	case h >= 2:
		// 2, 3 and 4 divide 24; 5 takes 4.
		return Planif{Rythme: RythmeCron, Cron: fmt.Sprintf("0 */%d * * *", min(h, 4))}
	}
	return Planif{Rythme: RythmeHeure}
}

// 5-field cron expression: minute (0–59), hour (0–23), day of month
// (1–31), month (1–12), day of week (0–7, 0 and 7 = Sunday). Each field is
// a "," list of "*", "n", "a-b", "*/p", "a-b/p" or "n/p" elements (from n
// to the end). Day of month and day of week both restricted (not starting
// with "*"): either one suffices; otherwise both. Months and days of the
// week can also be written by their three-letter English name (jan,
// mon…), any case; the expression can be an alias (aliasCron).

// longueurCronMax bounds the parsed expression.
const longueurCronMax = 100

// cron is a parsed expression: one bit per allowed value.
type cron struct {
	minutes, heures, jours, mois, joursSemaine uint64
	joursLibres, semaineLibre                  bool // field starting with "*"
}

// ErrCron: invalid cron expression.
var ErrCron = errors.New("sauvegardes: expression cron invalide")

// aliasCron are the cron aliases and their expression.
var aliasCron = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
}

// Names of the months (1 to 12) and of the days of the week (0 = Sunday).
var (
	nomsMois    = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	nomsSemaine = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

// AnalyserCron parses a 5-field cron expression, or an alias.
func AnalyserCron(expr string) (cron, error) {
	var c cron
	if len(expr) > longueurCronMax {
		return c, ErrCron
	}
	if a, ok := aliasCron[strings.ToLower(strings.TrimSpace(expr))]; ok {
		expr = a
	}
	f := strings.Fields(expr)
	if len(f) != 5 {
		return c, ErrCron
	}
	bornes := [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	dest := [5]*uint64{&c.minutes, &c.heures, &c.jours, &c.mois, &c.joursSemaine}
	// noms[i]: the first name is worth premiere.
	noms := [5][]string{3: nomsMois, 4: nomsSemaine}
	premiere := [5]int{3: 1, 4: 0}
	for i, champ := range f {
		v, err := analyserChamp(strings.ToLower(champ), bornes[i][0], bornes[i][1], noms[i], premiere[i])
		if err != nil {
			return c, err
		}
		*dest[i] = v
	}
	if c.joursSemaine&(1<<7) != 0 {
		c.joursSemaine = c.joursSemaine&^(1<<7) | 1
	}
	c.joursLibres, c.semaineLibre = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	return c, nil
}

// analyserChamp returns the allowed values of a field, between min and
// max; noms (the first worth premiere) are written in place of the
// numbers, not in the step.
func analyserChamp(champ string, min, max int, noms []string, premiere int) (uint64, error) {
	valeur := func(s string) (int, error) {
		if i := slices.Index(noms, s); i >= 0 {
			return premiere + i, nil
		}
		return nombre(s)
	}
	var v uint64
	for _, el := range strings.Split(champ, ",") {
		plage, pasTexte, avecPas := strings.Cut(el, "/")
		pas := 1
		if avecPas {
			var err error
			if pas, err = nombre(pasTexte); err != nil || pas < 1 {
				return 0, ErrCron
			}
		}
		var a, b int
		switch debut, fin, intervalle := strings.Cut(plage, "-"); {
		case plage == "*":
			a, b = min, max
		case intervalle:
			var e1, e2 error
			a, e1 = valeur(debut)
			b, e2 = valeur(fin)
			if e1 != nil || e2 != nil {
				return 0, ErrCron
			}
		default:
			var err error
			if a, err = valeur(plage); err != nil {
				return 0, ErrCron
			}
			b = a
			if avecPas {
				b = max
			}
		}
		if a < min || b > max || a > b {
			return 0, ErrCron
		}
		for i := a; i <= b; i += pas {
			v |= 1 << i
		}
	}
	return v, nil
}

// nombre reads an unsigned decimal integer of 1 to 4 digits.
func nombre(s string) (int, error) {
	if s == "" || len(s) > 4 || strings.TrimLeft(s, "0123456789") != "" {
		return 0, ErrCron
	}
	return strconv.Atoi(s)
}

func (c cron) a(v uint64, i int) bool { return v&(1<<i) != 0 }

// jourPermis says whether the date fits (month, then day of month and day
// of week).
func (c cron) jourPermis(d time.Time) bool {
	if !c.a(c.mois, int(d.Month())) {
		return false
	}
	jm, js := c.a(c.jours, d.Day()), c.a(c.joursSemaine, int(d.Weekday()))
	if !c.joursLibres && !c.semaineLibre {
		return jm || js
	}
	return jm && js
}

// joursCherches bounds the search: five years cover a 29 February.
const joursCherches = 5*366 + 1

// prochaine returns the first deadline strictly after apres, in time zone
// loc (see Planif.Prochaine).
func (c cron) prochaine(apres time.Time, loc *time.Location) (time.Time, bool) {
	local := apres.In(loc)
	y, m, d := local.Date()
	for i := range joursCherches {
		jour := time.Date(y, m, d+i, 12, 0, 0, 0, time.UTC) // civil date only
		if !c.jourPermis(jour) {
			continue
		}
		for h := range 24 {
			if !c.a(c.heures, h) {
				continue
			}
			for mn := range 60 {
				if !c.a(c.minutes, mn) {
					continue
				}
				if t := instant(jour.Year(), jour.Month(), jour.Day(), h, mn, loc); t.After(apres) {
					return t, true
				}
			}
		}
	}
	return time.Time{}, false
}

// instant returns the instant of the given civil time in loc: nonexistent
// time, the first valid minute after; doubled time, its first occurrence.
func instant(y int, mo time.Month, d, h, mn int, loc *time.Location) time.Time {
	t := time.Date(y, mo, d, h, mn, 0, 0, loc)
	if civil(t) == [5]int{y, int(mo), d, h, mn} {
		// Doubled time: an earlier occurrence (one-hour gap, or half an hour in a
		// few time zones) is the first one.
		for _, ecart := range []time.Duration{time.Hour, 30 * time.Minute} {
			if p := t.Add(-ecart); civil(p) == civil(t) {
				return p
			}
		}
		return t
	}
	// Nonexistent time: the first minute whose civil time comes after the
	// one requested (the jump lasts a few hours at most).
	voulu := [5]int{y, int(mo), d, h, mn}
	for p := t.Add(-3 * time.Hour).Truncate(time.Minute); p.Before(t.Add(3 * time.Hour)); p = p.Add(time.Minute) {
		if plusTard(civil(p), voulu) {
			return p
		}
	}
	return t
}

// civil returns year, month, day, hour, minute of t in its time zone.
func civil(t time.Time) [5]int {
	y, m, d := t.Date()
	return [5]int{y, int(m), d, t.Hour(), t.Minute()}
}

// plusTard says whether a comes strictly after b.
func plusTard(a, b [5]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
