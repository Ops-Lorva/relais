package executions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// dureeMaxPlafond: a script's duree_max, 4 h at most (docs/en/scripts.md).
const dureeMaxPlafond = 4 * time.Hour

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// boitier is a box as seen by a user.
type boitier struct {
	ID     int64
	Nom    string
	Site   string
	siteID *int64
	// SansScripts: the announced agent predates
	// agentproto.VersionAgentScripts and ignores the scripts.
	SansScripts bool
	EnLigne     bool
}

// Titre returns "Relais-04 · Clinique Nord" or "Relais-04".
func (b boitier) Titre() string {
	if b.Site == "" {
		return b.Nom
	}
	return b.Nom + " · " + b.Site
}

// lireBoitier reads box id if it is visible to u; ErrIntrouvable
// otherwise (absent, revoked, of another site, or without a site for a
// non-admin, as filtreExecutions).
func (h *hub) lireBoitier(ctx context.Context, u *app.Utilisateur, id int64) (boitier, error) {
	var b boitier
	var site sql.NullInt64
	var version string
	filtre, args := filtreExecutions(u)
	err := h.d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.version_agent, '') FROM boitiers b
		LEFT JOIN sites s ON s.id = b.site_id WHERE b.id = ? AND b.revoque_le IS NULL AND `+filtre, append([]any{id}, args...)...).
		Scan(&b.ID, &b.Nom, &site, &b.Site, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrIntrouvable
	}
	if err != nil {
		return b, err
	}
	if site.Valid {
		b.siteID = &site.Int64
	}
	b.SansScripts = agentproto.AgentSansScripts(version)
	b.EnLigne = h.d.Agents.EnLigne(b.ID)
	return b, nil
}

// boitierVisible reads the request's box {id}; absent or invisible: 404,
// already written.
func (h *hub) boitierVisible(w http.ResponseWriter, r *http.Request) (boitier, bool) {
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.device_not_found"))
		return boitier{}, false
	}
	b, err := h.lireBoitier(ctx, app.UtilisateurDe(ctx), id)
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.device_not_found"))
		return b, false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return b, false
	}
	// A lite box runs no script: every route of the box refuses it.
	if h.d.Agents.Lite(b.ID) {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "executions.error.lite"))
		return b, false
	}
	return b, true
}

// script is a signed script of the catalog.
type script struct {
	ID                  int64
	Nom, Slug, Version  string
	Public, Description string
	m                   manifeste.Manifeste
}

// Etapes returns the manifest's steps.
func (s script) Etapes() []string { return s.m.Etapes }

// Sensible says whether launching the script requires elevation: it
// reaches a device (console or network) or takes a vault credential.
func (s script) Sensible() bool {
	if slices.Contains(s.m.Besoin, "equipement") || slices.Contains(s.m.Besoin, "console") {
		return true
	}
	return slices.ContainsFunc(s.m.Parametres, func(p manifeste.Parametre) bool { return p.Type == "identifiant" })
}

// requeteScripts reads the signed, non-removed scripts of the catalog.
const requeteScripts = `SELECT s.id, IFNULL(s.nom, ''), IFNULL(s.slug, ''), IFNULL(s.version, ''), IFNULL(s.public, ''), IFNULL(s.manifeste, '')
	FROM scripts s WHERE s.retire_le IS NULL
	AND EXISTS (SELECT 1 FROM signatures g WHERE g.type = 'script' AND g.objet_id = s.id AND g.sha256 IS NOT NULL)`

func scannerScript(sc interface{ Scan(...any) error }) (script, error) {
	var s script
	var brut string
	if err := sc.Scan(&s.ID, &s.Nom, &s.Slug, &s.Version, &s.Public, &brut); err != nil {
		return s, err
	}
	m, err := manifeste.Lire([]byte(brut))
	if err != nil {
		return s, err
	}
	s.m, s.Description = m, m.Description
	if s.Nom == "" {
		s.Nom = s.Slug
	}
	return s, nil
}

// lireScript reads signed script id; ErrIntrouvable if it is not signed,
// removed or unknown.
func lireScript(ctx context.Context, d *app.Deps, id int64) (script, error) {
	s, err := scannerScript(d.DB.QueryRowContext(ctx, requeteScripts+` AND s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrIntrouvable
	}
	return s, err
}

