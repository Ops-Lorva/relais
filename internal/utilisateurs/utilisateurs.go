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

// Nouveau describes an account to create.
type Nouveau struct {
	Nom, Email, Role string
	Groupe           int64 // rights group; 0: that of the role (Administrateur or Technicien)
	TousSites        bool
	Sites            []int64
	Langue           string // "" = fr
	MotDePasse       string // "" = account awaiting invitation
}

// Input errors: messageErreur gives their displayed text.
var (
	ErrEmailPris    = errors.New("adresse e-mail déjà prise")
	ErrDernierAdmin = errors.New("dernier admin actif")
	ErrSiteInconnu  = errors.New("site inconnu")
	errNom          = errors.New("nom requis")
	errEmail        = errors.New("adresse e-mail invalide")
	errRole         = errors.New("rôle invalide")
	errGroupe       = errors.New("groupe de droits inconnu")
	errGroupeSites  = errors.New("groupe de gestion sans tous les sites")
	errLangue       = errors.New("langue inconnue")
)

// messageErreur returns the displayed text of an input error, in the
// request's language.
func messageErreur(ctx context.Context, err error) string {
	if m, ok := auth.PasswordErrorMessage(ctx, err); ok {
		return m
	}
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

// mdpInvitation is the hash of an account that has not yet accepted its
// invitation: VerifierMotDePasse always refuses it.
const mdpInvitation = "!"

// Creer creates an active account and returns its id and n's password.
// Without a password, the account cannot log in before having accepted an
// invitation (see Inviter). parID is the admin who creates the account, 0
// for the system.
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
		if err := auth.CheckNewPassword(motDePasse); err != nil {
			return 0, "", err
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

// ecrireSites makes the given sites the user's only current rights: the
// absent sites are removed (timestamped, never deleted), the others
// granted or given back.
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

// sitesDe returns the account's direct rights (user sheet); the sites it
// gets from a group are read in the sites_ouverts view.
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

// ligne is an account in the list.
type ligne struct {
	ID                int64
	Nom, Email, Role  string
	GroupeID          int64  // rights group
	Groupe            string // its name
	TousSites, Actif  bool
	NbSites, NbCles   int
	NbGroupes         int
	NbDirects         int // sites granted outside a group
	DerniereConnexion sql.NullInt64
	DesactiveLe       sql.NullInt64
	Identifiant       string // the one on the box
	TOTP, Passkeys    int
	Invitation        string // "" | "attente" | "expiree": invitation not accepted
	PINCourt          bool   // PIN from before the 8-digit rule
}

// AucunSite says whether the Sites column is "—": disabled account, or
// technician without a site.
func (l ligne) AucunSite() bool {
	return !l.Actif || (!l.TousSites && l.NbSites == 0 && l.Role != "admin")
}

// TousLesSites says whether the Sites column is "tous".
func (l ligne) TousLesSites() bool { return l.TousSites || l.Role == "admin" }

// champAcces is the name of the sheet's selector (fields acces.g, acces.s).
const champAcces = "acces"

// saisie keeps the sheet's form to redisplay it.
type saisie struct {
	Nom, Email, Role string
	Groupe           int64
	TousSites        bool
}

// cree is the invitation that has just gone out: by mail, or through the
// link to copy, displayed this one time only.
type cree struct{ Nom, Lien string }

// vueListe is the accounts list: the active ones, the disabled ones too
// with ?disabled=1 (Desactives); NbDesactives counts the latter.
type vueListe struct {
	Lignes       []ligne
	Desactives   bool
	NbDesactives int
}

// vueFiche is an account's sheet (Compte nil: creation).
type vueFiche struct {
	Compte  *ligne
	Groupes []groupeDroits // current rights groups
	Saisie  saisie
	Sel     selecteur.Selecteur
	NbSites int // the hub's sites
	Cree    *cree
	Ko      bool
}

// nouvelleSaisie is the empty creation form.
func nouvelleSaisie(ctx context.Context) saisie {
	return saisie{Role: "technicien", Groupe: droits.GroupeTechnicien, TousSites: true}
}

// pageUtilisateursAncienne serves GET /users: 301 to the list, or to the
// sheet of ?edit=N.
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
	v := vueListe{Desactives: r.URL.Query().Get("disabled") == "1"}
	for _, c := range l {
		if !c.Actif {
			v.NbDesactives++
		}
		if c.Actif || v.Desactives {
			v.Lignes = append(v.Lignes, c)
		}
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "users.title"), Nav: "reglages", Donnees: v})
}

