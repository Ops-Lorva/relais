package executions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// ligneExecution is an execution read from the database.
type ligneExecution struct {
	ID        string
	BoitierID int64
	Boitier   string
	Site      string
	ScriptID  int64 // 0: local script
	Slug      string
	Version   string
	Nom       string // script name in the catalog, otherwise the slug
	Local     bool
	Par       string // hub user, or technician entered on the box
	Origine   string
	Params    map[string]string
	Connexion string
	// NomConnexion: displayed name of the connection (list of executions).
	NomConnexion string
	Destination  string
	Etat         string
	Etapes       []agentproto.ExecutionEtat
	Debut, Fin   int64
	Code         *int64
	Erreur       string
	sortie       string
	lanceParID   int64
	identifiant  int64
}

// EnCours says whether the execution is not finished.
func (e ligneExecution) EnCours() bool { return e.Etat == EtatPreparation || e.Etat == EtatEnCours }

// Duree returns the duration in seconds, 0 if unknown.
func (e ligneExecution) Duree() int64 {
	if e.Fin == 0 || e.Debut == 0 || e.Fin < e.Debut {
		return 0
	}
	return e.Fin - e.Debut
}

const selectionExecutions = `SELECT x.id, x.boitier_id, b.nom, IFNULL(s.nom, ''), IFNULL(x.script_id, 0), IFNULL(x.slug, ''), IFNULL(x.version, ''),
	IFNULL(c.nom, IFNULL(x.slug, '')), x.local, IFNULL(u.nom, IFNULL(x.technicien, '')), x.origine, IFNULL(x.params, ''), IFNULL(x.connexion, ''),
	IFNULL(x.destination, ''), x.etat, IFNULL(x.etapes, ''), IFNULL(x.debut, 0), IFNULL(x.fin, 0), x.code, IFNULL(x.derniere_erreur, ''),
	IFNULL(x.sortie, ''), IFNULL(x.lance_par, 0), IFNULL(x.identifiant_id, 0)
	FROM executions x JOIN boitiers b ON b.id = x.boitier_id LEFT JOIN sites s ON s.id = x.site_id
	LEFT JOIN scripts c ON c.id = x.script_id LEFT JOIN utilisateurs u ON u.id = x.lance_par`

func scannerExecution(sc interface{ Scan(...any) error }) (ligneExecution, error) {
	var e ligneExecution
	var params, etapes string
	err := sc.Scan(&e.ID, &e.BoitierID, &e.Boitier, &e.Site, &e.ScriptID, &e.Slug, &e.Version, &e.Nom, &e.Local, &e.Par, &e.Origine,
		&params, &e.Connexion, &e.Destination, &e.Etat, &etapes, &e.Debut, &e.Fin, &e.Code, &e.Erreur, &e.sortie, &e.lanceParID, &e.identifiant)
	if err != nil {
		return e, err
	}
	if params != "" {
		json.Unmarshal([]byte(params), &e.Params)
	}
	if etapes != "" {
		json.Unmarshal([]byte(etapes), &e.Etapes)
	}
	return e, nil
}

