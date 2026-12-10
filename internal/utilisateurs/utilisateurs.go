package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/groupes"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/selecteur"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Nouveau décrit un compte à créer.
type Nouveau struct {
	Nom, Email, Role string
	Groupe           int64 // groupe de droits ; 0 : celui du rôle (Administrateur ou Technicien)
	TousSites        bool
	Sites            []int64
	Langue           string // "" = fr
	MotDePasse       string // "" = compte en attente d'invitation
}

// Erreurs de saisie : messageErreur en donne le texte affiché.
var (
	ErrEmailPris    = errors.New("adresse e-mail déjà prise")
	ErrDernierAdmin = errors.New("dernier admin actif")
	ErrSiteInconnu  = errors.New("site inconnu")
	errNom          = errors.New("nom requis")
	errEmail        = errors.New("adresse e-mail invalide")
	errRole         = errors.New("rôle invalide")
	errGroupe       = errors.New("groupe de droits inconnu")
	errGroupeSites  = errors.New("groupe de gestion sans tous les sites")
	errCourt        = errors.New("mot de passe trop court")
	errLangue       = errors.New("langue inconnue")
)

// messageErreur rend le texte affiché d'une erreur de saisie, dans la
// langue de la requête.
func messageErreur(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, ErrEmailPris):
		return i18n.TC(ctx, "users.error.email_taken")
	case errors.Is(err, ErrDernierAdmin):
		return i18n.TC(ctx, "users.error.last_admin")
	case errors.Is(err, ErrSiteInconnu):
		return i18n.TC(ctx, "users.error.unknown_site")
	case errors.Is(err, errNom):
		return i18n.TC(ctx, "users.error.name_required")
	case errors.Is(err, errEmail):
		return i18n.TC(ctx, "users.error.email_invalid")
	case errors.Is(err, errGroupe):
		return i18n.TC(ctx, "users.error.rights_group")
	case errors.Is(err, errGroupeSites):
		return i18n.TC(ctx, "users.error.rights_all_sites")
	case errors.Is(err, errRole):
		return i18n.TC(ctx, "users.error.role_invalid")
	case errors.Is(err, errCourt):
		return i18n.TC(ctx, "users.error.password_short", minMotDePasse)
	case errors.Is(err, errLangue):
		return i18n.TC(ctx, "profile.language.unknown")
	case errors.Is(err, ErrDejaAcceptee):
		return i18n.TC(ctx, "users.invite.error.accepted")
	case errors.Is(err, ErrCleInvalide):
		return i18n.TC(ctx, "profile.keys.invalid")
	case errors.Is(err, ErrCleConnue):
		return i18n.TC(ctx, "profile.keys.known")
	}
	return err.Error()
}

const minMotDePasse = 12

// mdpInvitation est le hash d'un compte qui n'a pas encore accepté son
// invitation : VerifierMotDePasse le refuse toujours.
const mdpInvitation = "!"

