package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/transferts"
)

// Durees: offered validity durations, in days (decision 6: 7 at most).
var Durees = []int{1, 3, 7}

// paramLibererFlash: the script's checkbox parameter that receives the
// consent to free the flash (inactive files only, decision 7).
const paramLibererFlash = "liberer_flash"

// paramModeles: the script's text parameter that receives the models
// targeted by the image; empty, it takes the file's compatibility (the
// script checks the model at launch, without inventory).
const paramModeles = "modeles"

// modelesMax bounds the list of models passed on.
const modelesMax = 512

// titreMax bounds the title shown to the customer.
const titreMax = 120

// Demande is what a technician prepares. Connexion: value of a connection
// of the box (connexions.Liste: "console:<port>", "ssh:<adresse>").
// FichierID fills in the script's first file parameter, IdentifiantID its
// first credential parameter (read at launch only). Jours: one of the
// Durees. Empty Titre: script name and displayed name of the connection.
// Modeles fills in the script's modeles parameter; empty, the file's
// compatibility.
type Demande struct {
	BoitierID     int64
	Connexion     string
	ScriptID      int64
	FichierID     int64
	IdentifiantID int64
	LibererFlash  bool
	Jours         int
	Titre         string
	Modeles       string
}

// boitier is what the package reads of a box.
type boitier struct {
	ID     int64
	Nom    string
	siteID *int64
}

// lireBoitier returns the non-revoked box if it is visible to u;
// ErrIntrouvable otherwise.
func lireBoitier(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (boitier, error) {
	b := boitier{ID: id}
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT nom, site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, id).Scan(&b.Nom, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrIntrouvable
	}
	if err != nil {
		return b, err
	}
	if site.Valid {
		b.siteID = &site.Int64
	}
	if !auth.PeutVoirSite(u, b.siteID) {
		return boitier{}, ErrIntrouvable
	}
	return b, nil
}

// script is a customer-public script published to the box.
type script struct {
	ID  int64
	Nom string
	sp  agentproto.ScriptPublie
	m   manifeste.Manifeste
}

// lireScript returns signed script scriptID if it is customer public and
// published to the box; ErrPublic otherwise.
func lireScript(ctx context.Context, d *app.Deps, boitierID, scriptID int64) (script, error) {
	s := script{ID: scriptID}
	var brut string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, ''), IFNULL(manifeste, '') FROM scripts WHERE id = ? AND retire_le IS NULL`, scriptID).Scan(&s.Nom, &brut)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrPublic
	}
	if err != nil {
		return s, err
	}
	if s.m, err = manifeste.Lire([]byte(brut)); err != nil {
		return s, fmt.Errorf("%w : manifeste illisible", ErrPublic)
	}
	if s.sp, err = publication.ScriptSigne(ctx, d, scriptID); err != nil {
		return s, fmt.Errorf("%w : %v", ErrPublic, err)
	}
	if s.sp.Public != "client" {
		return s, ErrPublic
	}
	publies, err := publication.Liste(ctx, d, boitierID)
	if err != nil {
		return s, err
	}
	if !slices.ContainsFunc(publies, func(p agentproto.ScriptPublie) bool { return p.Slug == s.sp.Slug && p.Version == s.sp.Version }) {
		return s, ErrPublic
	}
	return s, nil
}

// scriptsClient returns the customer-public scripts published to the box,
// by name.
func scriptsClient(ctx context.Context, d *app.Deps, boitierID int64) ([]script, error) {
	publies, err := publication.Liste(ctx, d, boitierID)
	if err != nil {
		return nil, err
	}
	var l []script
	for _, p := range publies {
		if p.Public != "client" {
			continue
		}
		var id int64
		err := d.DB.QueryRowContext(ctx, `SELECT id FROM scripts WHERE slug = ? AND version = ? AND retire_le IS NULL ORDER BY id DESC LIMIT 1`,
			p.Slug, p.Version).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s, err := lireScript(ctx, d, boitierID, id)
		if errors.Is(err, ErrPublic) {
			continue
		}
		if err != nil {
			return nil, err
		}
		l = append(l, s)
	}
	slices.SortStableFunc(l, func(a, b script) int { return strings.Compare(strings.ToLower(a.Nom), strings.ToLower(b.Nom)) })
	return l, nil
}

// fichier is a library file.
type fichier struct {
	ID                             int64
	Nom, Type, Compat, SHA512, MD5 string
	Taille                         int64
	siteID                         *int64
	sensible                       bool // filed in a sensitive folder
}

// lireFichier returns the file if it is visible to u, from the library or
// the box's site, and of type filtre (empty: any type); ErrFichier
// otherwise.
func lireFichier(ctx context.Context, d *app.Deps, u *app.Utilisateur, b boitier, id int64, filtre string) (fichier, error) {
	if id <= 0 || bibliotheque.FichierVisible(ctx, d, u, id) != nil {
		return fichier{}, ErrFichier
	}
	f := fichier{ID: id}
	var site sql.NullInt64
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(f.nom, ''), IFNULL(f.type, ''), IFNULL(f.compatibilite, ''), IFNULL(f.sha512, ''), IFNULL(f.md5, ''),
		IFNULL(f.taille, 0), d.site_id FROM fichiers f JOIN dossiers d ON d.id = f.dossier_id WHERE f.id = ?`, id).
		Scan(&f.Nom, &f.Type, &f.Compat, &f.SHA512, &f.MD5, &f.Taille, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrFichier
	}
	if err != nil {
		return f, err
	}
	if site.Valid {
		f.siteID = &site.Int64
		if b.siteID == nil || *b.siteID != site.Int64 {
			return f, ErrFichier
		}
	}
	if filtre != "" && !strings.EqualFold(f.Type, filtre) {
		return f, ErrFichier
	}
	// Sensitive file: elevation, box of its site, right to act.
	sensible, err := transferts.ControlerSensible(ctx, d.DB, u, b.siteID, id)
	switch {
	case errors.Is(err, transferts.ErrElevation), errors.Is(err, transferts.ErrSensible), errors.Is(err, transferts.ErrIntrouvable):
		return f, ErrFichier
	case err != nil:
		return f, err
	}
	f.sensible = sensible
	return f, nil
}