// lireExecution reads execution id if u sees its box (rights of the box's
// current site; a box without a site: admin only, auth.PeutVoirSite).
func lireExecution(ctx context.Context, d *app.Deps, u *app.Utilisateur, id string) (ligneExecution, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	e, err := scannerExecution(d.DB.QueryRowContext(ctx, selectionExecutions+` WHERE x.id = ? AND `+filtre, append([]any{id}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrIntrouvable
	}
	if err != nil {
		return e, err
	}
	var site sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ?`, e.BoitierID).Scan(&site); err != nil {
		return e, err
	}
	var siteID *int64
	if site.Valid {
		siteID = &site.Int64
	}
	if !auth.PeutVoirSite(u, siteID) {
		return ligneExecution{}, ErrIntrouvable
	}
	return e, nil
}

// filtreExecutions is auth.FiltreBoitiers for the executions' lists:
// those of a box without a site are left to the admins, as lireExecution.
func filtreExecutions(u *app.Utilisateur) (string, []any) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	if !u.EstAdmin() {
		filtre += " AND b.site_id IS NOT NULL"
	}
	return filtre, args
}

// executionVisible reads the request's execution {exec}; unknown or
// invisible: 404, already written.
func (h *hub) executionVisible(w http.ResponseWriter, r *http.Request) (ligneExecution, bool) {
	ctx := r.Context()
	e, err := lireExecution(ctx, h.d, app.UtilisateurDe(ctx), r.PathValue("exec"))
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.not_found"))
		return e, false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return e, false
	}
	return e, true
}

// etapeVue is a step displayed as a light.
type etapeVue struct {
	N       int
	Libelle string
	Statut  string // "" pending, encours, ok, ko
	Message string
}

// depotVue is a file dropped by the execution.
type depotVue struct {
	ID        int64
	Nom       string
	Taille    int64
	FichierID int64 // filed copy, 0 otherwise
	Erreur    string
}

// vueExecution is the data of the execution template.
type vueExecution struct {
	ligneExecution
	Etapes      []etapeVue
	Lignes      []string
	Depots      []depotVue
	Motif       string // translated error if it comes from the hub
	Parametres  []paramVue
	Identifiant string
	// NomConnexion: displayed name of the targeted connection; C, its value
	// for the terminal (empty if it no longer belongs to the box).
	NomConnexion, C string
}

type paramVue struct{ Nom, Valeur string }

// motif translates an error set by the hub or a known launch error of the
// box; the others (script output) are returned as is.
func motif(ctx context.Context, erreur string) string {
	return traduireErreur(i18n.LangueDe(ctx), erreur)
}

// erreursBoitier are the agent's launch errors (agent/scripts, same text
// since 0.6.1), recognised by their start; a following detail is kept.
var erreursBoitier = []struct{ texte, cle string }{
	{"scripts : moteur non disponible", "executions.end.agent_unavailable"},
	{"scripts : script ou exécution inconnu", "executions.end.agent_unknown"},
	{"scripts : script non permis en mode client", "executions.end.agent_refused"},
	{"scripts : une exécution utilise déjà cette connexion", "executions.end.agent_busy"},
	{"scripts : archive ou signature refusée", "executions.end.agent_signature"},
	{"scripts : archive de script invalide", "executions.end.agent_archive"},
	{"scripts : dépôt TFTP d'une autre adresse que l'équipement, écarté", "executions.end.agent_tftp_intruder"},
}

// traduireErreur returns erreur (derniere_erreur column) in langue; an
// executions.end. key can carry an argument after "|".
func traduireErreur(langue, erreur string) string {
	if strings.HasPrefix(erreur, "executions.end.") {
		if cle, arg, ok := strings.Cut(erreur, "|"); ok {
			return i18n.T(langue, cle, arg)
		}
		return i18n.T(langue, erreur)
	}
	for _, e := range erreursBoitier {
		if reste, ok := strings.CutPrefix(erreur, e.texte); ok {
			return i18n.T(langue, e.cle) + reste
		}
	}
	return erreur
}

// pageExecution serves GET /executions/{exec}.
func (h *hub) pageExecution(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, ok := h.executionVisible(w, r)
	if !ok {
		return
	}
	v := vueExecution{ligneExecution: x, Motif: motif(ctx, x.Erreur)}
	var libelles []string
	var m manifeste.Manifeste
	if x.ScriptID != 0 {
		var brut string
		if err := h.d.DB.QueryRowContext(ctx, `SELECT IFNULL(manifeste, '') FROM scripts WHERE id = ?`, x.ScriptID).Scan(&brut); err == nil {
			if lu, err := manifeste.Lire([]byte(brut)); err == nil {
				m = lu
				libelles = m.Etapes
			}
		}
	}
	statuts := map[int]agentproto.ExecutionEtat{}
	for _, et := range x.Etapes {
		statuts[et.Etape] = et
	}
	if e := h.execution(x.BoitierID, x.ID); e != nil {
		e.mu.Lock()
		for n, et := range e.etapes {
			statuts[n] = et
		}
		e.mu.Unlock()
	}
	n := len(libelles)
	for k := range statuts {
		n = max(n, k)
	}
	for i := 1; i <= n; i++ {
		ev := etapeVue{N: i, Statut: statuts[i].Statut, Message: statuts[i].Message}
		if i <= len(libelles) {
			ev.Libelle = libelles[i-1]
		} else {
			ev.Libelle = i18n.TC(ctx, "executions.step", i)
		}
		v.Etapes = append(v.Etapes, ev)
	}
	libelleParam := map[string]string{}
	for _, p := range m.Parametres {
		libelleParam[p.ID] = p.Libelle
	}
	for _, p := range m.Parametres {
		if val, ok := x.Params[p.ID]; ok && p.Type != "mot_de_passe" && p.Type != "identifiant" {
			nom := p.Libelle
			if nom == "" {
				nom = p.ID
			}
			v.Parametres = append(v.Parametres, paramVue{nom, val})
		}
	}
	if m.Nom == "" {
		for k, val := range x.Params {
			v.Parametres = append(v.Parametres, paramVue{k, val})
		}
	}
	if x.identifiant != 0 {
		h.d.DB.QueryRowContext(ctx, `SELECT nom FROM identifiants WHERE id = ?`, x.identifiant).Scan(&v.Identifiant)
	}
	if !x.EnCours() {
		lignes, err := lireSortie(h.d, x.sortie)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.Lignes = lignes
	}
	var err error
	if v.Depots, err = depotsDe(ctx, h.d, x.BoitierID, x.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if c, ok, err := cibleDe(ctx, h.d, x.BoitierID, strings.TrimPrefix(x.Connexion, "console:")); err == nil && ok {
		v.NomConnexion, v.C = c.Nom, c.C
	}
	titre := x.Nom + " · " + x.Boitier
	ui.Afficher(w, r, gabarits, "execution", ui.Page{Titre: titre, Nav: "executions", Donnees: v})
}

// depotsDe returns the files dropped by the execution.
func depotsDe(ctx context.Context, d *app.Deps, boitierID int64, id string) ([]depotVue, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, IFNULL(taille, 0), IFNULL(fichier_id, 0), IFNULL(erreur_rangement, '')
		FROM depots WHERE boitier_id = ? AND execution_id = ? ORDER BY id`, boitierID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []depotVue
	for rows.Next() {
		var x depotVue
		if err := rows.Scan(&x.ID, &x.Nom, &x.Taille, &x.FichierID, &x.Erreur); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	return l, rows.Err()
}

// History filters.
type filtres struct {
	Boitier, Script, Utilisateur int64
	Etat                         string
}

func (f filtres) Requete() string {
	v := url.Values{}
	if f.Boitier != 0 {
		v.Set("device", strconv.FormatInt(f.Boitier, 10))
	}
	if f.Script != 0 {
		v.Set("script", strconv.FormatInt(f.Script, 10))
	}
	if f.Utilisateur != 0 {
		v.Set("user", strconv.FormatInt(f.Utilisateur, 10))
	}
	if f.Etat != "" {
		v.Set("state", f.Etat)
	}
	return v.Encode()
}

type choixFiltre struct {
	ID  int64
	Nom string
}

// vueHistorique is the data of the historique template.
type vueHistorique struct {
	Onglets      []ui.Onglet
	Puces        []ui.Puce
	Filtres      filtres
	Boitiers     []choixFiltre
	Scripts      []choixFiltre
	Utilisateurs []choixFiltre
	Lignes       []ligneExecution
}

var etats = []string{EtatPreparation, EtatEnCours, EtatOK, EtatEchec, EtatAnnulee, EtatInterrompue}

const historiqueMax = 200

// pageHistorique serves GET /executions: the executions of the visible
// boxes, filtered by box, script, user and state.
func (h *hub) pageHistorique(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	q := r.URL.Query()
	f := filtres{Etat: q.Get("state")}
	f.Boitier, _ = strconv.ParseInt(q.Get("device"), 10, 64)
	f.Script, _ = strconv.ParseInt(q.Get("script"), 10, 64)
	f.Utilisateur, _ = strconv.ParseInt(q.Get("user"), 10, 64)
	if !contient(etats, f.Etat) {
		f.Etat = ""
	}
	v := vueHistorique{Filtres: f}
	filtre, args := filtreExecutions(u)
	where := ` WHERE ` + filtre
	if f.Boitier != 0 {
		where += ` AND x.boitier_id = ?`
		args = append(args, f.Boitier)
	}
	if f.Script != 0 {
		where += ` AND x.script_id = ?`
		args = append(args, f.Script)
	}
	if f.Utilisateur != 0 {
		where += ` AND x.lance_par = ?`
		args = append(args, f.Utilisateur)
	}
	// State chips: counted with the other filters.
	comptes := map[string]int{}
	total := 0
	rowsE, err := h.d.DB.QueryContext(ctx, `SELECT x.etat, COUNT(*) FROM executions x JOIN boitiers b ON b.id = x.boitier_id`+where+` GROUP BY x.etat`, args...)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for rowsE.Next() {
		var e string
		var n int
		if err := rowsE.Scan(&e, &n); err != nil {
			rowsE.Close()
			erreurInterne(w, r, err)
			return
		}
		comptes[e], total = n, total+n
	}
	rowsE.Close()
	tout, _ := ui.Avec(r.URL, "state", "")
	v.Puces = []ui.Puce{{Libelle: i18n.TC(ctx, "executions.filter.all"), URL: tout, Compte: total, On: f.Etat == ""}}
	for _, e := range etats {
		if comptes[e] > 0 || e == f.Etat {
			lien, _ := ui.Avec(r.URL, "state", e)
			v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.TC(ctx, "executions.state."+e), URL: lien, Compte: comptes[e], On: e == f.Etat})
		}
	}
	if f.Etat != "" {
		where += ` AND x.etat = ?`
		args = append(args, f.Etat)
	}
	rows, err := h.d.DB.QueryContext(ctx, selectionExecutions+where+` ORDER BY IFNULL(x.debut, 0) DESC, x.rowid DESC LIMIT `+strconv.Itoa(historiqueMax), args...)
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
		v.Lignes = append(v.Lignes, e)
	}
	if err := rows.Err(); err != nil {
		erreurInterne(w, r, err)
		return
	}
	rows.Close()
	if err := nommerConnexions(ctx, h.d, v.Lignes); err != nil {
		erreurInterne(w, r, err)
		return
	}
	filtreB, argsB := filtreExecutions(u)
	for _, c := range []struct {
		dest *[]choixFiltre
		q    string
	}{
		{&v.Boitiers, `SELECT DISTINCT b.id, b.nom FROM executions x JOIN boitiers b ON b.id = x.boitier_id WHERE ` + filtreB + ` ORDER BY b.nom`},
		{&v.Scripts, `SELECT DISTINCT c.id, c.nom || ' ' || IFNULL(c.version, '') FROM executions x JOIN boitiers b ON b.id = x.boitier_id
			JOIN scripts c ON c.id = x.script_id WHERE ` + filtreB + ` ORDER BY c.nom, c.id`},
		// Disabled accounts after the active ones.
		{&v.Utilisateurs, `SELECT DISTINCT u.id, u.nom FROM executions x JOIN boitiers b ON b.id = x.boitier_id
			JOIN utilisateurs u ON u.id = x.lance_par WHERE ` + filtreB + ` ORDER BY u.actif DESC, u.nom`},
	} {
		if *c.dest, err = choixDe(ctx, h.d, c.q, argsB); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if v.Onglets, err = fiche.OngletsScripts(ctx, h.d, u, fiche.OngletExecutions); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "historique", ui.Page{Titre: i18n.TC(ctx, "executions.history.title"), Nav: "executions", Donnees: v})
}

