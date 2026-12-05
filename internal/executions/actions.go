package executions

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Actions de maintenance de l'onglet Terminal (refonte 0.7, décision 3) :
// Sauvegarder la configuration (script de rôle sauvegarde-config), Mettre
// à jour l'IOS (scripts publiés vers le boîtier qui ont un paramètre image
// de type fichier, décision 13) et Lancer un script, sur la connexion
// ouverte dans le terminal. Panneau à droite (?side=save|ios|run|form&s=),
// ligne de résultat au-dessus du terminal (?exec=). Mêmes règles que le
// lancement depuis la page des scripts : élévation pour un script
// sensible, secret du coffre vers une connexion déclarée seulement.

// Actions est ce que l'onglet Terminal insère : barre d'actions, panneau
// et ligne de résultat, déjà rendus.
type Actions struct {
	Barre, Panneau, Resultat template.HTML
	// Formulaire : le panneau porte un formulaire généré (execution.js).
	Formulaire bool
}

// PageTerminal rend l'onglet Terminal avec les actions données (refus
// d'un lancement : code HTTP et message) ; branchée par console.
type PageTerminal func(w http.ResponseWriter, r *http.Request, a Actions, code int, message string)

var (
	terminauxMu sync.Mutex
	terminaux   = map[*app.Deps]PageTerminal{}
)

// BrancherTerminal donne la page qui montre un lancement refusé depuis le
// terminal (formulaire réaffiché avec ses erreurs).
func BrancherTerminal(d *app.Deps, f PageTerminal) {
	terminauxMu.Lock()
	defer terminauxMu.Unlock()
	terminaux[d] = f
}

func pageTerminalDe(d *app.Deps) PageTerminal {
	terminauxMu.Lock()
	defer terminauxMu.Unlock()
	return terminaux[d]
}

// Valeurs de side et noms d'action (POST /devices/{id}/terminal/{action}).
const (
	actionSauver  = "save"
	actionIOS     = "ios"
	actionLancer  = "run"
	coteForm      = "form"
	cShell        = "shell"
	paramImage    = "image"
	rechercheMax  = 100
	scriptsMontre = 50
)

// cible est la connexion du terminal : Valeur vide pour le shell.
type cible struct {
	C, Valeur, Nom, Type string
}

func (c cible) shell() bool { return c.Type == cShell }

// cibleDe rend la connexion de paramètre c du boîtier : « shell »,
// « console1 », « ssh:192.0.2.10 » ; ok est faux si elle n'est pas au
// boîtier (inconnue, retirée).
func cibleDe(ctx context.Context, d *app.Deps, boitierID int64, c string) (cible, bool, error) {
	if c == cShell {
		return cible{C: c, Nom: i18n.TC(ctx, "executions.terminal.shell"), Type: cShell}, true, nil
	}
	l, err := connexions.Liste(ctx, d, boitierID)
	if err != nil {
		return cible{}, false, err
	}
	for _, x := range l {
		v := x.Valeur
		if x.Type == "console" {
			v = strings.TrimPrefix(x.Valeur, "console:")
		}
		if v == c && c != "" {
			return cible{C: c, Valeur: x.Valeur, Nom: x.Nom, Type: x.Type}, true, nil
		}
	}
	return cible{}, false, nil
}

// adresse rend /devices/{id}/terminal[/action]?… avec les paramètres
// donnés (paires nom, valeur ; valeur vide omise), encodés.
func adresse(boitierID int64, action string, paires ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(paires); i += 2 {
		if paires[i+1] != "" {
			q.Set(paires[i], paires[i+1])
		}
	}
	s := "/devices/" + itoa(boitierID) + "/terminal"
	if action != "" {
		s += "/" + action
	}
	if e := q.Encode(); e != "" {
		s += "?" + e
	}
	return s
}

// besoinConnexion dit si le script vise un équipement (console ou réseau).
func besoinConnexion(m manifeste.Manifeste) bool {
	return slices.Contains(m.Besoin, "equipement") || slices.Contains(m.Besoin, "console")
}

