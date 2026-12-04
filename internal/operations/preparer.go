package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/manifeste"
	"github.com/Ops-Lorva/relais/internal/publication"
	"github.com/Ops-Lorva/relais/internal/stockagedistant"
)

// Durees : durées de validité proposées, en jours (décision 6 : 7 au
// plus).
var Durees = []int{1, 3, 7}

// paramLibererFlash : paramètre case du script qui reçoit l'accord pour
// libérer la flash (fichiers inactifs seulement, décision 7).
const paramLibererFlash = "liberer_flash"

// typeImage : type de la bibliothèque d'une image système.
const typeImage = "Image système"

// titreMax borne le titre montré au client.
const titreMax = 120

// Demande est ce qu'un technicien prépare. Connexion : « console:<port> »,
// « ssh:<adresse> » ou « telnet:<adresse> », déclarée sur le boîtier.
// FichierID remplit le premier paramètre fichier du script,
// IdentifiantID son premier paramètre identifiant (lu au lancement
// seulement). Jours : l'une des Durees. Titre vide : nom du script et de
// l'équipement.
type Demande struct {
	BoitierID     int64
	Connexion     string
	ScriptID      int64
	FichierID     int64
	IdentifiantID int64
	LibererFlash  bool
	Jours         int
	Titre         string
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

// equipement est un équipement lu (non candidat) joint par une connexion.
type equipement struct {
	ID                      int64
	Nom, Modele, Plateforme string
}

// equipementSur rend l'équipement lu joint par la connexion du boîtier :
// pour un port console, la connexion console la plus récente, à défaut
// l'équipement inscrit sur ce port ; pour une adresse, une connexion de
// cette adresse ou l'adresse de gestion d'un équipement du boîtier ou de
// son site. Faux si aucun.
func equipementSur(ctx context.Context, d *app.Deps, b boitier, connexion string) (equipement, bool, error) {
	typ, cible, _ := strings.Cut(connexion, ":")
	var e equipement
	var err error
	const colonnes = `e.id, COALESCE(NULLIF(e.nom, ''), e.serie), IFNULL(e.modele, ''), IFNULL(e.plateforme, '')`
	if typ == "console" {
		err = d.DB.QueryRowContext(ctx, `SELECT `+colonnes+` FROM equipement_connexions c JOIN equipements e ON e.id = c.equipement_id
			WHERE c.boitier_id = ? AND c.type = 'console' AND c.port_id = ? AND e.candidat = 0 ORDER BY IFNULL(c.vu_le, 0) DESC LIMIT 1`, b.ID, cible).
			Scan(&e.ID, &e.Nom, &e.Modele, &e.Plateforme)
		if errors.Is(err, sql.ErrNoRows) {
			err = d.DB.QueryRowContext(ctx, `SELECT `+colonnes+` FROM equipements e WHERE e.boitier_id = ? AND e.port_id = ? AND e.candidat = 0
				ORDER BY IFNULL(e.vu_le, 0) DESC LIMIT 1`, b.ID, cible).Scan(&e.ID, &e.Nom, &e.Modele, &e.Plateforme)
		}
	} else {
		err = d.DB.QueryRowContext(ctx, `SELECT `+colonnes+` FROM equipements e WHERE e.candidat = 0
			AND (e.boitier_id = ? OR (e.site_id IS NOT NULL AND e.site_id = ?))
			AND (e.adresse_gestion = ? OR EXISTS (SELECT 1 FROM equipement_connexions c WHERE c.equipement_id = e.id AND c.type = ? AND c.adresse = ?))
			ORDER BY IFNULL(e.vu_le, 0) DESC LIMIT 1`, b.ID, b.siteID, cible, typ, cible).Scan(&e.ID, &e.Nom, &e.Modele, &e.Plateforme)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil, err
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
}

// image dit si le fichier est une image à vérifier contre l'équipement :
// de type image système, ou portant une liste de compatibilité.
func (f fichier) image() bool {
	return strings.EqualFold(f.Type, typeImage) || strings.TrimSpace(f.Compat) != ""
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
	return f, nil
}

// compatible applique la décision 7 côté hub : l'image porte une liste de
// modèles et le modèle lu est connu → il doit y figurer (une entrée
// finissant par « * » vaut pour un préfixe) ; sinon la plateforme lue doit
// commencer le nom de l'image. Sans l'un ni l'autre : doute, refus.
func compatible(e equipement, f fichier) bool {
	var liste []string
	for _, x := range strings.FieldsFunc(f.Compat, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if x = strings.TrimSpace(x); x != "" {
			liste = append(liste, strings.ToUpper(x))
		}
	}
	modele := strings.ToUpper(strings.TrimSpace(e.Modele))
	if len(liste) > 0 && modele != "" {
		for _, x := range liste {
			if p, ok := strings.CutSuffix(x, "*"); (ok && p != "" && strings.HasPrefix(modele, p)) || x == modele {
				return true
			}
		}
		return false
	}
	p := strings.ToLower(strings.TrimSpace(e.Plateforme))
	return p != "" && strings.HasPrefix(strings.ToLower(f.Nom), p)
}

// verifierPlace refuse une image qui ne rentre pas (dernière lecture du
// stockage) : ErrPlace si même les fichiers inactifs ne suffisent pas,
// ErrSansAccord s'il faut les libérer sans l'accord. Stockage jamais lu :
// le script vérifie.
func verifierPlace(ctx context.Context, d *app.Deps, e equipement, f fichier, accord bool) error {
	ok, manque, aSupprimer, err := stockagedistant.Rentre(ctx, d, e.ID, f.Taille)
	switch {
	case err != nil:
		return err
	case ok || manque == 0:
		return nil
	case len(aSupprimer) == 0:
		return ErrPlace
	case !accord:
		return ErrSansAccord
	}
	return nil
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
// connexion déclarée, script public client publié vers le boîtier, fichier
// visible de la bibliothèque ou du site, image compatible avec
// l'équipement lu sur la connexion et qui rentre (fichiers inactifs
// libérés seulement avec l'accord), identifiant de la portée du boîtier.
// Le fichier est servi au boîtier jusqu'à l'échéance de l'opération.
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
	if declaree, err := executions.ConnexionDeclaree(ctx, d, b.ID, dem.Connexion); err != nil {
		return 0, err
	} else if !declaree {
		return 0, ErrConnexion
	}
	s, err := lireScript(ctx, d, b.ID, dem.ScriptID)
	if err != nil {
		return 0, err
	}
	e, connu, err := equipementSur(ctx, d, b, dem.Connexion)
	if err != nil {
		return 0, err
	}
	params := map[string]string{}
	var f fichier
	champFichier, champIdentifiant := false, false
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
			if f.image() {
				if !connu {
					return 0, ErrEquipement
				}
				if !compatible(e, f) {
					return 0, ErrIncompatible
				}
				if err := verifierPlace(ctx, d, e, f, dem.LibererFlash); err != nil {
					return 0, err
				}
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
			if !identifiantPermis(ctx, d, u, b, dem.Connexion, dem.IdentifiantID) {
				return 0, ErrIdentifiant
			}
		case p.ID == paramLibererFlash && p.Type == "case":
			params[p.ID] = strconv.FormatBool(dem.LibererFlash)
		case p.Defaut != nil && p.Type != "identifiant" && p.Type != "mot_de_passe" && p.Type != "fichier":
			params[p.ID] = valeurDefaut(p.Defaut)
		case p.Requis:
			return 0, fmt.Errorf("%w : paramètre %q sans valeur préparée", ErrDemande, p.ID)
		}
	}
	if (dem.FichierID != 0 && f.ID == 0) || (dem.IdentifiantID != 0 && !champIdentifiant) {
		return 0, fmt.Errorf("%w : champ sans paramètre", ErrDemande)
	}
	titre := strings.TrimSpace(dem.Titre)
	if titre == "" {
		cible := dem.Connexion
		if connu {
			cible = e.Nom
		}
		titre = s.Nom + " · " + cible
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
	var equipementID, fichierID, identifiantID any
	if connu {
		equipementID = e.ID
	}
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
	res, err := tx.ExecContext(ctx, `INSERT INTO operations (boitier_id, site_id, equipement_id, connexion, script_id, params, identifiant_id,
		liberer_flash, fichier_id, titre, preparee_par, preparee_le, jusqua) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.siteID, equipementID, dem.Connexion, s.ID, string(brut), identifiantID, dem.LibererFlash, fichierID, titre, u.ID,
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
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, &b.ID, "operations.audit.prepared", fmt.Sprintf("%d %s (%s %s)", id, titre, s.sp.Slug, s.sp.Version)); err != nil {
		log.Printf("operations: journal : %v", err)
	}
	if err := envoyer(ctx, d, b.ID, id); err != nil {
		log.Printf("operations: envoi de %d : %v", id, err)
	}
	return id, nil
}
