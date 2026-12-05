package executions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// executionsBoitier : exécutions récentes montrées sur la page Scripts
// d'un boîtier.
const executionsBoitier = 20

// vueScripts est la donnée du gabarit scripts.
type vueScripts struct {
	Boitier    boitier
	Scripts    []script
	Historique []ligneExecution
}

// pageScripts sert GET /devices/{id}/scripts : scripts signés lançables
// sur le boîtier et ses dernières exécutions.
func (h *hub) pageScripts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	v := vueScripts{Boitier: b}
	var err error
	if v.Scripts, err = scriptsSignes(ctx, h.d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	rows, err := h.d.DB.QueryContext(ctx, selectionExecutions+` WHERE x.boitier_id = ? ORDER BY IFNULL(x.debut, 0) DESC, x.rowid DESC LIMIT ?`,
		b.ID, executionsBoitier)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scannerExecution(rows)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Historique = append(v.Historique, e)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "scripts", ui.Page{Titre: b.Nom + " · " + i18n.TC(ctx, "executions.scripts.title"), Nav: "boitiers", Donnees: v})
}

// groupeVue est un groupe d'options (optgroup) ; Nom vide : sans groupe.
type groupeVue struct {
	Nom     string
	Options []formulaire.Option
}

// champVue est un champ prêt à rendre.
type champVue struct {
	formulaire.Champ
	Libelle  string // traduit pour les champs ajoutés par Relais
	Groupes  []groupeVue
	Valeurs  []string // valeurs choisies ou saisies
	Saisie   string   // saisie libre réaffichée
	Erreur   string   // traduite
	ListeErr string   // erreur de lecture d'une liste source: script
	Visible  string   // visible_si sérialisé pour execution.js
}

// Choisi dit si la valeur v est choisie.
func (c champVue) Choisi(v string) bool { return slices.Contains(c.Valeurs, v) }

// Valeur rend la première valeur.
func (c champVue) Valeur() string {
	if len(c.Valeurs) > 0 {
		return c.Valeurs[0]
	}
	return ""
}

// Coche dit si une case est cochée.
func (c champVue) Coche() bool {
	if len(c.Valeurs) > 0 {
		switch c.Valeurs[0] {
		case "on", "true", "1", "oui", "yes":
			return true
		}
		return false
	}
	b, _ := c.Defaut.(bool)
	return b
}

// EstListe dit si le champ se rend en liste déroulante.
func (c champVue) EstListe() bool {
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console", formulaire.TypeConnexion, formulaire.TypeDestination:
		return true
	}
	return c.Source != ""
}

// TypeSaisie rend le type HTML d'un champ simple.
func (c champVue) TypeSaisie() string {
	switch c.Type {
	case "nombre":
		return "number"
	case "mot_de_passe":
		return "password"
	}
	return "text"
}

// vueFormulaire est la donnée du gabarit formulaire.
type vueFormulaire struct {
	Boitier boitier
	Script  script
	Champs  []champVue
	// Elevation : le lancement exige l'élévation (data-elevation).
	Elevation bool
	// Relire : un champ source: script a une liste à relire.
	Relire bool
	// Lecture : le formulaire a des listes lues en direct sur la
	// connexion (data-lecture : changer de connexion recharge la page) ;
	// Connexion : la connexion lue ; RelireEquipement : « Lire » est
	// proposé (connexion choisie, script d'inventaire publié vers le
	// boîtier, u admin ou technicien du site) ; Relecture : exécution de
	// la lecture lancée.
	Lecture          bool
	Connexion        string
	RelireEquipement bool
	Relecture        string
}

// pageFormulaire sert GET /devices/{id}/scripts/{script} ; les listes
// source: script sont lues sur le boîtier (10 s au plus), ou relues avec
// ?reload=1.
func (h *hub) pageFormulaire(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	s, ok := h.scriptDemande(w, r, r.PathValue("script"))
	if !ok {
		return
	}
	if r.URL.Query().Get("reload") == "1" {
		h.oublierListes(b.ID, s)
	}
	h.afficherFormulaire(w, r, b, s, b.EnLigne && !b.SansScripts, nil, refus{})
}

// oublierListes retire les listes lues du script sur le boîtier.
func (h *hub) oublierListes(boitierID int64, s script) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k := range h.lues {
		if k.boitierID == boitierID && k.script == s.Slug+" "+s.Version {
			delete(h.lues, k)
		}
	}
}

// afficherFormulaire rend le formulaire de lancement, avec les valeurs
// postées (mots de passe exceptés) et les erreurs d'un refus.
func (h *hub) afficherFormulaire(w http.ResponseWriter, r *http.Request, b boitier, s script, relire bool, valeurs map[string][]string, rf refus) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	listes, errListes := h.lireListes(ctx, b.ID, s.Slug, s.Version, s.m, relire)
	connexion := r.FormValue("connexion")
	if valeurs != nil {
		connexion = premiere(valeurs[formulaire.ChampConnexion])
	}
	champs, lu, err := h.champs(ctx, u, b, s.m, listes, connexion)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reaff := formulaire.AReafficher(champs, valeurs)
	v := vueFormulaire{Boitier: b, Script: s, Elevation: s.Sensible(), Lecture: formulaire.LuesSurEquipement(s.m), Connexion: lu.connexion}
	if x := r.URL.Query().Get("relecture"); agentproto.IDExecutionValide(x) {
		v.Relecture = x
	}
	if v.Lecture && len(reaff[formulaire.ChampConnexion]) == 0 && lu.connexion != "" {
		reaff[formulaire.ChampConnexion] = []string{lu.connexion}
	}
	if v.Lecture && lu.connexion != "" && peutLancerPour(u, b.siteID) {
		if _, err := ScriptDeRole(ctx, h.d, b.ID, manifeste.RoleInventaire, ""); err == nil {
			v.RelireEquipement = true
		}
	}
	v.Champs, v.Relire = habiller(ctx, champs, reaff, errListes, rf)
	ui.Afficher(w, r, gabarits, "formulaire", ui.Page{Titre: s.Nom + " · " + b.Nom, Nav: "boitiers", Donnees: v, Message: rf.message, Code: rf.code})
}