// Creer crée un compte actif et rend son id et le mot de passe de n. Sans
// mot de passe, le compte ne peut pas se connecter avant d'avoir accepté
// une invitation (voir Inviter). parID est l'admin qui crée le compte, 0
// pour le système.
func Creer(ctx context.Context, d *app.Deps, n Nouveau, parID int64) (id int64, motDePasse string, err error) {
	n.Nom = strings.TrimSpace(n.Nom)
	n.Email = strings.ToLower(strings.TrimSpace(n.Email))
	switch {
	case n.Nom == "":
		return 0, "", errNom
	case !strings.Contains(n.Email, "@") || strings.ContainsAny(n.Email, " \t\r\n"):
		return 0, "", errEmail
	case n.Role != "admin" && n.Role != "technicien":
		return 0, "", errRole
	case n.Langue != "" && !slices.Contains(i18n.Langues, n.Langue):
		return 0, "", errLangue
	}
	if n.Langue == "" {
		n.Langue = "fr"
	}
	motDePasse, hash := n.MotDePasse, mdpInvitation
	if motDePasse != "" {
		if len([]rune(motDePasse)) < minMotDePasse {
			return 0, "", errCourt
		}
		if hash, err = auth.HacherMotDePasse(motDePasse); err != nil {
			return 0, "", err
		}
	}

	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	var pris bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM utilisateurs WHERE email = ?)`, n.Email).Scan(&pris); err != nil {
		return 0, "", err
	}
	if pris {
		return 0, "", ErrEmailPris
	}
	if err := groupePermis(ctx, tx, n.Groupe, n.TousSites || n.Role == "admin"); err != nil {
		return 0, "", err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO utilisateurs (email, nom, role, groupe_droits_id, tous_sites, mdp_hash, langue, actif, cree_le) VALUES (?, ?, ?, NULLIF(?, 0), ?, ?, ?, 1, ?)`,
		n.Email, n.Nom, n.Role, n.Groupe, n.TousSites, hash, n.Langue, time.Now().Unix())
	if err != nil {
		return 0, "", err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, "", err
	}
	if !n.TousSites {
		if err := ecrireSites(ctx, tx, id, n.Sites); err != nil {
			return 0, "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, "", err
	}

	acteur, acteurID := "système", (*int64)(nil)
	if parID != 0 {
		acteurID = &parID
		if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM utilisateurs WHERE id = ?`, parID).Scan(&acteur); err != nil {
			return 0, "", err
		}
	}
	err = journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, "journal.user_created", fmt.Sprintf("%s (%s) · %s", n.Nom, n.Role, n.Email))
	return id, motDePasse, err
}

// ecrireSites fait des sites donnés les seuls droits en cours de
// l'utilisateur : les sites absents sont retirés (horodatés, jamais
// supprimés), les autres accordés ou rendus.
func ecrireSites(ctx context.Context, tx *sql.Tx, utilisateurID int64, sites []int64) error {
	for _, s := range sites {
		var existe bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sites WHERE id = ?)`, s).Scan(&existe); err != nil {
			return err
		}
		if !existe {
			return ErrSiteInconnu
		}
	}
	courants, err := sitesDe(ctx, tx, utilisateurID)
	if err != nil {
		return err
	}
	maintenant := time.Now().Unix()
	for _, s := range courants {
		if slices.Contains(sites, s) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE utilisateur_sites_droits SET retire_le = ?
			WHERE utilisateur_id = ? AND site_id = ? AND retire_le IS NULL`, maintenant, utilisateurID, s); err != nil {
			return err
		}
	}
	for _, s := range sites {
		if slices.Contains(courants, s) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (?, ?)`, utilisateurID, s); err != nil {
			return err
		}
	}
	return nil
}

