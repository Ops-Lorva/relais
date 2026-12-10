// Package i18n translates the hub's strings. Each package embeds its
// catalogs, one flat JSON file per subject and per language
// (i18n/<langue>/<sujet>.json), and registers them in an init. The keys
// are in English, dotted (devices.list.title); the parameters are written
// {0}, {1}…; a plural has two keys, cle.one and cle.other.
package i18n

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Langues are the offered languages, in display order.
var Langues = []string{"fr", "en", "es"}

// Defaut is the language of a visitor whose browser asks for none of
// ours.
const Defaut = "en"

// registre carries the catalogs and the keys found in the templates.
type registre struct {
	mu       sync.RWMutex
	chaines  map[string]map[string]string // language → key → text
	origines map[string]map[string]string // language → key → file, for duplicates
	vues     map[string]bool
}

func nouveauRegistre() *registre {
	r := &registre{
		chaines:  map[string]map[string]string{},
		origines: map[string]map[string]string{},
		vues:     map[string]bool{},
	}
	for _, l := range Langues {
		r.chaines[l] = map[string]string{}
		r.origines[l] = map[string]string{}
	}
	return r
}

var global = nouveauRegistre()

// Enregistrer reads dossier/<langue>/*.json for each language. Panics on
// invalid JSON or a duplicate key: the catalogs are embedded, an error is
// a bug.
func Enregistrer(fsys fs.FS, dossier string) { global.enregistrer(fsys, dossier) }

func (r *registre) enregistrer(fsys fs.FS, dossier string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range Langues {
		fichiers, err := fs.Glob(fsys, path.Join(dossier, l, "*.json"))
		if err != nil {
			panic(fmt.Sprintf("i18n: %s/%s : %v", dossier, l, err))
		}
		for _, f := range fichiers {
			b, err := fs.ReadFile(fsys, f)
			if err != nil {
				panic(fmt.Sprintf("i18n: %s : %v", f, err))
			}
			var m map[string]string
			if err := json.Unmarshal(b, &m); err != nil {
				panic(fmt.Sprintf("i18n: %s : %v", f, err))
			}
			for cle, texte := range m {
				if avant, ok := r.origines[l][cle]; ok {
					panic(fmt.Sprintf("i18n: clé %q en double (%s, %s)", cle, avant, f))
				}
				r.chaines[l][cle] = texte
				r.origines[l][cle] = f
			}
		}
	}
}

// T translates cle into the language and replaces {0}, {1}… with args; a
// missing key returns the key itself.
func T(langue, cle string, args ...any) string { return global.t(langue, cle, args...) }

// TN translates a plural: cle.one or cle.other according to n and the
// language; {0} is n, the args follow as {1}, {2}…
func TN(langue, cle string, n int, args ...any) string { return global.tn(langue, cle, n, args...) }

// TC translates into the context's language.
func TC(ctx context.Context, cle string, args ...any) string {
	return global.t(LangueDe(ctx), cle, args...)
}

func (r *registre) t(langue, cle string, args ...any) string {
	r.mu.RLock()
	texte, ok := r.chaines[langue][cle]
	r.mu.RUnlock()
	if !ok {
		return cle
	}
	return remplacer(texte, args)
}

func (r *registre) tn(langue, cle string, n int, args ...any) string {
	return r.t(langue, cle+"."+categorie(langue, n), append([]any{n}, args...)...)
}

func remplacer(texte string, args []any) string {
	if len(args) == 0 || !strings.Contains(texte, "{") {
		return texte
	}
	paires := make([]string, 0, 2*len(args))
	for i, a := range args {
		paires = append(paires, "{"+strconv.Itoa(i)+"}", fmt.Sprint(a))
	}
	return strings.NewReplacer(paires...).Replace(texte)
}

type cleContexte struct{}

// AvecLangue returns ctx carrying the language.
func AvecLangue(ctx context.Context, langue string) context.Context {
	return context.WithValue(ctx, cleContexte{}, langue)
}

// LangueDe returns the context's language, or Defaut if it is missing or
// unknown.
func LangueDe(ctx context.Context) string {
	if l, ok := ctx.Value(cleContexte{}).(string); ok && slices.Contains(Langues, l) {
		return l
	}
	return Defaut
}

// Negocier chooses a language from an Accept-Language header: the
// best-rated of our languages, by prefix (es-MX counts as es); Defaut
// otherwise.
func Negocier(acceptLanguage string) string {
	meilleure, meilleurQ := Defaut, 0.0
	for _, partie := range strings.Split(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(partie, ";")
		tag = strings.ToLower(strings.TrimSpace(tag))
		tag, _, _ = strings.Cut(tag, "-")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				continue
			}
			q = f
		}
		if q > meilleurQ && slices.Contains(Langues, tag) {
			meilleure, meilleurQ = tag, q
		}
	}
	return meilleure
}

// Manquantes returns, per language, the keys present in another language
// but missing from this one, sorted. A complete language does not appear.
func Manquantes() map[string][]string { return global.manquantes() }

func (r *registre) manquantes() map[string][]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	toutes := map[string]bool{}
	for _, m := range r.chaines {
		for cle := range m {
			toutes[cle] = true
		}
	}
	res := map[string][]string{}
	for _, l := range Langues {
		for cle := range toutes {
			if _, ok := r.chaines[l][cle]; !ok {
				res[l] = append(res[l], cle)
			}
		}
		slices.Sort(res[l])
	}
	for l, cles := range res {
		if len(cles) == 0 {
			delete(res, l)
		}
	}
	return res
}

// Connue says whether the key exists in at least one language, as is or
// as a plural (cle.other).
func Connue(cle string) bool { return global.connue(cle) }

func (r *registre) connue(cle string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, m := range r.chaines {
		if _, ok := m[cle]; ok {
			return true
		}
		if _, ok := m[cle+".other"]; ok {
			return true
		}
	}
	return false
}

// NoterUtilisee records a key used by a template; ui.Analyser calls it
// for each {{t "…"}} and {{tn "…"}}.
func NoterUtilisee(cle string) { global.noterUtilisee(cle) }

func (r *registre) noterUtilisee(cle string) {
	r.mu.Lock()
	r.vues[cle] = true
	r.mu.Unlock()
}

// Utilisees returns the keys found in the templates, sorted.
func Utilisees() []string { return global.utilisees() }

func (r *registre) utilisees() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cles := make([]string, 0, len(r.vues))
	for c := range r.vues {
		cles = append(cles, c)
	}
	slices.Sort(cles)
	return cles
}
