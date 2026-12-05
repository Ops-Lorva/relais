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

// dureeMaxPlafond : duree_max d'un script, 4 h au plus (docs/en/scripts.md).
const dureeMaxPlafond = 4 * time.Hour

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// boitier est un boîtier vu par un utilisateur.
type boitier struct {
	ID     int64
	Nom    string
	Site   string
	siteID *int64
	// SansScripts : l'agent annoncé précède agentproto.VersionAgentScripts
	// et ignore les scripts.
	SansScripts bool
	EnLigne     bool
}

// Titre rend « Relais-04 · Clinique Nord » ou « Relais-04 ».
func (b boitier) Titre() string {
	if b.Site == "" {
		return b.Nom
	}
	return b.Nom + " · " + b.Site
}

// lireBoitier lit le boîtier id s'il est visible par u ; ErrIntrouvable
// sinon (absent, révoqué ou d'un autre site).
func (h *hub) lireBoitier(ctx context.Context, u *app.Utilisateur, id int64) (boitier, error) {
	var b boitier
	var site sql.NullInt64
	var version string
	filtre, args := auth.FiltreBoitiers(u, "b")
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

// boitierVisible lit le boîtier {id} de la requête ; absent ou invisible :
// 404, déjà écrit.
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
	return b, true
}

// script est un script signé du catalogue.
type script struct {
	ID                  int64
	Nom, Slug, Version  string
	Public, Description string
	m                   manifeste.Manifeste
}

// Etapes rend les étapes du manifeste.
func (s script) Etapes() []string { return s.m.Etapes }

// Sensible dit si lancer le script exige l'élévation : il joint un
// équipement (console ou réseau) ou prend un identifiant du coffre.
func (s script) Sensible() bool {
	if slices.Contains(s.m.Besoin, "equipement") || slices.Contains(s.m.Besoin, "console") {
		return true
	}
	return slices.ContainsFunc(s.m.Parametres, func(p manifeste.Parametre) bool { return p.Type == "identifiant" })
}

// requeteScripts lit les scripts signés non retirés du catalogue.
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

// lireScript lit le script signé id ; ErrIntrouvable s'il n'est pas signé,
// retiré ou inconnu.
func lireScript(ctx context.Context, d *app.Deps, id int64) (script, error) {
	s, err := scannerScript(d.DB.QueryRowContext(ctx, requeteScripts+` AND s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrIntrouvable
	}
	return s, err
}

// scriptsSignes rend les scripts signés, par nom puis version.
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

// scriptDemande lit le script {script} de la requête ; 404 sinon.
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

// dureeMax rend la duree_max du script, 4 h au plus.
func dureeMax(m manifeste.Manifeste) time.Duration {
	d, err := time.ParseDuration(m.DureeMax)
	if err != nil || d <= 0 || d > dureeMaxPlafond {
		return dureeMaxPlafond
	}
	return d
}

// lancer sert POST /devices/{id}/scripts/{script} : valide le formulaire,
// prépare les fichiers, lit les secrets et envoie execution.lancer. Un
// script sensible (Sensible), ou un fichier d'un dossier sensible passé en
// paramètre, exige l'élévation.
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

// fichierSensiblePoste dit si l'un des fichiers postés dans un paramètre
// fichier du script est rangé dans un dossier sensible. Un fichier
// invisible ou inconnu n'en est pas un ici : la validation le refuse.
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

// refus est un lancement refusé : code HTTP, message général, erreurs par
// champ (clés i18n).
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

// executerLancement valide les valeurs postées (formulaire analysé),
// prépare et lance le script s sur b au nom de l'utilisateur ; rend l'id
// de l'exécution, ou le refus à montrer.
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
	// Les listes lues sur l'équipement sont celles de la connexion postée.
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

// Champs d'un identifiant saisi à la main (comme sur la page locale du
// boîtier), et variable de chacun (agentproto.VariableIdentifiant).
var champsManuels = []struct{ Suffixe, Variable string }{
	{"__user", "USER"}, {"__pass", "PASS"}, {"__enable", "ENABLE"},
}

// identifiantsManuels rend, par champ identifiant Manuel, l'identifiant
// saisi à la main (<id>__user, __pass, __enable), s'il a un utilisateur.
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

// aValider rend les champs à valider : un identifiant saisi à la main
// n'est pas choisi dans le coffre (son choix posté est ignoré).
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

// valeursPostees rend le formulaire posté ; une saisie libre
// (<champ>__libre) remplace le choix de la liste.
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

// premiere rend la première valeur de l, "" sinon.
func premiere(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return l[0]
}

// preparation est un lancement validé, prêt à partir.
type preparation struct {
	lancer      agentproto.ExecutionLancer
	gardes      map[string]string // paramètres gardés, sans secret
	fichiers    []int64           // fichiers de la bibliothèque à préparer
	identifiant int64
}

// preparer traduit les valeurs validées : secrets à part (mot_de_passe,
// identifiant), fichiers vérifiés, identifiant choisi parmi ceux du
// boîtier et du port de la connexion, et, hors admin, seulement vers une
// connexion déclarée (identifiants.CoffrePermis, revérifié ici) ; un
// identifiant de manuels (saisi à la main) part tel quel.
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
	// Sans connexion, le script choisit seul sa cible : pas déclarée.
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
				// Fichier sensible : élévation, site du boîtier, droit d'agir.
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

// demarrerExecution signe le lancement (script signé, décision 6 : la
// ligne executions précède execution.lancer), l'inscrit et l'envoie, ou
// prépare d'abord ses fichiers.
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
	if len(p.fichiers) == 0 {
		h.inscrire(e)
		h.demarrer(e, duree)
		return nil
	}
	for _, f := range p.fichiers {
		e.attente[f] = true
	}
	e.duree = duree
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

// recevoirFichierPret lance les exécutions qui n'attendaient plus que ce
// fichier.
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

// recevoirFichierErreur clôt en échec les exécutions qui attendaient ce
// fichier.
func (h *hub) recevoirFichierErreur(boitierID int64, m agentproto.Message) {
	var f agentproto.FichierErreur
	if err := m.Lire(&f); err != nil {
		return
	}
	for _, e := range h.attendant(boitierID, f.ID) {
		h.finir(boitierID, e.id, agentproto.ExecutionFin{ID: e.id}, EtatEchec, erreurFichier)
	}
}

// attendant rend les exécutions du boîtier qui attendent le fichier.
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