type requeteur interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// sitesDe rend les droits directs du compte (fiche utilisateur) ; les
// sites qui lui viennent d'un groupe se lisent dans la vue sites_ouverts.
func sitesDe(ctx context.Context, db requeteur, utilisateurID int64) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT site_id FROM utilisateur_sites WHERE utilisateur_id = ? ORDER BY site_id`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var s []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		s = append(s, id)
	}
	return s, rows.Err()
}

// ligne est un compte dans la liste.
type ligne struct {
	ID                int64
	Nom, Email, Role  string
	GroupeID          int64  // groupe de droits
	Groupe            string // son nom
	TousSites, Actif  bool
	NbSites, NbCles   int
	NbGroupes         int
	NbDirects         int // sites accordés hors groupe
	DerniereConnexion sql.NullInt64
	DesactiveLe       sql.NullInt64
	Identifiant       string // celui du boîtier
	TOTP, Passkeys    int
	Invitation        string // "" | "attente" | "expiree" : invitation non acceptée
	PINCourt          bool   // PIN d'avant la règle des 8 chiffres
}

// AucunSite dit si la colonne Sites vaut « — » : compte désactivé, ou
// technicien sans site.
func (l ligne) AucunSite() bool {
	return !l.Actif || (!l.TousSites && l.NbSites == 0 && l.Role != "admin")
}

// TousLesSites dit si la colonne Sites vaut « tous ».
func (l ligne) TousLesSites() bool { return l.TousSites || l.Role == "admin" }

// champAcces est le nom du sélecteur de la fiche (champs acces.g, acces.s).
const champAcces = "acces"

// saisie garde le formulaire de la fiche pour le réafficher.
type saisie struct {
	Nom, Email, Role string
	Groupe           int64
	TousSites        bool
}

// cree est l'invitation qui vient de partir : par mail, ou par le lien à
// copier, affiché cette seule fois.
type cree struct{ Nom, Lien string }

type vueListe struct {
	Lignes []ligne
}

// vueFiche est la fiche d'un compte (Compte nil : création).
type vueFiche struct {
	Compte  *ligne
	Groupes []groupeDroits // groupes de droits en cours
	Saisie  saisie
	Sel     selecteur.Selecteur
	NbSites int // sites du hub
	Cree    *cree
	Ko      bool
}

// nouvelleSaisie est le formulaire de création vide.
func nouvelleSaisie(ctx context.Context) saisie {
	return saisie{Role: "technicien", Groupe: droits.GroupeTechnicien, TousSites: true}
}

// pageUtilisateursAncienne sert GET /users : 301 vers la liste, ou vers la
// fiche de ?edit=N.
func pageUtilisateursAncienne(w http.ResponseWriter, r *http.Request) {
	cible := "/settings/users"
	if id, err := strconv.ParseInt(r.URL.Query().Get("edit"), 10, 64); err == nil && id > 0 {
		cible += "/" + strconv.FormatInt(id, 10)
	}
	http.Redirect(w, r, cible, http.StatusMovedPermanently)
}

func pageUtilisateurs(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	l, err := listerComptes(ctx, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "users.title"), Nav: "reglages", Donnees: vueListe{Lignes: l}})
}

// pageFiche sert GET /settings/users/{id} et /settings/users/new (id 0).
func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	if id == 0 {
		rendreFiche(w, r, d, http.StatusOK, 0, "", vueFiche{Saisie: nouvelleSaisie(r.Context())}, selecteur.Selection{}, "", false)
		return
	}
	ficheEnregistree(w, r, d, http.StatusOK, id, "", false, nil)
}

// ficheEnregistree affiche la fiche du compte id telle qu'en base.
func ficheEnregistree(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, id int64, message string, ko bool, c *cree) {
	ctx := r.Context()
	var sel selecteur.Selection
	var err error
	if sel.Sites, err = sitesDe(ctx, d.DB, id); err == nil {
		sel.Groupes, err = groupesDe(ctx, d, id)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	rendreFiche(w, r, d, code, id, message, vueFiche{Cree: c, Ko: ko}, sel, "", false)
}

// rendreFiche affiche la fiche du compte id (0 : création) avec la
// sélection sel ; v.Saisie vide prend les valeurs du compte.
func rendreFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, id int64, message string, v vueFiche, sel selecteur.Selection, q string, ouvrir bool) {
	ctx := r.Context()
	if id != 0 {
		l, err := listerComptes(ctx, d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		for i := range l {
			if l[i].ID == id {
				v.Compte = &l[i]
			}
		}
		if v.Compte == nil {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
			return
		}
		if v.Saisie == (saisie{}) {
			v.Saisie = saisie{Nom: v.Compte.Nom, Email: v.Compte.Email, Role: v.Compte.Role, Groupe: v.Compte.GroupeID, TousSites: v.Compte.TousSites}
		}
	}
	var err error
	if v.Groupes, err = listerGroupes(ctx, d.DB); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if v.Saisie.Groupe == 0 {
		// Formulaire qui n'a posté que le rôle : le groupe du rôle, ou celui
		// du compte s'il lui convient.
		v.Saisie.Groupe = droits.GroupeTechnicien
		switch {
		case v.Saisie.Role == "admin":
			v.Saisie.Groupe = droits.GroupeAdministrateur
		case v.Compte != nil && v.Compte.GroupeID > droits.GroupeAdministrateur:
			v.Saisie.Groupe = v.Compte.GroupeID
		}
	}
	if v.Sel, err = selecteur.Construire(ctx, d, champAcces, "gs", sel); err == nil && ouvrir {
		err = v.Sel.Ouvrir(ctx, d, q)
	}
	if err == nil {
		err = d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites`).Scan(&v.NbSites)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := i18n.TC(ctx, "users.new")
	if v.Compte != nil {
		titre = v.Compte.Nom
	}
	ui.Afficher(w, r, gabarits, "fiche", ui.Page{Code: code, Titre: titre, Nav: "reglages", Donnees: v, Message: message})
}