// pageFiche serves GET /settings/users/{id} and /settings/users/new (id 0).
func pageFiche(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64) {
	if id == 0 {
		rendreFiche(w, r, d, http.StatusOK, 0, "", vueFiche{Saisie: nouvelleSaisie(r.Context())}, selecteur.Selection{}, "", false)
		return
	}
	ficheEnregistree(w, r, d, http.StatusOK, id, "", false, nil)
}

// ficheEnregistree displays the sheet of account id as in the database.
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

// rendreFiche displays the sheet of account id (0: creation) with the
// selection sel; an empty v.Saisie takes the account's values.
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
	// Only an admin gives the Administrator group: not offered to the others,
	// unless the account already has it.
	if !app.UtilisateurDe(ctx).EstAdmin() && (v.Compte == nil || v.Compte.Role != "admin") {
		v.Groupes = slices.DeleteFunc(v.Groupes, func(g groupeDroits) bool { return g.ID == droits.GroupeAdministrateur })
	}
	if v.Saisie.Groupe == 0 {
		// Form that only posted the role: the role's group, or the account's if
		// it suits.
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

// groupesDe returns the current groups granted to the account.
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
		FROM utilisateurs u WHERE u.client = 0 ORDER BY u.actif DESC, u.nom COLLATE NOCASE, u.id`)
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
		x.Groupe = nomAffiche(i18n.LangueDe(ctx), x.GroupeID, x.Groupe)
		l = append(l, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Identifiant assigns the missing identifier: outside the read.
	for i := range l {
		if l[i].Identifiant, err = techniciens.Identifiant(ctx, d, l[i].ID); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// postDroits is what the sheet posts: role, access, selector's selection
// (and its action, without recording anything if it is not empty).
type postDroits struct {
	Role   string
	Groupe int64 // 0: the form only posted the role
	Tous   bool
	Sel    selecteur.Selection
	Action string
	Q      string
}

// lireDroits reads role, access and selection from a form; the "sites"
// checkboxes of an old form count as direct sites.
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

// saisieDe returns the posted input (name, address, role, access).
func saisieDe(r *http.Request, x postDroits) saisie {
	return saisie{Nom: r.PostForm.Get("nom"), Email: r.PostForm.Get("email"), Role: x.Role, Groupe: x.Groupe, TousSites: x.Tous}
}

// accorderGroupes makes the given groups the only ones granted to the
// account.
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
	// A creation sets a role and a rights group: only an admin gives the
	// Administrator group, under elevation in any case.
	if err == nil && x.Role == "admin" && !u.EstAdmin() {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	if err == nil && !auth.EleveStricte(ctx) {
		auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) { creer(w, r, d) })(w, r)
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

// codeSaisie returns the HTTP code of an input error; false for an
// internal error.
func codeSaisie(err error) (int, bool) {
	switch err {
	case ErrEmailPris, ErrDernierAdmin:
		return http.StatusConflict, true
	case errNom, errEmail, errRole, errGroupe, errGroupeSites, errLangue, ErrSiteInconnu,
		auth.ErrPasswordShort, auth.ErrPasswordLong, auth.ErrPasswordBlank:
		return http.StatusBadRequest, true
	}
	return 0, false
}

// lireCompte returns an account's name, role and state; ok false if it does not exist.
func lireCompte(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id int64) (nom, role string, actif, ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT nom, role, actif FROM utilisateurs WHERE id = ?`, id).Scan(&nom, &role, &actif)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, false, nil
	}
	return nom, role, actif, err == nil, err
}

