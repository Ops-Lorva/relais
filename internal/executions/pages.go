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
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// executionsBoitier: recent executions shown on a box's Scripts page.
const executionsBoitier = 20

// vueScripts is the data of the scripts template.
type vueScripts struct {
	Tete fiche.TeteBoitier
	// Selector connections (C, Nom), Choisie: c of the connection.
	Connexions []cible
	Choisie    string
	// Lancer: scripts offered on the connection, links to the terminal's
	// panel; empty if Indisponible (i18n key of the badge).
	Lancer       []scriptChoix
	Indisponible string
	Operations   []operationVue
	Historique   []ligneExecution
	noms         map[string]string
}

// NomConnexion returns the name of an execution's connection v.
func (v vueScripts) NomConnexion(c string) string {
	if n, ok := v.noms[c]; ok {
		return n
	}
	if c == "" {
		return "—"
	}
	return c
}

// operationVue is a prepared operation pending on the box.
type operationVue struct {
	ID               int64
	Titre, Connexion string
	Etat             string // prepared, sent, running
	Jusqua           int64
}

// pageScripts serves GET /devices/{id}/scripts?c=: the sheet's Scripts
// tab. Run a script on the chosen connection (terminal's panel), pending
// prepared operations and recent executions of the box.
func (h *hub) pageScripts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	t, err := fiche.Boitier(ctx, h.d, app.UtilisateurDe(ctx), b.ID)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.device_not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t.Onglet = "scripts"
	v := vueScripts{Tete: t, noms: map[string]string{}}
	l, err := connexions.Liste(ctx, h.d, b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, c := range l {
		x := cible{C: c.Valeur, Valeur: c.Valeur, Nom: c.Nom, Type: c.Type}
		if c.Type == "console" {
			x.C = strings.TrimPrefix(c.Valeur, "console:")
		}
		v.noms[c.Valeur] = c.Nom
		v.Connexions = append(v.Connexions, x)
	}
	shell := cible{C: cShell, Nom: i18n.TC(ctx, "executions.terminal.shell"), Type: cShell}
	v.Connexions = append(v.Connexions, shell)
	x := v.Connexions[0]
	for _, y := range v.Connexions {
		if y.C == r.URL.Query().Get("c") {
			x = y
		}
	}
	v.Choisie = x.C
	switch {
	case b.SansScripts:
		v.Indisponible = "executions.error.agent_outdated"
	case !b.EnLigne:
		v.Indisponible = "executions.error.offline"
	default:
		scripts, err := scriptsLancer(ctx, h.d, x, "")
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		for i, s := range scripts {
			if i >= scriptsMontre {
				break
			}
			v.Lancer = append(v.Lancer, scriptChoix{ID: s.ID, Nom: s.Nom, URL: adresse(b.ID, "", "c", x.C, "side", coteForm, "s", itoa(s.ID))})
		}
	}
	if v.Operations, err = operationsEnAttente(ctx, h.d, b.ID, v.NomConnexion); err != nil {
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

// operationsEnAttente returns the box's prepared operations neither
// cancelled, nor finished, nor expired, the closest to their deadline
// first.
func operationsEnAttente(ctx context.Context, d *app.Deps, boitierID int64, nom func(string) string) ([]operationVue, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT o.id, COALESCE(NULLIF(o.titre, ''), s.nom), IFNULL(o.connexion, ''), o.jusqua, IFNULL(o.envoyee_le, 0), IFNULL(o.lancee_le, 0)
		FROM operations o JOIN scripts s ON s.id = o.script_id
		WHERE o.boitier_id = ? AND o.annulee_le IS NULL AND o.terminee_le IS NULL AND (o.jusqua > ? OR o.lancee_le IS NOT NULL)
		ORDER BY o.jusqua, o.id LIMIT 50`, boitierID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []operationVue
	for rows.Next() {
		var o operationVue
		var envoyee, lancee int64
		if err := rows.Scan(&o.ID, &o.Titre, &o.Connexion, &o.Jusqua, &envoyee, &lancee); err != nil {
			return nil, err
		}
		o.Connexion = nom(o.Connexion)
		switch {
		case lancee != 0:
			o.Etat = "running"
		case envoyee != 0:
			o.Etat = "sent"
		default:
			o.Etat = "prepared"
		}
		l = append(l, o)
	}
	return l, rows.Err()
}

// groupeVue is a group of options (optgroup); empty Nom: no group.
type groupeVue struct {
	Nom     string
	Options []formulaire.Option
}

// champVue is a field ready to render.
type champVue struct {
	formulaire.Champ
	Libelle  string // translated for the fields added by Relais
	Groupes  []groupeVue
	Valeurs  []string // chosen or entered values
	Saisie   string   // free entry redisplayed
	Erreur   string   // translated
	ListeErr string   // read error of a source: script list
	Visible  string   // visible_si serialised for execution.js
}

// Choisi says whether value v is chosen.
func (c champVue) Choisi(v string) bool { return slices.Contains(c.Valeurs, v) }

// Valeur returns the first value.
func (c champVue) Valeur() string {
	if len(c.Valeurs) > 0 {
		return c.Valeurs[0]
	}
	return ""
}

// Coche says whether a checkbox is checked.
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

// EstListe says whether the field renders as a drop-down list.
func (c champVue) EstListe() bool {
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console", formulaire.TypeConnexion, formulaire.TypeDestination:
		return true
	}
	return c.Source != ""
}

// TypeSaisie returns the HTML type of a simple field.
func (c champVue) TypeSaisie() string {
	switch c.Type {
	case "nombre":
		return "number"
	case "mot_de_passe":
		return "password"
	}
	return "text"
}

// vueFormulaire is the data of the formulaire template.
type vueFormulaire struct {
	Boitier boitier
	Script  script
	Champs  []champVue
	// Elevation: the launch requires elevation (data-elevation).
	Elevation bool
	// Relire: a source: script field has a list to read again.
	Relire bool
	// Lecture: the form has lists read live on the connection (data-lecture:
	// changing connection reloads the page); Connexion: the connection read;
	// RelireEquipement: "Lire" is offered (connection chosen, inventory script
	// published to the box, u admin or technician of the site); Relecture:
	// execution of the read launched.
	Lecture          bool
	Connexion        string
	RelireEquipement bool
	Relecture        string
}

// pageFormulaire serves GET /devices/{id}/scripts/{script}; the source:
// script lists are read on the box (10 s at most), or read again with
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

// oublierListes removes the script's read lists on the box.
func (h *hub) oublierListes(boitierID int64, s script) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k := range h.lues {
		if k.boitierID == boitierID && k.script == s.Slug+" "+s.Version {
			delete(h.lues, k)
		}
	}
}

// afficherFormulaire renders the launch form, with the posted values
// (passwords excepted) and the errors of a refusal.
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

// relireEquipement serves POST /devices/{id}/scripts/{script}/reread
// ("Lire"): launches in the user's name (admin or technician of the site,
// LancerPour) the inventaire role script published to the box, all
// families, on the posted connection; its @interface and @vlan will fill
// in the form for that connection (lectures). Then goes back to the form.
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

// vueChoix is the data of the choix template (box choice).
type vueChoix struct {
	Script   script
	Boitiers []boitier
}

// Terminal returns the address of the script's panel in b's terminal.
func (v vueChoix) Terminal(b boitier) string { return lienTerminal(b.ID, v.Script) }

// pageChoixBoitier serves GET /scripts/{id}/runs/new: the visible boxes
// on which to launch the script. With ?boitier= ("Lancer sur" of the
// catalog), leads to the script's panel in that box's terminal.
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
	if v := r.URL.Query().Get("boitier"); v != "" {
		for _, b := range l {
			if itoa(b.ID) == v {
				http.Redirect(w, r, lienTerminal(b.ID, s), http.StatusSeeOther)
				return
			}
		}
	}
	ui.Afficher(w, r, gabarits, "choix", ui.Page{Titre: i18n.TC(ctx, "executions.choose.title", s.Nom), Nav: "scripts",
		Donnees: vueChoix{Script: s, Boitiers: l}})
}

// lienTerminal returns the address of the script's panel in the box's
// terminal (default connection); for a script that does not target a
// device, that of its launch form: the default console does not offer
// it.
func lienTerminal(boitierID int64, s script) string {
	if !besoinConnexion(s.m) {
		return "/devices/" + itoa(boitierID) + "/scripts/" + itoa(s.ID)
	}
	return adresse(boitierID, "", "side", coteForm, "s", itoa(s.ID))
}

// boitiersVisibles returns the non-revoked boxes u sees, by name; not the
// lite boxes, which run no script, nor for a non-admin those without a
// site (filtreExecutions).
func boitiersVisibles(ctx context.Context, d *app.Deps, u *app.Utilisateur) ([]boitier, error) {
	filtre, args := filtreExecutions(u)
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.version_agent, '') FROM boitiers b
		LEFT JOIN sites s ON s.id = b.site_id WHERE b.revoque_le IS NULL AND b.mode != ? AND `+filtre+` ORDER BY b.nom COLLATE NOCASE`,
		append([]any{agentproto.ModeLite}, args...)...)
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

// habiller returns the fields ready to render: values redisplayed or
// default, free entry, refusal errors, option groups; relire says that a
// source: script list is to be read again.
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