// groupesDe rend les groupes en cours accordés au compte.
func groupesDe(ctx context.Context, d *app.Deps, utilisateurID int64) ([]int64, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT groupe_id FROM utilisateur_groupes_en_cours WHERE utilisateur_id = ? ORDER BY groupe_id`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var g []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		g = append(g, id)
	}
	return g, rows.Err()
}

func listerComptes(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT u.id, u.nom, u.email, u.role, IFNULL(u.groupe_droits_id, 0), IFNULL((SELECT g.nom FROM groupes_droits g WHERE g.id = u.groupe_droits_id), ''), u.tous_sites, u.actif,
			(SELECT COUNT(DISTINCT s.site_id) FROM sites_ouverts s WHERE s.utilisateur_id = u.id),
			(SELECT COUNT(*) FROM utilisateur_groupes_en_cours g WHERE g.utilisateur_id = u.id),
			(SELECT COUNT(DISTINCT s.site_id) FROM sites_ouverts s WHERE s.utilisateur_id = u.id AND s.groupe_id IS NULL),
			(SELECT COUNT(*) FROM cles_ssh c WHERE c.utilisateur_id = u.id AND c.retiree_le IS NULL),
			u.derniere_connexion, u.desactive_le,
			(SELECT COUNT(*) FROM totp t WHERE t.utilisateur_id = u.id AND t.confirme_le IS NOT NULL AND t.retire_le IS NULL),
			(SELECT COUNT(*) FROM passkeys p WHERE p.utilisateur_id = u.id AND p.retiree_le IS NULL),
			(SELECT MAX(i.expire_le) FROM invitations i WHERE i.utilisateur_id = u.id AND i.utilise_le IS NULL AND i.annulee_le IS NULL),
			u.pin_empreinte IS NOT NULL AND u.pin_a_changer = 1
		FROM utilisateurs u ORDER BY u.actif DESC, u.nom COLLATE NOCASE, u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ligne
	maintenant := time.Now().Unix()
	for rows.Next() {
		var x ligne
		var invitation sql.NullInt64
		if err := rows.Scan(&x.ID, &x.Nom, &x.Email, &x.Role, &x.GroupeID, &x.Groupe, &x.TousSites, &x.Actif, &x.NbSites, &x.NbGroupes, &x.NbDirects, &x.NbCles,
			&x.DerniereConnexion, &x.DesactiveLe, &x.TOTP, &x.Passkeys, &invitation, &x.PINCourt); err != nil {
			return nil, err
		}
		switch {
		case invitation.Valid && invitation.Int64 > maintenant:
			x.Invitation = "attente"
		case invitation.Valid:
			x.Invitation = "expiree"
		}
		l = append(l, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Identifiant attribue l'identifiant manquant : hors de la lecture.
	for i := range l {
		if l[i].Identifiant, err = techniciens.Identifiant(ctx, d, l[i].ID); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// postDroits est ce que poste la fiche : rôle, accès, sélection du sélecteur
// (et son action, sans rien enregistrer si elle n'est pas vide).
type postDroits struct {
	Role   string
	Groupe int64 // 0 : le formulaire n'a posté que le rôle
	Tous   bool
	Sel    selecteur.Selection
	Action string
	Q      string
}

// lireDroits lit rôle, accès et sélection d'un formulaire ; les cases
// « sites » d'un ancien formulaire comptent comme sites directs.
func lireDroits(r *http.Request) (postDroits, error) {
	if err := r.ParseForm(); err != nil {
		return postDroits{}, err
	}
	var x postDroits
	x.Sel, x.Action, x.Q = selecteur.Lire(r, champAcces)
	x.Role = r.PostForm.Get("role")
	if g := r.PostForm.Get("groupe"); g != "" {
		id, err := strconv.ParseInt(g, 10, 64)
		if err != nil || id <= 0 {
			return x, errGroupe
		}
		x.Groupe, x.Role = id, "technicien"
		if id == droits.GroupeAdministrateur {
			x.Role = "admin"
		}
	}
	x.Tous = r.PostForm.Get("acces") != "certains"
	for _, s := range r.PostForm["sites"] {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return x, ErrSiteInconnu
		}
		if !slices.Contains(x.Sel.Sites, id) {
			x.Sel.Sites = append(x.Sel.Sites, id)
		}
	}
	if x.Role != "admin" && x.Role != "technicien" {
		return x, errRole
	}
	return x, nil
}

// saisieDe rend la saisie postée (nom, adresse, rôle, accès).
func saisieDe(r *http.Request, x postDroits) saisie {
	return saisie{Nom: r.PostForm.Get("nom"), Email: r.PostForm.Get("email"), Role: x.Role, Groupe: x.Groupe, TousSites: x.Tous}
}

// accorderGroupes fait des groupes donnés les seuls accordés au compte.
func accorderGroupes(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, voulus []int64) error {
	actuels, err := groupesDe(ctx, d, id)
	if err != nil {
		return err
	}
	for _, g := range voulus {
		if !slices.Contains(actuels, g) {
			if err := groupes.Accorder(ctx, d, u, id, g); err != nil {
				return err
			}
		}
	}
	for _, g := range actuels {
		if !slices.Contains(voulus, g) {
			if err := groupes.RetirerAccord(ctx, d, u, id, g); err != nil {
				return err
			}
		}
	}
	return nil
}

func creer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	x, err := lireDroits(r)
	s := saisieDe(r, x)
	if err == nil && x.Action != "" {
		sel, err := selecteur.Appliquer(ctx, d, x.Sel, x.Action)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		rendreFiche(w, r, d, http.StatusOK, 0, "", vueFiche{Saisie: s}, sel, x.Q, x.Action == "?")
		return
	}
	if err == nil {
		var id int64
		id, _, err = Creer(ctx, d, Nouveau{Nom: s.Nom, Email: s.Email, Role: x.Role, Groupe: x.Groupe, TousSites: x.Tous, Sites: x.Sel.Sites, Langue: i18n.LangueDe(ctx)}, u.ID)
		if err == nil {
			if !x.Tous {
				if err := accorderGroupes(ctx, d, u, id, x.Sel.Groupes); err != nil && !errors.Is(err, groupes.ErrIntrouvable) {
					erreurInterne(w, r, err)
					return
				}
			}
			c, err := inviterCompte(r, d, id, u)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			ficheEnregistree(w, r, d, http.StatusOK, id, messageInvitation(ctx, c), false, c)
			return
		}
	}
	code, ok := codeSaisie(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	rendreFiche(w, r, d, code, 0, messageErreur(ctx, err), vueFiche{Saisie: s, Ko: true}, x.Sel, "", false)
}

// codeSaisie rend le code HTTP d'une erreur de saisie ; faux pour une
// erreur interne.
func codeSaisie(err error) (int, bool) {
	switch err {
	case ErrEmailPris, ErrDernierAdmin:
		return http.StatusConflict, true
	case errNom, errEmail, errRole, errGroupe, errGroupeSites, errCourt, errLangue, ErrSiteInconnu:
		return http.StatusBadRequest, true
	}
	return 0, false
}

// lireCompte rend le nom, le rôle et l'état d'un compte ; ok faux s'il n'existe pas.
func lireCompte(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (nom, role string, actif, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT nom, role, actif FROM utilisateurs WHERE id = ?`, id).Scan(&nom, &role, &actif)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, false, nil
	}
	return nom, role, actif, err == nil, err
}