// pourCible dit si « Lancer un script » propose s sur la connexion : sur
// le shell, les scripts sans connexion ; sur une console ou une adresse,
// ceux qui la visent.
func pourCible(s script, x cible) bool {
	if x.shell() {
		return !besoinConnexion(s.m)
	}
	return slices.Contains(s.m.Besoin, "equipement") || (x.Type == "console" && slices.Contains(s.m.Besoin, "console"))
}

// aImage dit si le script a un paramètre image de type fichier.
func aImage(s script) bool {
	return slices.ContainsFunc(s.m.Parametres, func(p manifeste.Parametre) bool { return p.ID == paramImage && p.Type == "fichier" })
}

// scriptsPublies rend les scripts signés publiés vers le boîtier qui
// passent garder, par nom.
func (h *hub) scriptsPublies(ctx context.Context, boitierID int64, garder func(script) bool) ([]script, error) {
	publies, err := publication.Liste(ctx, h.d, boitierID)
	if errors.Is(err, publication.ErrBoitierInconnu) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l []script
	for _, p := range publies {
		s, err := scannerScript(h.d.DB.QueryRowContext(ctx, requeteScripts+` AND s.slug = ? AND s.version = ? ORDER BY s.id DESC LIMIT 1`, p.Slug, p.Version))
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			log.Printf("executions: script %s@%s : %v", p.Slug, p.Version, err)
			continue
		}
		if garder(s) && !slices.ContainsFunc(l, func(x script) bool { return x.ID == s.ID }) {
			l = append(l, s)
		}
	}
	slices.SortFunc(l, func(a, b script) int { return strings.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)) })
	return l, nil
}

// scriptsIOS rend les scripts de « Mettre à jour l'IOS ».
func (h *hub) scriptsIOS(ctx context.Context, boitierID int64) ([]script, error) {
	return h.scriptsPublies(ctx, boitierID, aImage)
}

// scriptsLancer rend les scripts signés que « Lancer un script » propose
// sur la connexion, filtrés par q (nom ou slug).
func scriptsLancer(ctx context.Context, d *app.Deps, x cible, q string) ([]script, error) {
	tous, err := scriptsSignes(ctx, d)
	if err != nil {
		return nil, err
	}
	q = strings.ToLower(q)
	var l []script
	for _, s := range tous {
		if !pourCible(s, x) {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(s.Nom), q) && !strings.Contains(strings.ToLower(s.Slug), q) {
			continue
		}
		// Une ligne par script : sa plus haute version signée.
		if i := slices.IndexFunc(l, func(x script) bool { return x.Slug == s.Slug }); i >= 0 {
			if manifeste.ComparerVersions(s.Version, l[i].Version) > 0 {
				l[i] = s
			}
			continue
		}
		l = append(l, s)
	}
	return l, nil
}

// scriptDeLAction rend le script que l'action lance : rôle
// sauvegarde-config, script à image choisi par s, ou script s proposé sur
// la connexion. code : 404 (s hors liste), 409 (aucun script de rôle).
func (h *hub) scriptDeLAction(ctx context.Context, b boitier, action string, x cible, s string) (script, int, error) {
	switch action {
	case actionSauver:
		id, err := ScriptDeRole(ctx, h.d, b.ID, manifeste.RoleSauvegardeConfig, "")
		if errors.Is(err, ErrAucunScript) {
			return script{}, http.StatusConflict, nil
		}
		if err != nil {
			return script{}, 0, err
		}
		sc, err := lireScript(ctx, h.d, id)
		return sc, 0, err
	case actionIOS:
		l, err := h.scriptsIOS(ctx, b.ID)
		if err != nil {
			return script{}, 0, err
		}
		if i := slices.IndexFunc(l, func(x script) bool { return itoa(x.ID) == s }); i >= 0 {
			return l[i], 0, nil
		}
	case actionLancer:
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return script{}, http.StatusNotFound, nil
		}
		sc, err := lireScript(ctx, h.d, id)
		if errors.Is(err, ErrIntrouvable) || (err == nil && !pourCible(sc, x)) {
			return script{}, http.StatusNotFound, nil
		}
		return sc, 0, err
	}
	return script{}, http.StatusNotFound, nil
}

