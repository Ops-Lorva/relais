// Package i18n traduit les chaînes du hub. Chaque paquet embarque ses
// catalogues, un fichier JSON plat par sujet et par langue
// (i18n/<langue>/<sujet>.json), et les enregistre dans un init. Les clés
// sont en anglais, pointées (devices.list.title) ; les paramètres s'écrivent
// {0}, {1}… ; un pluriel a deux clés, cle.one et cle.other.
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

// Langues sont les langues proposées, dans l'ordre d'affichage.
var Langues = []string{"fr", "en", "es"}

// Defaut est la langue d'un visiteur dont le navigateur n'en demande
// aucune des nôtres.
const Defaut = "en"

// registre porte les catalogues et les clés relevées dans les gabarits.
type registre struct {
	mu       sync.RWMutex
	chaines  map[string]map[string]string // langue → clé → texte
	origines map[string]map[string]string // langue → clé → fichier, pour les doublons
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

// Enregistrer lit dossier/<langue>/*.json pour chaque langue. Panique sur
// JSON invalide ou clé en double : les catalogues sont embarqués, une
// erreur est un bug.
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

// T traduit cle dans la langue et remplace {0}, {1}… par args ; une clé
// absente rend la clé elle-même.
func T(langue, cle string, args ...any) string { return global.t(langue, cle, args...) }

// TN traduit un pluriel : cle.one ou cle.other selon n et la langue ;
// {0} vaut n, les args suivent en {1}, {2}…
func TN(langue, cle string, n int, args ...any) string { return global.tn(langue, cle, n, args...) }

// TC traduit dans la langue du contexte.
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

// AvecLangue rend ctx portant la langue.
func AvecLangue(ctx context.Context, langue string) context.Context {
	return context.WithValue(ctx, cleContexte{}, langue)
}

// LangueDe rend la langue du contexte, ou Defaut si elle est absente ou
// inconnue.
func LangueDe(ctx context.Context) string {
	if l, ok := ctx.Value(cleContexte{}).(string); ok && slices.Contains(Langues, l) {
		return l
	}
	return Defaut
}

// Negocier choisit une langue d'après un en-tête Accept-Language : la
// mieux notée de nos langues, par préfixe (es-MX vaut es) ; Defaut sinon.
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

// Manquantes rend, par langue, les clés présentes dans une autre langue
// mais absentes de celle-ci, triées. Une langue complète n'y figure pas.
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

// Connue dit si la clé existe dans une langue au moins, telle quelle ou
// comme pluriel (cle.other).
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

// NoterUtilisee relève une clé utilisée par un gabarit ; ui.Analyser
// l'appelle pour chaque {{t "…"}} et {{tn "…"}}.
func NoterUtilisee(cle string) { global.noterUtilisee(cle) }

func (r *registre) noterUtilisee(cle string) {
	r.mu.Lock()
	r.vues[cle] = true
	r.mu.Unlock()
}

// Utilisees rend les clés relevées dans les gabarits, triées.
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