// autreAdminActif dit s'il reste un admin actif autre que id.
func autreAdminActif(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	var b bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM utilisateurs WHERE role = 'admin' AND actif = 1 AND id != ?)`, id).Scan(&b)
	return b, err
}

func modifier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id := idChemin(r)
	x, err := lireDroits(r)
	s := saisieDe(r, x)
	if err == nil && x.Action != "" {
		sel, err := selecteur.Appliquer(ctx, d, x.Sel, x.Action)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		rendreFiche(w, r, d, http.StatusOK, id, "", vueFiche{Saisie: s}, sel, x.Q, x.Action == "?")
		return
	}
	// Nom et adresse ne changent que s'ils sont postés.
	_, avecNom := r.PostForm["nom"]
	_, avecEmail := r.PostForm["email"]
	var ancienNom, ancienEmail string
	if err == nil {
		err = func() error {
			tx, err := d.DB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			nom, ancien, actif, ok, err := lireCompte(ctx, tx, id)
			if err != nil || !ok {
				return errIntrouvable(err)
			}
			ancienNom = nom
			if err := tx.QueryRowContext(ctx, `SELECT email FROM utilisateurs WHERE id = ?`, id).Scan(&ancienEmail); err != nil {
				return err
			}
			if ancien == "admin" && actif && x.Role != "admin" {
				if autre, err := autreAdminActif(ctx, tx, id); err != nil || !autre {
					return ouSinon(err, ErrDernierAdmin)
				}
			}
			if avecNom || avecEmail {
				if err := ecrireIdentite(ctx, tx, id, s, avecNom, avecEmail); err != nil {
					return err
				}
			}
			if err := groupePermis(ctx, tx, x.Groupe, x.Tous || x.Role == "admin"); err != nil {
				return err
			}
			// Sans groupe posté : celui du rôle, ou le groupe en place s'il
			// convient au rôle.
			if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET role = ?, tous_sites = ?,
				groupe_droits_id = CASE WHEN ? <> 0 THEN ? WHEN ? = 'admin' THEN 1 WHEN IFNULL(groupe_droits_id, 1) = 1 THEN 2 ELSE groupe_droits_id END
				WHERE id = ?`, x.Role, x.Tous, x.Groupe, x.Groupe, x.Role, id); err != nil {
				return err
			}
			if !x.Tous {
				if err := ecrireSites(ctx, tx, id, x.Sel.Sites); err != nil {
					return err
				}
			}
			return tx.Commit()
		}()
	}
	if err == nil && !x.Tous {
		if err = accorderGroupes(ctx, d, u, id, x.Sel.Groupes); errors.Is(err, groupes.ErrIntrouvable) {
			err = nil
		}
	}
	if errors.Is(err, errIntrouvableUtilisateur) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
		return
	}
	if err != nil {
		code, ok := codeSaisie(err)
		if !ok {
			erreurInterne(w, r, err)
			return
		}
		rendreFiche(w, r, d, code, id, messageErreur(ctx, err), vueFiche{Saisie: s, Ko: true}, x.Sel, "", false)
		return
	}
	nom, _, _, _, err := lireCompte(ctx, d.DB, id)
	if err == nil && (nom != ancienNom || (avecEmail && strings.ToLower(strings.TrimSpace(s.Email)) != ancienEmail)) {
		var email string
		d.DB.QueryRowContext(ctx, `SELECT email FROM utilisateurs WHERE id = ?`, id).Scan(&email)
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.user_updated", ancienNom+" · "+ancienEmail+" → "+nom+" · "+email)
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.user_rights_changed", nom+" · "+resumeDroits(ctx, d, x.Role, x.Tous, x.Sel.Sites))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Interne : internal/acces ferme ce que le compte ne voit plus.
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"nom": nom}})
	ficheEnregistree(w, r, d, http.StatusOK, id, i18n.TC(ctx, "users.saved"), false, nil)
}

