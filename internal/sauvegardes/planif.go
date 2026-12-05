package sauvegardes

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rythmes de la planification des sauvegardes.
const (
	RythmeJamais  = "jamais"
	RythmeHeure   = "heure"   // toutes les heures, à la minute 00
	Rythme6h      = "6h"      // toutes les 6 h à partir de Heure
	Rythme12h     = "12h"     // toutes les 12 h à partir de Heure
	RythmeJour    = "jour"    // chaque jour à Heure
	RythmeSemaine = "semaine" // chaque semaine, Jour à Heure
	RythmeCron    = "cron"    // expression Cron
)

// Rythmes est la liste des rythmes, dans l'ordre du formulaire.
var Rythmes = []string{RythmeJamais, RythmeHeure, Rythme6h, Rythme12h, RythmeJour, RythmeSemaine, RythmeCron}

// Planif est la planification des sauvegardes du hub (réglage
// sauvegarde_planif, JSON), calculée dans le fuseau du hub (reglages.Fuseau). Seuls les
// champs du rythme comptent : Heure « HH:MM » (6h, 12h, jour, semaine),
// Jour 0 (dimanche) à 6 (semaine), Cron (cron).
type Planif struct {
	Rythme string `json:"rythme"`
	Heure  string `json:"heure,omitempty"`
	Jour   int    `json:"jour,omitempty"`
	Cron   string `json:"cron,omitempty"`
}

// PlanifDefaut : chaque jour à 03:00 (l'ancien défaut était 24 h).
var PlanifDefaut = Planif{Rythme: RythmeJour, Heure: "03:00"}

// ErrPlanif : planification invalide.
var ErrPlanif = errors.New("sauvegardes: planification invalide")

// nettoyer ne garde que les champs du rythme (Cron sans espaces de bord).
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

// lireHeure lit « HH:MM ».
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

// cron rend l'expression équivalente au rythme (RythmeJamais : ok faux).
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

// Valider contrôle la planification.
func (p Planif) Valider() error {
	_, _, err := p.nettoyer().cron()
	return err
}

// Prochaine rend la première échéance strictement après apres, dans le
// fuseau loc ; faux pour « Jamais », une planification invalide, ou sans
// échéance dans les cinq ans (31 février…). Heure inexistante (passage à
// l'heure d'été) : première minute valide après ; heure doublée (retour à
// l'heure d'hiver) : sa première occurrence seulement.
func (p Planif) Prochaine(apres time.Time, loc *time.Location) (time.Time, bool) {
	c, ok, err := p.nettoyer().cron()
	if !ok || err != nil {
		return time.Time{}, false
	}
	return c.prochaine(apres, loc)
}

// planifDepuisIntervalle traduit l'intervalle en heures de la 0.6 comme
// la migration 750 (hub dont la base n'a pas de sauvegarde_planif) : un
// diviseur de 24 garde son rythme exact, un multiple de 24 devient « tous
// les k jours » à 03:00, toute autre valeur le rythme pris en charge le
// plus proche qui n'espace jamais davantage (table dans la migration).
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
		// 2, 3 et 4 divisent 24 ; 5 prend 4.
		return Planif{Rythme: RythmeCron, Cron: fmt.Sprintf("0 */%d * * *", min(h, 4))}
	}
	return Planif{Rythme: RythmeHeure}
}

// Expression cron à 5 champs : minute (0–59), heure (0–23), jour du mois
// (1–31), mois (1–12), jour de la semaine (0–7, 0 et 7 = dimanche).
// Chaque champ est une liste « , » d'éléments « * », « n », « a-b »,
// « */p », « a-b/p » ou « n/p » (de n à la fin). Jour du mois et jour de la
// semaine tous deux restreints (ne commençant pas par « * ») : l'un OU
// l'autre suffit ; sinon les deux. Mois et jours de la semaine s'écrivent
// aussi par leur nom anglais à trois lettres (jan, mon…), casse libre ;
// l'expression peut être un alias (aliasCron).

// longueurCronMax borne l'expression analysée.
const longueurCronMax = 100

// cron est une expression analysée : un bit par valeur permise.
type cron struct {
	minutes, heures, jours, mois, joursSemaine uint64
	joursLibres, semaineLibre                  bool // champ commençant par « * »
}

// ErrCron : expression cron invalide.
var ErrCron = errors.New("sauvegardes: expression cron invalide")

// aliasCron sont les alias de cron et leur expression.
var aliasCron = map[string]string{
	"@hourly":   "0 * * * *",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@weekly":   "0 0 * * 0",
	"@monthly":  "0 0 1 * *",
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
}

// Noms des mois (1 à 12) et des jours de la semaine (0 = dimanche).
var (
	nomsMois    = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	nomsSemaine = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
)

// AnalyserCron analyse une expression cron à 5 champs, ou un alias.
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
	// noms[i] : premier nom vaut premiere.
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

// analyserChamp rend les valeurs permises d'un champ, entre min et max ;
// noms (le premier valant premiere) s'écrivent à la place des nombres,
// pas dans le pas.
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

// nombre lit un entier décimal de 1 à 4 chiffres, sans signe.
func nombre(s string) (int, error) {
	if s == "" || len(s) > 4 || strings.TrimLeft(s, "0123456789") != "" {
		return 0, ErrCron
	}
	return strconv.Atoi(s)
}

func (c cron) a(v uint64, i int) bool { return v&(1<<i) != 0 }

// jourPermis dit si la date convient (mois, puis jour du mois et jour de
// la semaine).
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

// joursCherches borne la recherche : cinq ans couvrent un 29 février.
const joursCherches = 5*366 + 1

// prochaine rend la première échéance strictement après apres, dans le
// fuseau loc (voir Planif.Prochaine).
func (c cron) prochaine(apres time.Time, loc *time.Location) (time.Time, bool) {
	local := apres.In(loc)
	y, m, d := local.Date()
	for i := range joursCherches {
		jour := time.Date(y, m, d+i, 12, 0, 0, 0, time.UTC) // date civile seule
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

// instant rend l'instant de l'heure civile donnée dans loc : heure
// inexistante, la première minute valide après ; heure doublée, sa
// première occurrence.
func instant(y int, mo time.Month, d, h, mn int, loc *time.Location) time.Time {
	t := time.Date(y, mo, d, h, mn, 0, 0, loc)
	if civil(t) == [5]int{y, int(mo), d, h, mn} {
		// Heure doublée : une occurrence plus tôt (écart d'une heure, ou
		// d'une demi-heure dans quelques fuseaux) est la première.
		for _, ecart := range []time.Duration{time.Hour, 30 * time.Minute} {
			if p := t.Add(-ecart); civil(p) == civil(t) {
				return p
			}
		}
		return t
	}
	// Heure inexistante : la première minute dont l'heure civile vient
	// après celle demandée (le saut dure au plus quelques heures).
	voulu := [5]int{y, int(mo), d, h, mn}
	for p := t.Add(-3 * time.Hour).Truncate(time.Minute); p.Before(t.Add(3 * time.Hour)); p = p.Add(time.Minute) {
		if plusTard(civil(p), voulu) {
			return p
		}
	}
	return t
}

// civil rend année, mois, jour, heure, minute de t dans son fuseau.
func civil(t time.Time) [5]int {
	y, m, d := t.Date()
	return [5]int{y, int(m), d, t.Hour(), t.Minute()}
}

// plusTard dit si a vient strictement après b.
func plusTard(a, b [5]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
