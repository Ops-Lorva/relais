package ui

import (
	"database/sql"
	"html/template"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // fuseaux embarqués : l'image n'a pas forcément /usr/share/zoneinfo

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Horloge et fuseau d'affichage, remplaçables par les tests. Les heures sont
// stockées en secondes Unix UTC et affichées dans le fuseau du conteneur (TZ).
var (
	maintenant = time.Now
	fuseau     = func() *time.Location { return time.Local }
)

// fonctions rend les fonctions offertes à tous les gabarits, liées à la
// langue : t et tn traduisent (voir i18n.T, i18n.TN), langue la rend.
func fonctions(langue string) template.FuncMap {
	return template.FuncMap{
		"t":        func(cle string, args ...any) string { return i18n.T(langue, cle, args...) },
		"tn":       func(cle string, n int, args ...any) string { return i18n.TN(langue, cle, n, args...) },
		"langue":   func() string { return langue },
		"depuis":   func(v any) string { return depuis(langue, v) },
		"date":     date,
		"taille":   func(v any) string { return taille(langue, v) },
		"cable":    cable,
		"estAdmin": estAdmin,
	}
}

// instant convertit une heure venue de la base ou du code ; 0, nil et
// NULL valent « jamais ».
func instant(v any) (time.Time, bool) {
	var s int64
	switch x := v.(type) {
	case int64:
		s = x
	case int:
		s = int64(x)
	case *int64:
		if x == nil {
			return time.Time{}, false
		}
		s = *x
	case sql.NullInt64:
		if !x.Valid {
			return time.Time{}, false
		}
		s = x.Int64
	case time.Time:
		return x.In(fuseau()), !x.IsZero()
	case *time.Time:
		if x == nil || x.IsZero() {
			return time.Time{}, false
		}
		return x.In(fuseau()), true
	default:
		return time.Time{}, false
	}
	if s == 0 {
		return time.Time{}, false
	}
	return time.Unix(s, 0).In(fuseau()), true
}

// depuis rend une heure relative : « à l'instant », « il y a 4 s »,
// « il y a 2 h », « hier 17:02 », « 24/11 10:15 », « jamais » (en français).
func depuis(langue string, v any) string {
	t, ok := instant(v)
	if !ok {
		return i18n.T(langue, "ui.time.never")
	}
	now := maintenant().In(fuseau())
	d := now.Sub(t)
	switch {
	case d < 3*time.Second:
		return i18n.T(langue, "ui.time.now")
	case d < time.Minute:
		return i18n.T(langue, "ui.time.seconds", int(d/time.Second))
	case d < time.Hour:
		return i18n.T(langue, "ui.time.minutes", int(d/time.Minute))
	case memeJour(t, now):
		return i18n.T(langue, "ui.time.hours", int(d/time.Hour))
	case memeJour(t, now.AddDate(0, 0, -1)):
		return i18n.T(langue, "ui.time.yesterday", t.Format("15:04"))
	case t.Year() == now.Year():
		return t.Format("02/01 15:04")
	}
	return t.Format("02/01/2006 15:04")
}

func memeJour(a, b time.Time) bool {
	ya, ma, da := a.Date()
	yb, mb, db := b.Date()
	return ya == yb && ma == mb && da == db
}

// date rend « 02/12 09:44 », ou « — » sans heure.
func date(v any) string {
	t, ok := instant(v)
	if !ok {
		return "—"
	}
	return t.Format("02/01 15:04")
}

// taille rend une taille en octets lisible : « 900 o », « 1,6 Go »,
// « 512 Mo » (en français).
func taille(langue string, v any) string {
	var n int64
	switch x := v.(type) {
	case int64:
		n = x
	case int:
		n = int64(x)
	case sql.NullInt64:
		n = x.Int64
	}
	if n < 1024 {
		return i18n.T(langue, "ui.size.b", n)
	}
	val := float64(n)
	unite := ""
	for _, u := range []string{"ui.size.kb", "ui.size.mb", "ui.size.gb", "ui.size.tb"} {
		val /= 1024
		unite = u
		if val < 1024 {
			break
		}
	}
	s := strconv.FormatFloat(val, 'f', 0, 64)
	if val < 10 {
		s = strings.TrimSuffix(strconv.FormatFloat(val, 'f', 1, 64), ".0")
	}
	return i18n.T(langue, unite, strings.Replace(s, ".", i18n.T(langue, "ui.number.decimal"), 1))
}

// cable rend la classe CSS de l'icône d'un port console.
func cable(etat string) string {
	switch etat {
	case "repond":
		return "on"
	case "muet":
		return "idle"
	}
	return "none"
}

func estAdmin(u *app.Utilisateur) bool { return u.EstAdmin() }