// ecrireIdentite change le nom et l'adresse postés du compte id.
func ecrireIdentite(ctx context.Context, tx *sql.Tx, id int64, s saisie, avecNom, avecEmail bool) error {
	if avecNom {
		nom := strings.TrimSpace(s.Nom)
		if nom == "" {
			return errNom
		}
		if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET nom = ? WHERE id = ?`, nom, id); err != nil {
			return err
		}
	}
	if avecEmail {
		email := strings.ToLower(strings.TrimSpace(s.Email))
		if !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n") {
			return errEmail
		}
		var pris bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM utilisateurs WHERE email = ? AND id != ?)`, email, id).Scan(&pris); err != nil {
			return err
		}
		if pris {
			return ErrEmailPris
		}
		if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET email = ? WHERE id = ?`, email, id); err != nil {
			return err
		}
	}
	return nil
}

var errIntrouvableUtilisateur = errors.New("utilisateur introuvable")

func errIntrouvable(err error) error { return ouSinon(err, errIntrouvableUtilisateur) }

// ouSinon rend err s'il n'est pas nul, sinon repli.
func ouSinon(err, repli error) error {
	if err != nil {
		return err
	}
	return repli
}

// resumeDroits décrit les droits pour le détail du journal, sans texte
// propre à une langue : « technicien · * » (tous les sites),
// « technicien · — » (aucun), « technicien · Clinique Nord, Cabinet Est ».
func resumeDroits(ctx context.Context, d *app.Deps, role string, tous bool, sites []int64) string {
	if tous {
		return role + " · *"
	}
	if len(sites) == 0 {
		return role + " · —"
	}
	var noms []string
	for _, s := range sites {
		var n string
		if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM sites WHERE id = ?`, s).Scan(&n); err == nil {
			noms = append(noms, n)
		}
	}
	return role + " · " + strings.Join(noms, ", ")
}