// scriptsSignes returns the signed scripts, by name then version.
func scriptsSignes(ctx context.Context, d *app.Deps) ([]script, error) {
	rows, err := d.DB.QueryContext(ctx, requeteScripts+` ORDER BY s.nom COLLATE NOCASE, s.version, s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []script
	for rows.Next() {
		s, err := scannerScript(rows)
		if err != nil {
			log.Printf("executions: manifeste illisible : %v", err)
			continue
		}
		l = append(l, s)
	}
	return l, rows.Err()
}

// scriptDemande reads the request's script {script}; 404 otherwise.
func (h *hub) scriptDemande(w http.ResponseWriter, r *http.Request, valeur string) (script, bool) {
	ctx := r.Context()
	id, err := strconv.ParseInt(valeur, 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.script_not_found"))
		return script{}, false
	}
	s, err := lireScript(ctx, h.d, id)
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "executions.error.script_not_found"))
		return s, false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return s, false
	}
	return s, true
}

// dureeMax returns the script's duree_max, 4 h at most.
func dureeMax(m manifeste.Manifeste) time.Duration {
	d, err := time.ParseDuration(m.DureeMax)
	if err != nil || d <= 0 || d > dureeMaxPlafond {
		return dureeMaxPlafond
	}
	return d
}

// lancer serves POST /devices/{id}/scripts/{script}: validates the form,
// prepares the files, reads the secrets and sends execution.lancer. A
// sensitive script (Sensible), or a file from a sensitive folder passed as
// a parameter, requires elevation.
func (h *hub) lancer(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	s, ok := h.scriptDemande(w, r, r.PathValue("script"))
	if !ok {
		return
	}
	if s.Sensible() || h.fichierSensiblePoste(r, s) {
		auth.ExigerElevation(h.d, func(w http.ResponseWriter, r *http.Request) { h.lancerScript(w, r, b, s) })(w, r)
		return
	}
	h.lancerScript(w, r, b, s)
}

// fichierSensiblePoste says whether one of the files posted in a file
// parameter of the script is filed in a sensitive folder. An invisible or
// unknown file is not one here: the validation refuses it.
func (h *hub) fichierSensiblePoste(r *http.Request, s script) bool {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	for _, p := range s.m.Parametres {
		if p.Type != "fichier" {
			continue
		}
		for _, x := range strings.Fields(r.PostFormValue(p.ID)) {
			id, err := strconv.ParseInt(x, 10, 64)
			if err != nil || bibliotheque.FichierVisible(ctx, h.d, u, id) != nil {
				continue
			}
			if sensible, err := bibliotheque.Sensible(ctx, h.d, id); err != nil || sensible {
				return true
			}
		}
	}
	return false
}

// refus is a refused launch: HTTP code, general message, errors per field
// (i18n keys).
type refus struct {
	code    int
	message string
	champs  map[string]string
}

func (h *hub) lancerScript(w http.ResponseWriter, r *http.Request, b boitier, s script) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		h.afficherFormulaire(w, r, b, s, false, nil, refus{code: http.StatusBadRequest, message: i18n.TC(ctx, "executions.error.form")})
		return
	}
	valeurs := valeursPostees(r)
	id, rf, err := h.executerLancement(r, b, s, valeurs)
	switch {
	case err != nil:
		erreurInterne(w, r, err)
	case rf != nil:
		h.afficherFormulaire(w, r, b, s, false, valeurs, *rf)
	default:
		http.Redirect(w, r, "/executions/"+id, http.StatusSeeOther)
	}
}

// executerLancement validates the posted values (parsed form), prepares
// and launches script s on b in the user's name; returns the execution's
// id, or the refusal to show.
func (h *hub) executerLancement(r *http.Request, b boitier, s script, valeurs map[string][]string) (string, *refus, error) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if b.SansScripts {
		return "", &refus{code: http.StatusConflict, message: i18n.TC(ctx, "executions.error.agent_outdated")}, nil
	}
	if !b.EnLigne {
		return "", &refus{code: http.StatusConflict, message: i18n.TC(ctx, "executions.error.offline")}, nil
	}
	listes, _ := h.lireListes(ctx, b.ID, s.Slug, s.Version, s.m, false)
	// The lists read on the device are those of the posted connection.
	champs, _, err := h.champs(ctx, u, b, s.m, listes, premiere(valeurs[formulaire.ChampConnexion]))
	if err != nil {
		return "", nil, err
	}
	manuels := identifiantsManuels(r, champs)
	defer func() {
		for _, m := range manuels {
			clear(m)
		}
	}()
	ok, errs := formulaire.Valider(aValider(champs, manuels, valeurs), valeurs)
	if len(errs) > 0 {
		return "", &refus{code: http.StatusUnprocessableEntity, message: i18n.TC(ctx, "executions.error.form"), champs: errs}, nil
	}
	p, rf := h.preparer(ctx, u, b, s, champs, ok, manuels)
	if rf != nil {
		return "", rf, nil
	}
	if err := h.demarrerExecution(ctx, u, b, s, p); err != nil {
		var rf refus
		if errors.As(err, &rf) {
			return "", &rf, nil
		}
		return "", nil, err
	}
	return p.lancer.ID, nil, nil
}

func (r refus) Error() string { return r.message }

// Fields of a credential entered by hand (as on the box's local page), and
// the variable of each (agentproto.VariableIdentifiant).
var champsManuels = []struct{ Suffixe, Variable string }{
	{"__user", "USER"}, {"__pass", "PASS"}, {"__enable", "ENABLE"},
}

// identifiantsManuels returns, per Manuel credential field, the credential
// entered by hand (<id>__user, __pass, __enable), if it has a user.
func identifiantsManuels(r *http.Request, champs []formulaire.Champ) map[string]map[string]string {
	m := map[string]map[string]string{}
	for _, c := range champs {
		if c.Type != "identifiant" || !c.Manuel || r.PostFormValue(c.ID+"__user") == "" {
			continue
		}
		m[c.ID] = map[string]string{}
		for _, k := range champsManuels {
			if x := r.PostFormValue(c.ID + k.Suffixe); x != "" {
				m[c.ID][k.Variable] = x
			}
		}
	}
	return m
}

// aValider returns the fields to validate: a credential entered by hand is
// not chosen from the vault (its posted choice is ignored).
func aValider(champs []formulaire.Champ, manuels map[string]map[string]string, valeurs map[string][]string) []formulaire.Champ {
	l := slices.Clone(champs)
	for i, c := range l {
		if manuels[c.ID] != nil {
			l[i] = formulaire.Champ{ID: c.ID, Type: "texte", VisibleSi: c.VisibleSi}
			delete(valeurs, c.ID)
		}
	}
	return l
}

// valeursPostees returns the posted form; a free entry (<champ>__libre)
// replaces the list's choice.
func valeursPostees(r *http.Request) map[string][]string {
	v := map[string][]string{}
	for k, l := range r.PostForm {
		if k == "elevation" || strings.HasSuffix(k, "__libre") {
			continue
		}
		v[k] = l
	}
	for k, l := range r.PostForm {
		if champ, ok := strings.CutSuffix(k, "__libre"); ok && len(l) == 1 && strings.TrimSpace(l[0]) != "" {
			v[champ] = []string{l[0]}
		}
	}
	return v
}

// premiere returns the first value of l, "" otherwise.
func premiere(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}

// preparation is a validated launch, ready to go.
type preparation struct {
	lancer      agentproto.ExecutionLancer
	gardes      map[string]string // parameters kept, without secrets
	fichiers    []int64           // library files to prepare
	identifiant int64
}

// preparer translates the validated values: secrets apart (mot_de_passe,
// identifiant), files checked, credential chosen among those of the box
// and of the connection's port, and, except for the admin, only to a
// declared connection (identifiants.CoffrePermis, rechecked here); a
// credential from manuels (entered by hand) goes as is.
func (h *hub) preparer(ctx context.Context, u *app.Utilisateur, b boitier, s script, champs []formulaire.Champ, ok map[string]string, manuels map[string]map[string]string) (*preparation, *refus) {
	p := &preparation{
		lancer: agentproto.ExecutionLancer{ID: nouvelID(), Params: map[string]string{}, Secrets: map[string]string{},
			UtilisateurID: u.ID, Origine: agentproto.OrigineHub},
		gardes: map[string]string{},
	}
	p.lancer.Connexion = ok[formulaire.ChampConnexion]
	p.lancer.Destination = ok[formulaire.ChampDestination]
	port, _ := strings.CutPrefix(p.lancer.Connexion, "console:")
	if port == p.lancer.Connexion {
		port = ""
	}
	invalide := func(champ, cle string) *refus {
		return &refus{code: http.StatusUnprocessableEntity, message: i18n.TC(ctx, "executions.error.form"), champs: map[string]string{champ: cle}}
	}
	// Without a connection, the script chooses its target alone: not
	// declared.
	declaree := port != ""
	if !declaree && p.lancer.Connexion != "" {
		_, l, err := h.connexions(ctx, u, b)
		declaree = err == nil && slices.Contains(l, p.lancer.Connexion)
	}
	for _, c := range champs {
		if m := manuels[c.ID]; m != nil && c.Type == "identifiant" {
			for k, x := range m {
				p.lancer.Secrets[agentproto.VariableIdentifiant(c.ID, k)] = x
			}
			continue
		}
		v, present := ok[c.ID]
		if !present || strings.HasPrefix(c.ID, "_") {
			continue
		}
		switch c.Type {
		case "mot_de_passe":
			if v != "" {
				p.lancer.Secrets[agentproto.VariableParam(c.ID)] = v
			}
			continue
		case "identifiant":
			if v == "" {
				break
			}
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, invalide(c.ID, "executions.error.credential")
			}
			if !identifiants.CoffrePermis(u, declaree) {
				return nil, invalide(c.ID, formulaire.ErreurCoffre)
			}
			permis, _ := identifiants.Choisir(ctx, h.d, u, b.ID, port)
			if !slices.ContainsFunc(permis, func(o formulaire.Option) bool { return o.Valeur == v }) {
				return nil, invalide(c.ID, "executions.error.credential")
			}
			sec, err := identifiants.Secrets(ctx, h.d, u, id)
			if err != nil {
				return nil, invalide(c.ID, "executions.error.credential")
			}
			for k, x := range sec {
				p.lancer.Secrets[agentproto.VariableIdentifiant(c.ID, k)] = x
			}
			clear(sec)
			if p.identifiant == 0 {
				p.identifiant = id
			}
		case "fichier":
			var noms []string
			for _, x := range strings.Fields(v) {
				id, err := strconv.ParseInt(x, 10, 64)
				if err != nil || bibliotheque.FichierVisible(ctx, h.d, u, id) != nil {
					return nil, invalide(c.ID, "executions.error.file")
				}
				// Sensitive file: elevation, box's site, right to act.
				if _, err := transferts.ControlerSensible(ctx, h.d.DB, u, b.siteID, id); err != nil {
					return nil, invalide(c.ID, "executions.error.file")
				}
				var nom, md5 string
				var taille int64
				if err := h.d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, ''), IFNULL(md5, ''), IFNULL(taille, 0) FROM fichiers WHERE id = ?`, id).
					Scan(&nom, &md5, &taille); err != nil {
					return nil, invalide(c.ID, "executions.error.file")
				}
				if !slices.Contains(p.fichiers, id) {
					p.fichiers = append(p.fichiers, id)
				}
				noms = append(noms, nom)
				if len(noms) == 1 {
					p.lancer.Params[c.ID+"_md5"] = md5
					p.lancer.Params[c.ID+"_taille"] = itoa(taille)
				}
			}
			p.gardes[c.ID] = strings.Join(noms, " ")
			p.lancer.Params[c.ID] = strings.Join(noms, " ")
			continue
		}
		p.lancer.Params[c.ID] = v
		p.gardes[c.ID] = v
	}
	return p, nil
}