// vueBarre est la donnée de terminal-barre.
type vueBarre struct {
	Shell, SansScripts          bool
	Sauver, IOS, Lancer, Outils string // adresses ; Sauver, IOS vides : désactivés
}

// vuePanneau est la donnée de terminal-cote.
type vuePanneau struct {
	Cote, Titre, Fermer string
	// Formulaire : Action (POST), Champs (Principaux visibles, Autres sous
	// « Plus d'options » pour save et ios), Caches (valeurs par défaut non
	// montrées), Elevation, Preparer (opération pour le client), Retour.
	Action           string
	Principaux       []champVue
	Autres           []champVue
	Caches           []champVue
	Elevation        bool
	Preparer, Retour string
	Message          string
	Rangement        string // save : « Site › Fichiers › Configurations »
	SansSite         bool
	// Choix du script : liste (run) ou sélecteur (ios, s'il y en a
	// plusieurs). Choix : GET vers l'onglet, c et side en champs cachés.
	Scripts      []scriptChoix
	Choix, C, Q  string
	ScriptChoisi string
}

type scriptChoix struct {
	ID       int64
	Nom, URL string
	On       bool
}

// ActionsDuTerminal rend les actions de l'onglet Terminal du boîtier
// boitierID pour la connexion c (déjà choisie par l'onglet), selon les
// paramètres side, s, q et exec de la requête. Rien hors ligne, ni sans
// hub monté, ni pour une connexion inconnue.
func ActionsDuTerminal(r *http.Request, d *app.Deps, boitierID int64, c string) (Actions, error) {
	h := hubDe(d)
	if h == nil {
		return Actions{}, nil
	}
	ctx := r.Context()
	b, err := h.lireBoitier(ctx, app.UtilisateurDe(ctx), boitierID)
	if errors.Is(err, ErrIntrouvable) {
		return Actions{}, nil
	}
	if err != nil {
		return Actions{}, err
	}
	x, ok, err := cibleDe(ctx, d, boitierID, c)
	if err != nil || !ok {
		return Actions{}, err
	}
	q := r.URL.Query()
	var a Actions
	if a.Resultat, err = h.resultat(r, b, x, q.Get("exec")); err != nil {
		return a, err
	}
	if !b.EnLigne {
		return a, nil
	}
	if a.Barre, err = h.barre(r, b, x); err != nil {
		return a, err
	}
	if b.SansScripts {
		return a, nil
	}
	var p *vuePanneau
	switch q.Get("side") {
	case actionSauver, actionIOS:
		p, err = h.panneauAction(r, b, x, q.Get("side"), q.Get("s"), nil, refus{})
	case actionLancer:
		p, err = h.panneauListe(r, b, x, q.Get("q"))
	case coteForm:
		var s script
		var code int
		if s, code, err = h.scriptDeLAction(ctx, b, actionLancer, x, q.Get("s")); err == nil && code == 0 {
			p, err = h.panneauFormulaire(r, b, x, actionLancer, s, nil, refus{})
		}
	}
	if err != nil || p == nil {
		return a, err
	}
	a.Formulaire = p.Action != ""
	a.Panneau, err = ui.Fragment(r, gabarits, "panneau", "terminal-cote", p)
	return a, err
}

// barre rend la barre d'actions.
func (h *hub) barre(r *http.Request, b boitier, x cible) (template.HTML, error) {
	ctx := r.Context()
	v := vueBarre{Shell: x.shell(), SansScripts: b.SansScripts, Lancer: adresse(b.ID, "", "c", x.C, "side", actionLancer)}
	if x.shell() {
		v.Outils = "/devices/" + itoa(b.ID) + "/tools"
	} else if !b.SansScripts {
		if _, err := ScriptDeRole(ctx, h.d, b.ID, manifeste.RoleSauvegardeConfig, ""); err == nil {
			v.Sauver = adresse(b.ID, "", "c", x.C, "side", actionSauver)
		} else if !errors.Is(err, ErrAucunScript) {
			return "", err
		}
		l, err := h.scriptsIOS(ctx, b.ID)
		if err != nil {
			return "", err
		}
		if len(l) > 0 {
			v.IOS = adresse(b.ID, "", "c", x.C, "side", actionIOS)
		}
	}
	return ui.Fragment(r, gabarits, "panneau", "terminal-barre", v)
}