// autreAdminActif says whether an active admin other than id remains.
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
	// Role or rights group set or changed: only an admin gives the
	// Administrator group, under elevation in any case.
	if err == nil {
		var ancienRole string
		var ancienGroupe int64
		switch e := d.DB.QueryRowContext(ctx, `SELECT role, IFNULL(groupe_droits_id, 0) FROM utilisateurs WHERE id = ?`, id).Scan(&ancienRole, &ancienGroupe); {
		case errors.Is(e, sql.ErrNoRows):
		case e != nil:
			erreurInterne(w, r, e)
			return
		case x.Role == "admin" && ancienRole != "admin" && !u.EstAdmin():
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
			return
		case id == u.ID && x.Groupe != 0 && x.Groupe != ancienGroupe && !u.EstAdmin():
			// Nor themselves a group holding a right they do not have.
			au, e := groupeAuDela(ctx, d.DB, u, x.Groupe)
			if e != nil {
				erreurInterne(w, r, e)
				return
			}
			if au {
				ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
				return
			}
			if !auth.EleveStricte(ctx) {
				auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) })(w, r)
				return
			}
		case (x.Role != ancienRole || (x.Groupe != 0 && x.Groupe != ancienGroupe)) && !auth.EleveStricte(ctx):
			auth.ExigerElevationStricte(d, func(w http.ResponseWriter, r *http.Request) { modifier(w, r, d) })(w, r)
			return
		}
	}
	// The sites and site groups before, to write journal.user_rights_changed
	// only when the rights change.
	var ancienSites, ancienGroupesSites []int64
	if err == nil {
		if ancienSites, err = sitesDe(ctx, d.DB, id); err == nil {
			ancienGroupesSites, err = groupesDe(ctx, d, id)
		}
	}
	// Name and address only change if they are posted.
	_, avecNom := r.PostForm["nom"]
	_, avecEmail := r.PostForm["email"]
	var ancienNom, ancienEmail, ancienRole string
	var ancienGroupe int64
	var ancienTous bool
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
			ancienRole = ancien
			if err := tx.QueryRowContext(ctx, `SELECT IFNULL(groupe_droits_id, 0), tous_sites FROM utilisateurs WHERE id = ?`, id).Scan(&ancienGroupe, &ancienTous); err != nil {
				return err
			}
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
			// Without a posted group: that of the role, or the group in place if it
			// suits the role.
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
	var groupe int64
	var tous bool
	var nouveauxSites, nouveauxGroupesSites []int64
	if err == nil {
		err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(groupe_droits_id, 0), tous_sites FROM utilisateurs WHERE id = ?`, id).Scan(&groupe, &tous)
	}
	if err == nil {
		if nouveauxSites, err = sitesDe(ctx, d.DB, id); err == nil {
			nouveauxGroupesSites, err = groupesDe(ctx, d, id)
		}
	}
	if err == nil && (x.Role != ancienRole || groupe != ancienGroupe || tous != ancienTous ||
		!slices.Equal(nouveauxSites, ancienSites) || !slices.Equal(nouveauxGroupesSites, ancienGroupesSites)) {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.user_rights_changed", nom+" · "+resumeDroits(ctx, d, x.Role, x.Tous, x.Sel.Sites))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// internal/acces closes what the account no longer sees; the admins are
	// notified (catalog).
	// Detail only when the role, the rights group or the "all sites" reach
	// changed: without it the event closes sessions but notifies no one.
	var detail map[string]string
	if x.Role != ancienRole || groupe != ancienGroupe || tous != ancienTous {
		detail = map[string]string{"nom": nom, "groupe": nomGroupeDroits(ctx, d, id)}
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: detail})
	ficheEnregistree(w, r, d, http.StatusOK, id, i18n.TC(ctx, "users.saved"), false, nil)
}

// nomGroupeDroits returns the name of account id's rights group, "" if
// unreadable (detail of utilisateur.droits).
func nomGroupeDroits(ctx context.Context, d *app.Deps, id int64) string {
	var nom string
	d.DB.QueryRowContext(ctx, `SELECT g.nom FROM utilisateurs u JOIN groupes_droits g ON g.id = u.groupe_droits_id WHERE u.id = ?`, id).Scan(&nom)
	return nom
}

// ecrireIdentite changes the posted name and address of account id.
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

// ouSinon returns err if it is not nil, otherwise repli.
func ouSinon(err, repli error) error {
	if err != nil {
		return err
	}
	return repli
}

// resumeDroits describes the rights for the log detail, without
// language-specific text: "technicien · *" (all sites),
// "technicien · —" (none), "technicien · Clinique Nord, Cabinet Est".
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

// changerEtat disables or reactivates an account. Disabling expires all
// its web sessions and refuses to leave the hub without an active admin.
func changerEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, actif bool) {
	ctx := r.Context()
	id := idChemin(r)
	switch err := appliquerEtat(ctx, d, app.UtilisateurDe(ctx), id, actif); {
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
	message := i18n.TC(ctx, "users.enabled")
	if !actif {
		message = i18n.TC(ctx, "users.disabled")
	}
	ficheEnregistree(w, r, d, http.StatusOK, id, message, false, nil)
}

// appliquerEtat disables or reactivates account id on behalf of u, logs
// it and, for a disabling, publishes it.
func appliquerEtat(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64, actif bool) error {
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
				// Revoked, not suspended: a reactivated account adds its keys again.
				_, err = auth.RevoquerAcces(ctx, tx, id, maintenant)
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
	if err != nil || !change {
		return err
	}
	action := "journal.user_enabled"
	if !actif {
		action = "journal.user_disabled"
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, nom); err != nil {
		return err
	}
	if !actif {
		d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDesactive, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
			Acteur: u.Nom, Detail: map[string]string{"nom": nom}})
	}
	return nil
}