// relireEquipement sert POST /devices/{id}/scripts/{script}/reread
// (« Lire ») : lance au nom de l'utilisateur (admin ou technicien du site,
// LancerPour) le script de rôle inventaire publié vers le boîtier, toutes
// familles, sur la connexion postée ; ses @interface et @vlan rempliront
// le formulaire pour cette connexion (lectures). Puis revient au
// formulaire.
func (h *hub) relireEquipement(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	s, ok := h.scriptDemande(w, r, r.PathValue("script"))
	if !ok {
		return
	}
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if !peutLancerPour(u, b.siteID) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "executions.error.forbidden"))
		return
	}
	connexion := r.PostFormValue("connexion")
	impossible := func() {
		h.afficherFormulaire(w, r, b, s, false, nil, refus{code: http.StatusConflict, message: i18n.TC(ctx, "executions.error.reread")})
	}
	if !motifConnexion.MatchString(connexion) {
		impossible()
		return
	}
	inventaire, err := ScriptDeRole(ctx, h.d, b.ID, manifeste.RoleInventaire, "")
	if errors.Is(err, ErrAucunScript) {
		impossible()
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	id, err := LancerPour(ctx, h.d, u, b.ID, inventaire, nil, connexion)
	if err != nil {
		log.Printf("executions: lecture de %s sur le boîtier %d par %s : %v", connexion, b.ID, u.Nom, err)
		impossible()
		return
	}
	h.lect.attendre(id, b.ID, connexion)
	q := url.Values{"connexion": {connexion}, "relecture": {id}}
	http.Redirect(w, r, "/devices/"+itoa(b.ID)+"/scripts/"+itoa(s.ID)+"?"+q.Encode(), http.StatusSeeOther)
}

// vueChoix est la donnée du gabarit choix (choix du boîtier).
type vueChoix struct {
	Script   script
	Boitiers []boitier
}

// pageChoixBoitier sert GET /scripts/{id}/runs/new : les boîtiers visibles
// sur lesquels lancer le script.
func (h *hub) pageChoixBoitier(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, ok := h.scriptDemande(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	l, err := boitiersVisibles(ctx, h.d, app.UtilisateurDe(ctx))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "choix", ui.Page{Titre: i18n.TC(ctx, "executions.choose.title", s.Nom), Nav: "scripts", Donnees: vueChoix{Script: s, Boitiers: l}})
}

// boitiersVisibles rend les boîtiers non révoqués que u voit, par nom.
func boitiersVisibles(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]boitier, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.version_agent, '') FROM boitiers b
		LEFT JOIN sites s ON s.id = b.site_id WHERE b.revoque_le IS NULL AND `+filtre+` ORDER BY b.nom COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []boitier
	for rows.Next() {
		var b boitier
		var site sql.NullInt64
		var version string
		if err := rows.Scan(&b.ID, &b.Nom, &site, &b.Site, &version); err != nil {
			return nil, err
		}
		if site.Valid {
			b.siteID = &site.Int64
		}
		b.SansScripts = agentproto.AgentSansScripts(version)
		b.EnLigne = d.Agents.EnLigne(b.ID)
		l = append(l, b)
	}
	return l, rows.Err()
}

// habiller rend les champs prêts à rendre : valeurs réaffichées ou par
// défaut, saisie libre, erreurs du refus, groupes d'options ; relire dit
// qu'une liste source: script est à relire.
func habiller(ctx context.Context, champs []formulaire.Champ, reaff map[string][]string, errListes map[string]string, rf refus) ([]champVue, bool) {
	var l []champVue
	relire := false
	for _, c := range champs {
		cv := champVue{Champ: c, Libelle: c.Libelle, Valeurs: reaff[c.ID], ListeErr: errListes[c.ID]}
		switch c.ID {
		case formulaire.ChampConnexion:
			cv.Libelle = i18n.TC(ctx, "executions.field.connection")
		case formulaire.ChampDestination:
			cv.Libelle = i18n.TC(ctx, "executions.field.destination")
		}
		if cv.ListeErr != "" || (c.Source == "script" && len(c.Options) == 0) {
			relire = true
		}
		if len(cv.Valeurs) == 0 && c.Defaut != nil {
			if d, ok := c.Defaut.(string); ok && d != "" {
				cv.Valeurs = []string{d}
			}
		}
		if cv.EstListe() && len(cv.Valeurs) == 1 && c.Libre && !slices.ContainsFunc(c.Options, func(o formulaire.Option) bool { return o.Valeur == cv.Valeurs[0] }) {
			cv.Saisie = cv.Valeurs[0]
		}
		if k := rf.champs[c.ID]; k != "" {
			cv.Erreur = i18n.TC(ctx, k)
		}
		if c.VisibleSi != nil {
			cv.Visible = fmt.Sprintf("%s|%s|%s", c.VisibleSi.Champ, c.VisibleSi.Operateur, c.VisibleSi.Valeur)
		}
		for _, o := range c.Options {
			if n := len(cv.Groupes); n > 0 && cv.Groupes[n-1].Nom == o.Groupe {
				cv.Groupes[n-1].Options = append(cv.Groupes[n-1].Options, o)
				continue
			}
			cv.Groupes = append(cv.Groupes, groupeVue{Nom: o.Groupe, Options: []formulaire.Option{o}})
		}
		l = append(l, cv)
	}
	return l, relire
}