// panneauListe rend le panneau « Lancer un script » : recherche et liste.
func (h *hub) panneauListe(r *http.Request, b boitier, x cible, q string) (*vuePanneau, error) {
	ctx := r.Context()
	if utf8.RuneCountInString(q) > rechercheMax {
		q = ""
	}
	q = strings.TrimSpace(q)
	l, err := scriptsLancer(ctx, h.d, x, q)
	if err != nil {
		return nil, err
	}
	p := &vuePanneau{Cote: actionLancer, Titre: i18n.TC(ctx, "executions.terminal.run_title", x.Nom), Fermer: adresse(b.ID, "", "c", x.C),
		Choix: adresse(b.ID, ""), C: x.C, Q: q}
	for i, s := range l {
		if i >= scriptsMontre {
			break
		}
		p.Scripts = append(p.Scripts, scriptChoix{ID: s.ID, Nom: s.Nom, URL: adresse(b.ID, "", "c", x.C, "side", coteForm, "s", itoa(s.ID))})
	}
	return p, nil
}

// panneauAction rend le panneau « Sauvegarder la configuration » ou
// « Mettre à jour l'IOS » (script choisi par s, ios-upgrade sinon, sinon le
// premier).
func (h *hub) panneauAction(r *http.Request, b boitier, x cible, action, s string, valeurs map[string][]string, rf refus) (*vuePanneau, error) {
	ctx := r.Context()
	if x.shell() {
		return nil, nil
	}
	var sc script
	var choix []script
	if action == actionSauver {
		var code int
		var err error
		if sc, code, err = h.scriptDeLAction(ctx, b, actionSauver, x, ""); err != nil || code != 0 {
			return nil, err
		}
	} else {
		l, err := h.scriptsIOS(ctx, b.ID)
		if err != nil || len(l) == 0 {
			return nil, err
		}
		i := slices.IndexFunc(l, func(y script) bool { return itoa(y.ID) == s })
		if i < 0 {
			i = max(slices.IndexFunc(l, func(y script) bool { return y.Slug == "ios-upgrade" }), 0)
		}
		sc, choix = l[i], l
	}
	p, err := h.panneauFormulaire(r, b, x, action, sc, valeurs, rf)
	if err != nil || p == nil {
		return p, err
	}
	if len(choix) > 1 {
		p.Choix, p.C, p.ScriptChoisi = adresse(b.ID, ""), x.C, itoa(sc.ID)
		for _, y := range choix {
			p.Scripts = append(p.Scripts, scriptChoix{ID: y.ID, Nom: y.Nom, On: y.ID == sc.ID})
		}
	}
	return p, nil
}