func desactiver(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	changerEtat(w, r, d, false)
}

func reactiver(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	changerEtat(w, r, d, true)
}

// changerEtat désactive ou réactive un compte. Désactiver fait expirer
// toutes ses sessions web et refuse de laisser le hub sans admin actif.
func changerEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, actif bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id := idChemin(r)
	var nom string
	var change bool
	err := func() error {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var role string
		var etait, ok bool
		nom, role, etait, ok, err = lireCompte(ctx, tx, id)
		if err != nil || !ok {
			return errIntrouvable(err)
		}
		if etait == actif {
			return nil
		}
		maintenant := time.Now().Unix()
		if actif {
			_, err = tx.ExecContext(ctx, `UPDATE utilisateurs SET actif = 1, desactive_le = NULL WHERE id = ?`, id)
		} else {
			if role == "admin" {
				if autre, err := autreAdminActif(ctx, tx, id); err != nil || !autre {
					return ouSinon(err, ErrDernierAdmin)
				}
			}
			if _, err = tx.ExecContext(ctx, `UPDATE utilisateurs SET actif = 0, desactive_le = ? WHERE id = ?`, maintenant, id); err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ? WHERE utilisateur_id = ? AND expire_le > ?`, maintenant, id, maintenant)
			}
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE jetons_config_ssh SET revoque_le = ? WHERE utilisateur_id = ? AND revoque_le IS NULL`, maintenant, id)
			}
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE cles_api SET revoque_le = ? WHERE utilisateur_id = ? AND revoque_le IS NULL`, maintenant, id)
			}
			if err == nil {
				err = annulerInvitations(ctx, tx, id, maintenant)
			}
		}
		if err != nil {
			return err
		}
		change = true
		return tx.Commit()
	}()
	switch {
	case errors.Is(err, errIntrouvableUtilisateur):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
		return
	case errors.Is(err, ErrDernierAdmin):
		ficheEnregistree(w, r, d, http.StatusConflict, id, messageErreur(ctx, err), true, nil)
		return
	case err != nil:
		erreurInterne(w, r, err)
		return
	}
	message, action := i18n.TC(ctx, "users.enabled"), "journal.user_enabled"
	if !actif {
		message, action = i18n.TC(ctx, "users.disabled"), "journal.user_disabled"
	}
	if change {
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, nom); err != nil {
			erreurInterne(w, r, err)
			return
		}
		if !actif {
			d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDesactive, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
				Acteur: u.Nom, Detail: map[string]string{"nom": nom}})
		}
	}
	ficheEnregistree(w, r, d, http.StatusOK, id, message, false, nil)
}
