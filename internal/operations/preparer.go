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

// Durees : durées de validité proposées, en jours (décision 6 : 7 au
// plus).
var Durees = []int{1, 3, 7}

// paramLibererFlash : paramètre case du script qui reçoit l'accord pour
// libérer la flash (fichiers inactifs seulement, décision 7).
const paramLibererFlash = "liberer_flash"

// paramModeles : paramètre texte du script qui reçoit les modèles visés
// par l'image ; vide, il prend la compatibilité du fichier (le script
// contrôle le modèle au lancement, sans inventaire).
const paramModeles = "modeles"

// modelesMax borne la liste de modèles transmise.
const modelesMax = 512

// titreMax borne le titre montré au client.
const titreMax = 120

// Demande est ce qu'un technicien prépare. Connexion : valeur d'une
// connexion du boîtier (connexions.Liste : « console:<port> »,
// « ssh:<adresse> »). FichierID remplit le premier paramètre fichier du
// script, IdentifiantID son premier paramètre identifiant (lu au
// lancement seulement). Jours : l'une des Durees. Titre vide : nom du
// script et nom affiché de la connexion. Modeles remplit le paramètre
// modeles du script ; vide, la compatibilité du fichier.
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

// boitier est ce que le paquet lit d'un boîtier.
type boitier struct {
	ID     int64
	Nom    string
	siteID *int64
}

// lireBoitier rend le boîtier non révoqué s'il est visible par u ;
// ErrIntrouvable sinon.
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

// script est un script public client publié vers le boîtier.
type script struct {
	ID  int64
	Nom string
	sp  agentproto.ScriptPublie
	m   manifeste.Manifeste
}

// lireScript rend le script signé scriptID s'il est public client et
// publié vers le boîtier ; ErrPublic sinon.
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

// scriptsClient rend les scripts publics client publiés vers le boîtier,
// par nom.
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

// fichier est un fichier de la bibliothèque.
type fichier struct {
	ID                             int64
	Nom, Type, Compat, SHA512, MD5 string
	Taille                         int64
	siteID                         *int64
	sensible                       bool // rangé dans un dossier sensible
}

// lireFichier rend le fichier s'il est visible par u, de la bibliothèque
// ou du site du boîtier, et du type filtre (vide : tout type) ;
// ErrFichier sinon.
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
	// Fichier sensible : élévation, boîtier de son site, droit d'agir.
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

// modelesDe rend la liste de compatibilité du fichier en « a,b,c » (le
// format du paramètre modeles), "" sans liste.
func modelesDe(f fichier) string {
	var l []string
	for _, x := range strings.FieldsFunc(f.Compat, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if x = strings.TrimSpace(x); x != "" {
			l = append(l, x)
		}
	}
	return strings.Join(l, ",")
}

// valeurModeles rend la valeur du paramètre modeles : la saisie, sinon
// la compatibilité du fichier ; ErrDemande si elle sort du motif du
// manifeste ou de modelesMax.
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

// connexionDe rend la connexion valeur du boîtier (connexions.Liste :
// ses consoles et ses adresses déclarées non retirées) ; ErrConnexion
// sinon.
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

// portDe rend le port d'une connexion console, "" sinon.
func portDe(connexion string) string {
	if p, ok := strings.CutPrefix(connexion, "console:"); ok {
		return p
	}
	return ""
}

// identifiantPermis dit si l'identifiant id est proposé à u pour le
// boîtier et la connexion (portée du boîtier, de son site ou du port).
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

// valeurDefaut rend le défaut d'un paramètre du manifeste en texte.
func valeurDefaut(v any) string {
	if b, ok := v.(bool); ok {
		return strconv.FormatBool(b)
	}
	return fmt.Sprint(v)
}

// Preparer inscrit l'opération et l'envoie au boîtier s'il est en ligne
// (sinon à sa connexion) ; rend son id. u doit être admin ou technicien du
// site du boîtier ; l'élévation est exigée par la route. Contrôles :
// connexion du boîtier, script public client publié vers le boîtier,
// fichier visible de la bibliothèque ou du site, identifiant de la portée
// du boîtier. Le modèle et la place sont contrôlés au lancement par le
// script (refus au moindre doute) : le hub ne tient aucun inventaire. Le
// fichier est servi au boîtier jusqu'à l'échéance de l'opération.
func Preparer(ctx context.Context, d *app.Deps, u *app.Utilisateur, dem Demande) (int64, error) {
	b, err := lireBoitier(ctx, d, u, dem.BoitierID)
	if err != nil {
		return 0, err
	}
	if !peutPreparer(u, b.siteID) {
		return 0, ErrInterdit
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
	// Après la boucle : le fichier est connu quel que soit l'ordre des
	// paramètres du manifeste.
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
		// Préparation du fichier pour toute la durée de l'opération
		// (transferts.Preparer s'arrête à 24 h) : le boîtier le télécharge
		// à la réception de l'opération, fichier.pret la conclut.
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