// demarrerExecution signs the launch (signed script, decision 6: the
// executions row precedes execution.lancer), records it and sends it, or
// first prepares its files.
func (h *hub) demarrerExecution(ctx context.Context, u *app.Utilisateur, b boitier, s script, p *preparation) error {
	sp, err := publication.ScriptSigne(ctx, h.d, s.ID)
	if err != nil {
		clear(p.lancer.Secrets)
		if errors.Is(err, publication.ErrNonSigne) || errors.Is(err, publication.ErrIntrouvable) {
			return refus{code: http.StatusConflict, message: i18n.TC(ctx, "executions.error.unsigned")}
		}
		return err
	}
	p.lancer.Script = sp
	etat := EtatEnCours
	if len(p.fichiers) > 0 {
		etat = EtatPreparation
	}
	params, _ := json.Marshal(p.gardes)
	var identifiant any
	if p.identifiant != 0 {
		identifiant = p.identifiant
	}
	if _, err := h.d.DB.ExecContext(ctx, `INSERT INTO executions (id, boitier_id, site_id, script_id, slug, version, local, lance_par, origine,
		params, identifiant_id, connexion, destination, etat, etapes, debut) VALUES (?, ?, ?, ?, ?, ?, 0, ?, 'hub', ?, ?, ?, ?, ?, '[]', ?)`,
		p.lancer.ID, b.ID, b.siteID, s.ID, sp.Slug, sp.Version, u.ID, string(params), identifiant, nulSiVide(p.lancer.Connexion),
		nulSiVide(p.lancer.Destination), etat, time.Now().Unix()); err != nil {
		clear(p.lancer.Secrets)
		return err
	}
	if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &b.ID, "executions.audit.started", p.lancer.ID+" "+sp.Slug+" "+sp.Version); err != nil {
		log.Printf("executions: journal : %v", err)
	}
	l := p.lancer
	e := &execution{id: l.ID, boitierID: b.ID, script: sp.Slug + " " + sp.Version, lanceur: u, envoi: &l, etat: etat,
		attente: map[int64]bool{}, etapes: map[int]agentproto.ExecutionEtat{}, signal: make(chan struct{})}
	duree := dureeMax(s.m)
	e.duree = duree
	if len(p.fichiers) == 0 {
		h.inscrire(e)
		h.demarrer(e, duree)
		return nil
	}
	for _, f := range p.fichiers {
		e.attente[f] = true
	}
	e.minuteur = time.AfterFunc(delaiPreparation, func() {
		h.finir(b.ID, l.ID, agentproto.ExecutionFin{ID: l.ID}, EtatEchec, erreurFichier)
	})
	h.inscrire(e)
	service := min(duree+margeFin+delaiPreparation, transferts.DureeMax)
	for _, f := range p.fichiers {
		if _, err := transferts.Preparer(ctx, h.d, u, b.ID, f, service); err != nil {
			log.Printf("executions: préparation du fichier %d pour %s : %v", f, l.ID, err)
			h.finir(b.ID, l.ID, agentproto.ExecutionFin{ID: l.ID}, EtatEchec, erreurFichier)
			return nil
		}
	}
	return nil
}