func choixDe(ctx context.Context, d *app.Deps, q string, args []any) ([]choixFiltre, error) {
	rows, err := d.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []choixFiltre
	for rows.Next() {
		var c choixFiltre
		if err := rows.Scan(&c.ID, &c.Nom); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}

func contient(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// recevoirLocale keeps an execution launched on the box (web page, menu),
// reported by execution.locale, possibly after a cut. An already-known
// execution is not rewritten.
func (h *hub) recevoirLocale(boitierID int64, m agentproto.Message) {
	var l agentproto.ExecutionLocale
	if err := m.Lire(&l); err != nil || !agentproto.IDExecutionValide(l.ID) {
		return
	}
	if l.Origine != agentproto.OrigineWeb && l.Origine != agentproto.OrigineSSH {
		return // a hub execution is followed by execution.fin
	}
	ctx := context.Background()
	etat := EtatEchec
	switch l.Code {
	case 0:
		etat = EtatOK
	case agentproto.CodeAnnulee:
		etat = EtatAnnulee
	case agentproto.CodeInterrompu:
		etat = EtatInterrompue
	}
	var scriptID any
	var duree time.Duration
	if !l.Local {
		var id int64
		var brut string
		if err := h.d.DB.QueryRowContext(ctx, `SELECT id, IFNULL(manifeste, '') FROM scripts WHERE slug = ? AND version = ?`, l.Slug, l.Version).Scan(&id, &brut); err == nil {
			scriptID = id
			if m, err := manifeste.Lire([]byte(brut)); err == nil {
				duree = dureeMax(m)
			}
		}
	}
	if l.Code == agentproto.CodeDureeMax {
		l.DerniereErreur = erreurDureeMax(duree)
	}
	var lancePar any
	if l.UtilisateurID > 0 {
		var n int
		if h.d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM utilisateurs WHERE id = ?`, l.UtilisateurID).Scan(&n); n > 0 {
			lancePar = l.UtilisateurID
		}
	}
	params, _ := json.Marshal(l.Params)
	etapes, _ := json.Marshal(l.Etapes)
	if len(l.Lignes) > lignesGardees {
		l.Lignes = l.Lignes[len(l.Lignes)-lignesGardees:]
	}
	var existe int
	if err := h.d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE id = ?`, l.ID).Scan(&existe); err != nil || existe > 0 {
		if err != nil {
			log.Printf("executions: execution.locale %s : %v", l.ID, err)
		}
		return
	}
	chemin, err := ecrireSortie(h.d, boitierID, l.ID, l.Lignes)
	if err != nil {
		log.Printf("executions: sortie de %s : %v", l.ID, err)
	}
	res, err := h.d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO executions (id, boitier_id, site_id, script_id, slug, version, local, lance_par, technicien,
		origine, params, connexion, destination, etat, etapes, debut, fin, code, derniere_erreur, sortie)
		VALUES (?, ?, (SELECT site_id FROM boitiers WHERE id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, boitierID, boitierID, scriptID, l.Slug, l.Version, l.Local, lancePar, nulSiVide(l.Technicien), l.Origine, string(params),
		nulSiVide(l.Connexion), nulSiVide(l.Destination), etat, string(etapes), l.Debut, l.Fin, l.Code, nulSiVide(l.DerniereErreur), nulSiVide(chemin))
	if err != nil {
		log.Printf("executions: execution.locale %s : %v", l.ID, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	rangerEnAttente(ctx, h.d, boitierID, l.ID)
	if etat == EtatEchec || etat == EtatInterrompue {
		var u *app.Utilisateur
		if l.Technicien != "" {
			u = &app.Utilisateur{Nom: l.Technicien}
		}
		h.signalerEchec(boitierID, l.ID, l.Slug+" "+l.Version, u, l.DerniereErreur)
	}
}

// nommerConnexions gives each row the name of its connection, the list of
// each box's connections being read only once.
func nommerConnexions(ctx context.Context, d *app.Deps, l []ligneExecution) error {
	parBoitier := map[int64][]connexions.Connexion{}
	for i := range l {
		c := strings.TrimPrefix(l[i].Connexion, "console:")
		switch {
		case c == "":
			continue
		case c == cShell:
			l[i].NomConnexion = i18n.TC(ctx, "executions.terminal.shell")
			continue
		}
		cs, ok := parBoitier[l[i].BoitierID]
		if !ok {
			var err error
			if cs, err = connexions.Liste(ctx, d, l[i].BoitierID); err != nil {
				return err
			}
			parBoitier[l[i].BoitierID] = cs
		}
		l[i].NomConnexion = c
		for _, x := range cs {
			if strings.TrimPrefix(x.Valeur, "console:") == c {
				l[i].NomConnexion = x.Nom
				break
			}
		}
	}
	return nil
}