// modelesDe returns the file's compatibility list as "a,b,c" (the format
// of the modeles parameter), "" without a list.
func modelesDe(f fichier) string {
	var l []string
	for _, x := range strings.FieldsFunc(f.Compat, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if x = strings.TrimSpace(x); x != "" {
			l = append(l, x)
		}
	}
	return strings.Join(l, ",")
}

// valeurModeles returns the value of the modeles parameter: the entry,
// otherwise the file's compatibility; ErrDemande if it goes outside the
// manifest's pattern or modelesMax.
func valeurModeles(p manifeste.Parametre, saisie string, f fichier) (string, error) {
	v := strings.TrimSpace(saisie)
	if v == "" {
		v = modelesDe(f)
	}
	if v == "" {
		return "", nil
	}
	if len(v) > modelesMax || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' }) {
		return "", fmt.Errorf("%w : modèles", ErrDemande)
	}
	if p.Motif != "" {
		m, err := regexp.Compile(p.Motif)
		if err != nil || !m.MatchString(v) {
			return "", fmt.Errorf("%w : modèles hors motif", ErrDemande)
		}
	}
	return v, nil
}

// connexionDe returns the box's connection valeur (connexions.Liste: its
// consoles and its non-removed declared addresses); ErrConnexion
// otherwise.
func connexionDe(ctx context.Context, d *app.Deps, boitierID int64, valeur string) (connexions.Connexion, error) {
	l, err := connexions.Liste(ctx, d, boitierID)
	if err != nil {
		return connexions.Connexion{}, err
	}
	for _, c := range l {
		if c.Valeur == valeur {
			return c, nil
		}
	}
	return connexions.Connexion{}, ErrConnexion
}

// portDe returns the port of a console connection, "" otherwise.
func portDe(connexion string) string {
	if p, ok := strings.CutPrefix(connexion, "console:"); ok {
		return p
	}
	return ""
}

// identifiantPermis says whether credential id is offered to u for the
// box and the connection (scope of the box, of its site or of the port).
func identifiantPermis(ctx context.Context, d *app.Deps, u *app.Utilisateur, b boitier, connexion string, id int64) bool {
	l, _ := identifiants.Choisir(ctx, d, u, b.ID, portDe(connexion))
	v := strconv.FormatInt(id, 10)
	for _, o := range l {
		if o.Valeur == v {
			return true
		}
	}
	return false
}

// valeurDefaut returns the default of a manifest parameter as text.
func valeurDefaut(v any) string {
	if b, ok := v.(bool); ok {
		return strconv.FormatBool(b)
	}
	return fmt.Sprint(v)
}