// panneauFormulaire rend le formulaire du script s sur la connexion du
// terminal (fixée : jamais un champ), avec les valeurs postées (mots de
// passe exceptés) et les erreurs d'un refus.
func (h *hub) panneauFormulaire(r *http.Request, b boitier, x cible, action string, s script, valeurs map[string][]string, rf refus) (*vuePanneau, error) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	listes, errListes := h.lireListes(ctx, b.ID, s.Slug, s.Version, s.m, b.EnLigne && !b.SansScripts)
	champs, _, err := h.champs(ctx, u, b, s.m, listes, x.Valeur)
	if err != nil {
		return nil, err
	}
	champs = slices.DeleteFunc(champs, func(c formulaire.Champ) bool { return c.ID == formulaire.ChampConnexion })
	vus, _ := habiller(ctx, champs, formulaire.AReafficher(champs, valeurs), errListes, rf)
	p := &vuePanneau{Cote: action, Fermer: adresse(b.ID, "", "c", x.C), Elevation: s.Sensible(), Message: rf.message}
	switch action {
	case actionSauver:
		p.Titre = i18n.TC(ctx, "executions.terminal.save_title", x.Nom)
		p.Action = adresse(b.ID, actionSauver, "c", x.C)
		p.SansSite = b.siteID == nil
		if !p.SansSite {
			p.Rangement = i18n.TC(ctx, "executions.terminal.filed_site", b.Site)
		}
	case actionIOS:
		p.Titre = i18n.TC(ctx, "executions.terminal.ios_title", x.Nom)
		p.Action = adresse(b.ID, actionIOS, "c", x.C, "s", itoa(s.ID))
	default:
		p.Titre = i18n.TC(ctx, "executions.terminal.form_title", s.Nom, x.Nom)
		p.Action = adresse(b.ID, actionLancer, "c", x.C, "s", itoa(s.ID))
		p.Retour = adresse(b.ID, "", "c", x.C, "side", actionLancer)
		p.Fermer = p.Retour
	}
	if s.Public == "client" {
		q := url.Values{"boitier": {itoa(b.ID)}, "script": {itoa(s.ID)}}
		if x.Valeur != "" {
			q.Set("connexion", x.Valeur)
		}
		p.Preparer = "/operations/new?" + q.Encode()
	}
	for _, c := range vus {
		switch {
		case action == actionLancer:
			p.Principaux = append(p.Principaux, c)
		case c.Type == formulaire.TypeDestination && c.Erreur == "":
			p.Caches = append(p.Caches, c)
		case c.Type == "identifiant" || c.Type == "fichier" || c.Type == "case" || c.Requis || c.Erreur != "":
			p.Principaux = append(p.Principaux, c)
		default:
			p.Autres = append(p.Autres, c)
		}
	}
	return p, nil
}

// actionTerminal sert POST /devices/{id}/terminal/{save|ios|run}?c=&s= :
// lance le script de l'action sur la connexion c du terminal (jamais une
// connexion postée), sous élévation si le script est sensible, puis
// revient au terminal avec la ligne de résultat (?exec=). Une connexion
// ou un script hors de l'onglet rend 404 ; sans script de sauvegarde
// publié, 409.
func (h *hub) actionTerminal(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	action := r.PathValue("action")
	q := r.URL.Query()
	x, ok, err := cibleDe(ctx, h.d, b.ID, q.Get("c"))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok || (x.shell() && action != actionLancer) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.connection"))
		return
	}
	s, code, err := h.scriptDeLAction(ctx, b, action, x, q.Get("s"))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if code == http.StatusConflict {
		ui.Erreur(w, r, code, i18n.TC(ctx, "executions.terminal.no_role"))
		return
	}
	if code != 0 {
		ui.Erreur(w, r, code, i18n.TC(ctx, "executions.error.script_not_found"))
		return
	}
	lancer := func(w http.ResponseWriter, r *http.Request) { h.lancerDepuisTerminal(w, r, b, x, action, s) }
	if s.Sensible() || h.fichierSensiblePoste(r, s) {
		auth.ExigerElevation(h.d, lancer)(w, r)
		return
	}
	lancer(w, r)
}

func (h *hub) lancerDepuisTerminal(w http.ResponseWriter, r *http.Request, b boitier, x cible, action string, s script) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		h.refuserTerminal(w, r, b, x, action, s, nil, refus{code: http.StatusBadRequest, message: i18n.TC(ctx, "executions.error.form")})
		return
	}
	valeurs := valeursPostees(r)
	delete(valeurs, formulaire.ChampConnexion)
	if x.Valeur != "" {
		valeurs[formulaire.ChampConnexion] = []string{x.Valeur}
	}
	id, rf, err := h.executerLancement(r, b, s, valeurs)
	switch {
	case err != nil:
		erreurInterne(w, r, err)
	case rf != nil:
		h.refuserTerminal(w, r, b, x, action, s, valeurs, *rf)
	default:
		http.Redirect(w, r, adresse(b.ID, "", "c", x.C, "exec", id), http.StatusSeeOther)
	}
}