// recevoirFichierPret launches the executions that were only waiting for
// this file.
func (h *hub) recevoirFichierPret(boitierID int64, m agentproto.Message) {
	var p agentproto.FichierPret
	if err := m.Lire(&p); err != nil {
		return
	}
	for _, e := range h.attendant(boitierID, p.ID) {
		e.mu.Lock()
		delete(e.attente, p.ID)
		pret := len(e.attente) == 0 && e.envoi != nil
		duree := e.duree
		e.mu.Unlock()
		if pret {
			h.demarrer(e, duree)
		}
	}
}

// recevoirFichierErreur closes as failed the executions that were waiting
// for this file.
func (h *hub) recevoirFichierErreur(boitierID int64, m agentproto.Message) {
	var f agentproto.FichierErreur
	if err := m.Lire(&f); err != nil {
		return
	}
	for _, e := range h.attendant(boitierID, f.ID) {
		h.finir(boitierID, e.id, agentproto.ExecutionFin{ID: e.id}, EtatEchec, erreurFichier)
	}
}

// attendant returns the box's executions waiting for the file.
func (h *hub) attendant(boitierID, fichierID int64) []*execution {
	h.mu.Lock()
	defer h.mu.Unlock()
	var l []*execution
	for _, e := range h.enCours {
		if e.boitierID != boitierID {
			continue
		}
		e.mu.Lock()
		if e.attente[fichierID] {
			l = append(l, e)
		}
		e.mu.Unlock()
	}
	return l
}
