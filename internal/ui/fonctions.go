package ui

import (
	"database/sql"
	"fmt"
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	_ "time/tzdata" // fuseaux embarqués : l'image n'a pas forcément /usr/share/zoneinfo

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/statique"
)

// Horloge et fuseau d'affichage, remplaçables par les tests. Les heures sont
// stockées en secondes Unix UTC et affichées dans le fuseau du hub
// (FixerFuseau), à défaut dans celui du conteneur (TZ).
var (
	maintenant = time.Now
	fuseau     = FuseauAffiche
)

var fuseauHub atomic.Pointer[time.Location]

// FixerFuseau fixe le fuseau d'affichage des heures : celui des réglages
// du hub (reglages.Fuseau), qui date aussi les fichiers produits.
func FixerFuseau(loc *time.Location) {
	if loc != nil {
		fuseauHub.Store(loc)
	}
}

// FuseauAffiche rend le fuseau d'affichage des heures.
func FuseauAffiche() *time.Location {
	if loc := fuseauHub.Load(); loc != nil {
		return loc
	}
	return time.Local
}

// fonctions rend les fonctions offertes à tous les gabarits, liées à la
// langue : t et tn traduisent (voir i18n.T, i18n.TN), langue la rend.
func fonctions(langue string) template.FuncMap {
	return template.FuncMap{
		"t":        func(cle string, args ...any) string { return i18n.T(langue, cle, args...) },
		"tn":       func(cle string, n int, args ...any) string { return i18n.TN(langue, cle, n, args...) },
		"langue":   func() string { return langue },
		"statique": statique.Adresse,
		"depuis":   func(v any) string { return depuis(langue, v) },
		"date":     date,
		"taille":   func(v any) string { return taille(langue, v) },
		"cable":    cable,
		"estAdmin": estAdmin,
		"peut":     peut,
		"sousnav":  sousnavReglages,
		"avec":     avec,
		// empreinteCourte : gabarit « empreinte » (composants.html).
		"empreinteCourte": empreinteCourte,
	}
}

// empreinteCourte tronque une empreinte SSH au milieu pour un tableau ou
// une carte étroite : 18 premiers caractères (« SHA256: » et 11 de plus),
// « … », 5 derniers.
func empreinteCourte(e string) string {
	r := []rune(e)
	if len(r) <= 18+1+5 {
		return e
	}
	return string(r[:18]) + "…" + string(r[len(r)-5:])
}

// parametres sont les seuls paramètres d'adresse que avec garde ou pose ;
// tout autre paramètre de l'adresse courante est laissé de côté.
var parametres = map[string]bool{
	"a": true, "b": true, "c": true, "code": true, "cron": true, "d": true, "device": true,
	"done": true, "e": true, "f": true, "k": true, "o": true, "p": true,
	"page": true, "path": true, "q": true, "r": true, "retired": true, "run": true, "s": true,
	"script": true, "sel": true, "side": true, "site": true, "state": true, "t": true, "user": true, "v": true,
}

// Avec est la fonction de gabarit avec, pour le code d'une page.
func Avec(u *url.URL, paires ...any) (string, error) { return avec(u, paires...) }

// avec rend l'adresse u (chemin et paramètres connus) où chaque paire
// nom, valeur est posée ; une valeur vide ou nil retire le paramètre. Les
// valeurs sont encodées ; un chemin qui ne commence pas par un seul « / »
// devient « / ».
func avec(u *url.URL, paires ...any) (string, error) {
	if len(paires)%2 != 0 {
		return "", fmt.Errorf("avec : paire incomplète")
	}
	q := url.Values{}
	chemin := "/"
	if u != nil {
		for k, v := range u.Query() {
			if parametres[k] && len(v) > 0 {
				q.Set(k, v[0])
			}
		}
		if p := u.Path; strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, `\`) {
			chemin = p
		}
	}
	for i := 0; i < len(paires); i += 2 {
		nom, ok := paires[i].(string)
		if !ok || !parametres[nom] {
			return "", fmt.Errorf("avec : paramètre %v hors liste", paires[i])
		}
		v := ""
		if paires[i+1] != nil {
			v = fmt.Sprint(paires[i+1])
		}
		if v == "" {
			q.Del(nom)
		} else {
			q.Set(nom, v)
		}
	}
	s := (&url.URL{Path: chemin}).EscapedPath()
	if e := q.Encode(); e != "" {
		s += "?" + e
	}
	return s, nil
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

// peut dit si u a l'un des droits (codes d'internal/droits).
func peut(u *app.Utilisateur, codes ...string) bool { return u.PeutUn(codes...) }

// pagesReglages donne, dans l'ordre de la sous-navigation, le droit que
// demande chaque page des Réglages.
var pagesReglages = []struct{ Cle, URL, Droit string }{
	{"devices", "/settings/devices", droits.ReglagesGerer},
	{"network", "/settings/network", droits.ReglagesGerer},
	{"users", "/settings/users", droits.UtilisateursGerer},
	{"notifications", "/settings/notifications", droits.ReglagesGerer},
	{"sources", "/settings/sources", droits.ScriptsGerer},
	{"models", "/settings/models", droits.ReglagesGerer},
	{"data", "/settings/data", droits.ReglagesGerer},
}

// SousnavReglages est ce que reçoit le gabarit « sousnav-reglages » : la
// page courante et les pages ouvertes au compte.
type SousnavReglages struct {
	Cle   string
	Pages map[string]bool
}

// Flotte, Hub disent si un groupe de la sous-navigation a une page.
func (s SousnavReglages) Flotte() bool { return s.Pages["devices"] || s.Pages["network"] }
func (s SousnavReglages) Hub() bool {
	return s.Pages["users"] || s.Pages["notifications"] || s.Pages["sources"] || s.Pages["models"] || s.Pages["data"]
}

func sousnavReglages(u *app.Utilisateur, cle string) SousnavReglages {
	s := SousnavReglages{Cle: cle, Pages: map[string]bool{}}
	for _, p := range pagesReglages {
		s.Pages[p.Cle] = u.Peut(p.Droit)
	}
	return s
}

// entreeReglages rend la première page des Réglages ouverte à u, vide
// s'il n'en a aucune.
func entreeReglages(u *app.Utilisateur) string {
	for _, p := range pagesReglages {
		if u.Peut(p.Droit) {
			return p.URL
		}
	}
	return ""
}