// refuserTerminal remontre l'onglet Terminal, panneau rouvert avec les
// valeurs postées et les erreurs ; sans onglet branché, page d'erreur.
func (h *hub) refuserTerminal(w http.ResponseWriter, r *http.Request, b boitier, x cible, action string, s script, valeurs map[string][]string, rf refus) {
	if rf.code == 0 {
		rf.code = http.StatusUnprocessableEntity
	}
	page := pageTerminalDe(h.d)
	var p *vuePanneau
	var err error
	if page != nil {
		if action == actionLancer {
			p, err = h.panneauFormulaire(r, b, x, action, s, valeurs, rf)
		} else {
			p, err = h.panneauAction(r, b, x, action, itoa(s.ID), valeurs, rf)
		}
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if p == nil {
		ui.Erreur(w, r, rf.code, rf.message)
		return
	}
	a := Actions{Formulaire: true}
	if a.Barre, err = h.barre(r, b, x); err == nil {
		a.Panneau, err = ui.Fragment(r, gabarits, "panneau", "terminal-cote", p)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	page(w, r, a, rf.code, rf.message)
}

// vueResultat est la donnée de terminal-resultat.
type vueResultat struct {
	ID, Etat, Script, Connexion string
	Sauvegarde                  bool
	Fichiers                    []fichierRange
	SiteID                      int64
	Site                        string
	Fermer, Suivre, Flux        string
}

// fichierRange est une configuration déposée par l'exécution : rangée
// dans le site (FichierID), ou restée attachée à l'exécution (boîtier sans
// site : téléchargement par le dépôt).
type fichierRange struct {
	Nom                string
	FichierID, DepotID int64
}

// EnCours dit si l'exécution n'est pas finie.
func (v vueResultat) EnCours() bool { return v.Etat == EtatEnCours || v.Etat == EtatPreparation }

// Premier rend la première configuration déposée, nil sans dépôt.
func (v vueResultat) Premier() *fichierRange {
	if len(v.Fichiers) == 0 {
		return nil
	}
	return &v.Fichiers[0]
}

// resultat rend la ligne de résultat de l'exécution exec du boîtier, ""
// si elle n'en est pas une.
func (h *hub) resultat(r *http.Request, b boitier, x cible, exec string) (template.HTML, error) {
	if !agentproto.IDExecutionValide(exec) {
		return "", nil
	}
	ctx := r.Context()
	v := vueResultat{ID: exec, Fermer: adresse(b.ID, "", "c", x.C), Suivre: "/executions/" + exec, Flux: "/executions/" + exec + "/events"}
	var brut, connexion string
	var site sql.NullInt64
	err := h.d.DB.QueryRowContext(ctx, `SELECT x.etat, COALESCE(s.nom, x.slug, ''), IFNULL(x.connexion, ''), IFNULL(s.manifeste, ''), x.site_id, IFNULL(t.nom, '')
		FROM executions x LEFT JOIN scripts s ON s.id = x.script_id LEFT JOIN sites t ON t.id = x.site_id
		WHERE x.id = ? AND x.boitier_id = ?`, exec, b.ID).Scan(&v.Etat, &v.Script, &connexion, &brut, &site, &v.Site)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	v.Connexion = x.Nom
	if connexion != x.Valeur {
		v.Connexion = connexion
		if connexion == "" {
			v.Connexion = i18n.TC(ctx, "executions.terminal.shell")
		}
	}
	if m, err := manifeste.Lire([]byte(brut)); err == nil && m.ARole(manifeste.RoleSauvegardeConfig) {
		v.Sauvegarde = true
	}
	if site.Valid {
		v.SiteID = site.Int64
	}
	rows, err := h.d.DB.QueryContext(ctx, `SELECT d.id, IFNULL(d.fichier_id, 0), COALESCE(f.nom, d.nom) FROM depots d LEFT JOIN fichiers f ON f.id = d.fichier_id
		WHERE d.execution_id = ? AND d.boitier_id = ? AND d.type IN ('running', 'startup') ORDER BY d.type = 'startup', d.id`, exec, b.ID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var f fichierRange
		if err := rows.Scan(&f.DepotID, &f.FichierID, &f.Nom); err != nil {
			return "", err
		}
		v.Fichiers = append(v.Fichiers, f)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return ui.Fragment(r, gabarits, "panneau", "terminal-resultat", v)
}