// Preparer records the operation and sends it to the box if it is online
// (otherwise at its connection); returns its id. u must be admin or
// technician of the box's site; elevation is required by the route.
// Checks: connection of the box, customer-public script published to the
// box, visible file of the library or the site, credential within the
// box's scope. The model and the space are checked at launch by the
// script (refusal at the slightest doubt): the hub keeps no inventory.
// The file is served to the box until the operation's deadline.
func Preparer(ctx context.Context, d *app.Deps, u *app.Utilisateur, dem Demande) (int64, error) {
	b, err := lireBoitier(ctx, d, u, dem.BoitierID)
	if err != nil {
		return 0, err
	}
	if !peutPreparer(u, b.siteID) {
		return 0, ErrInterdit
	}
	if d.Agents.Lite(b.ID) {
		return 0, ErrLite
	}
	if ancien, err := agentSansOperations(ctx, d, b.ID); err != nil {
		return 0, err
	} else if ancien {
		return 0, ErrAgentAncien
	}
	if !slices.Contains(Durees, dem.Jours) {
		return 0, fmt.Errorf("%w : durée %d", ErrDemande, dem.Jours)
	}
	c, err := connexionDe(ctx, d, b.ID, dem.Connexion)
	if err != nil {
		return 0, err
	}
	s, err := lireScript(ctx, d, b.ID, dem.ScriptID)
	if err != nil {
		return 0, err
	}
	params := map[string]string{}
	var f fichier
	champFichier, champIdentifiant := false, false
	var modeles *manifeste.Parametre
	for _, p := range s.m.Parametres {
		switch {
		case p.Type == "fichier" && !champFichier:
			champFichier = true
			if dem.FichierID == 0 && !p.Requis {
				continue
			}
			if f, err = lireFichier(ctx, d, u, b, dem.FichierID, p.Filtre); err != nil {
				return 0, err
			}
			params[p.ID] = f.Nom
			params[p.ID+"_md5"] = f.MD5
			params[p.ID+"_taille"] = strconv.FormatInt(f.Taille, 10)
		case p.Type == "identifiant" && !champIdentifiant:
			champIdentifiant = true
			if dem.IdentifiantID == 0 {
				if p.Requis {
					return 0, ErrIdentifiant
				}
				continue
			}
			if archive, err := identifiantArchive(ctx, d, dem.IdentifiantID); err != nil {
				return 0, err
			} else if archive {
				return 0, ErrIdentifiantArchive
			}
			if !identifiantPermis(ctx, d, u, b, dem.Connexion, dem.IdentifiantID) {
				return 0, ErrIdentifiant
			}
		case p.ID == paramLibererFlash && p.Type == "case":
			params[p.ID] = strconv.FormatBool(dem.LibererFlash)
		case p.ID == paramModeles && p.Type == "texte":
			modeles = &p
		case p.Defaut != nil && p.Type != "identifiant" && p.Type != "mot_de_passe" && p.Type != "fichier":
			params[p.ID] = valeurDefaut(p.Defaut)
		case p.Requis:
			return 0, fmt.Errorf("%w : paramètre %q sans valeur préparée", ErrDemande, p.ID)
		}
	}
	if (dem.FichierID != 0 && f.ID == 0) || (dem.IdentifiantID != 0 && !champIdentifiant) {
		return 0, fmt.Errorf("%w : champ sans paramètre", ErrDemande)
	}
	// After the loop: the file is known whatever the order of the manifest's
	// parameters.
	if modeles != nil {
		v, err := valeurModeles(*modeles, dem.Modeles, f)
		if err != nil {
			return 0, err
		}
		if v != "" {
			params[paramModeles] = v
		}
	}
	titre := strings.TrimSpace(dem.Titre)
	if titre == "" {
		titre = s.Nom + " · " + c.Nom
	}
	if r := []rune(titre); len(r) > titreMax {
		titre = string(r[:titreMax])
	}
	brut, err := json.Marshal(params)
	if err != nil {
		return 0, err
	}
	maintenant := time.Now()
	jusqua := maintenant.Add(time.Duration(dem.Jours) * 24 * time.Hour).Unix()
	var fichierID, identifiantID any
	if f.ID != 0 {
		fichierID = f.ID
	}
	if dem.IdentifiantID != 0 {
		identifiantID = dem.IdentifiantID
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO operations (boitier_id, site_id, connexion, script_id, params, identifiant_id,
		liberer_flash, fichier_id, titre, preparee_par, preparee_le, jusqua) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.siteID, dem.Connexion, s.ID, string(brut), identifiantID, dem.LibererFlash, fichierID, titre, u.ID,
		maintenant.Unix(), jusqua)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if f.ID != 0 {
		// Preparation of the file for the whole duration of the operation
		// (transferts.Preparer stops at 24 h): the box downloads it on receipt of
		// the operation, fichier.pret concludes it.
		res, err := tx.ExecContext(ctx, `INSERT INTO transferts (boitier_id, fichier_id, demande_par, demande_le, jusqua) VALUES (?, ?, ?, ?, ?)`,
			b.ID, f.ID, u.ID, maintenant.Unix(), jusqua)
		if err != nil {
			return 0, err
		}
		transfert, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operations SET transfert_id = ? WHERE id = ?`, transfert, id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if f.sensible {
		if err := transferts.JournaliserSensible(ctx, d.DB, u, b.ID, f.Nom); err != nil {
			log.Printf("operations: journal : %v", err)
		}
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &b.ID, "operations.audit.prepared", fmt.Sprintf("%d %s (%s %s)", id, titre, s.sp.Slug, s.sp.Version)); err != nil {
		log.Printf("operations: journal : %v", err)
	}
	if err := envoyer(ctx, d, b.ID, id); err != nil {
		log.Printf("operations: envoi de %d : %v", id, err)
	}
	return id, nil
}
