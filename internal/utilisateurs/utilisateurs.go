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
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Nouveau décrit un compte à créer.
type Nouveau struct {
	Nom, Email, Role string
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
	res, err := tx.ExecContext(ctx, `INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, langue, actif, cree_le) VALUES (?, ?, ?, ?, ?, ?, 1, ?)`,
		n.Email, n.Nom, n.Role, n.TousSites, hash, n.Langue, time.Now().Unix())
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
	TousSites, Actif  bool
	NbSites, NbCles   int
	DerniereConnexion sql.NullInt64
	DesactiveLe       sql.NullInt64
	Identifiant       string // celui du boîtier
	TOTP, Passkeys    int
	Invitation        string // "" | "attente" | "expiree" : invitation non acceptée
}

// AucunSite dit si la colonne Sites vaut « — » : compte désactivé, ou
// technicien sans site.
func (l ligne) AucunSite() bool {
	return !l.Actif || (!l.TousSites && l.NbSites == 0 && l.Role != "admin")
}

// TousLesSites dit si la colonne Sites vaut « tous ».
func (l ligne) TousLesSites() bool { return l.TousSites || l.Role == "admin" }

type caseSite struct {
	ID    int64
	Nom   string
	Coche bool
}

// saisie garde le formulaire de création pour le réafficher après une erreur.
type saisie struct {
	Nom, Email, Role, Langue string
	TousSites                bool
	Sites                    []int64
}

// cree est l'invitation qui vient de partir : par mail, ou par le lien à
// copier, affiché cette seule fois.
type cree struct{ Nom, Lien string }

type acces struct {
	Tous  bool
	Sites []caseSite
}

type vueUtilisateurs struct {
	Lignes   []ligne
	Modifier *ligne
	Acces    acces // du panneau Modifier, ou du formulaire de création
	Saisie   saisie
	Langues  []choixLangue // du formulaire de création
	Cree     *cree
	Ko       bool
}

// nouvelleSaisie est le formulaire de création vide.
func nouvelleSaisie(ctx context.Context) saisie {
	return saisie{Role: "technicien", TousSites: true, Langue: i18n.LangueDe(ctx)}
}

func pageUtilisateurs(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	var id int64
	if s := r.URL.Query().Get("edit"); s != "" {
		id, _ = strconv.ParseInt(s, 10, 64)
		if id <= 0 {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "users.error.not_found"))
			return
		}
	}
	rendreUtilisateurs(w, r, d, http.StatusOK, id, "", &vueUtilisateurs{Saisie: nouvelleSaisie(r.Context())})
}

// rendreUtilisateurs affiche la liste, avec le panneau Modifier du compte
// modifierID s'il n'est pas nul, sinon le formulaire de création.
func rendreUtilisateurs(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, modifierID int64, message string, v *vueUtilisateurs) {
	ctx := r.Context()
	var err error
	if v.Lignes, err = listerComptes(ctx, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	coches := v.Saisie.Sites
	v.Acces.Tous = v.Saisie.TousSites
	if modifierID != 0 {
		for i := range v.Lignes {
			if v.Lignes[i].ID == modifierID {
				v.Modifier = &v.Lignes[i]
			}
		}
		if v.Modifier == nil {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "users.error.not_found"))
			return
		}
		v.Acces.Tous = v.Modifier.TousSites
		if coches, err = sitesDe(ctx, d.DB, modifierID); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if v.Acces.Sites, err = listerSites(ctx, d, coches); err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, l := range i18n.Langues {
		v.Langues = append(v.Langues, choixLangue{Code: l, Nom: i18n.T(l, "profile.language.name"), Choisie: l == v.Saisie.Langue})
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Code: code, Titre: i18n.TC(ctx, "users.title"), Nav: "utilisateurs", Donnees: v, Message: message})
}

func listerComptes(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT u.id, u.nom, u.email, u.role, u.tous_sites, u.actif,
			(SELECT COUNT(DISTINCT s.site_id) FROM sites_ouverts s WHERE s.utilisateur_id = u.id),
			(SELECT COUNT(*) FROM cles_ssh c WHERE c.utilisateur_id = u.id AND c.retiree_le IS NULL),
			u.derniere_connexion, u.desactive_le,
			(SELECT COUNT(*) FROM totp t WHERE t.utilisateur_id = u.id AND t.confirme_le IS NOT NULL AND t.retire_le IS NULL),
			(SELECT COUNT(*) FROM passkeys p WHERE p.utilisateur_id = u.id AND p.retiree_le IS NULL),
			(SELECT MAX(i.expire_le) FROM invitations i WHERE i.utilisateur_id = u.id AND i.utilise_le IS NULL AND i.annulee_le IS NULL)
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
		if err := rows.Scan(&x.ID, &x.Nom, &x.Email, &x.Role, &x.TousSites, &x.Actif, &x.NbSites, &x.NbCles,
			&x.DerniereConnexion, &x.DesactiveLe, &x.TOTP, &x.Passkeys, &invitation); err != nil {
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

func listerSites(ctx context.Context, d *app.Deps, coches []int64) ([]caseSite, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM sites ORDER BY nom COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var s []caseSite
	for rows.Next() {
		var c caseSite
		if err := rows.Scan(&c.ID, &c.Nom); err != nil {
			return nil, err
		}
		c.Coche = slices.Contains(coches, c.ID)
		s = append(s, c)
	}
	return s, rows.Err()
}

// lireDroits lit rôle, accès et sites cochés d'un formulaire.
func lireDroits(r *http.Request) (role string, tous bool, sites []int64, err error) {
	if err := r.ParseForm(); err != nil {
		return "", false, nil, err
	}
	role = r.PostForm.Get("role")
	if role != "admin" && role != "technicien" {
		return "", false, nil, errRole
	}
	tous = r.PostForm.Get("acces") != "certains"
	for _, s := range r.PostForm["sites"] {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return "", false, nil, ErrSiteInconnu
		}
		if !slices.Contains(sites, id) {
			sites = append(sites, id)
		}
	}
	return role, tous, sites, nil
}

func creer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	role, tous, sites, err := lireDroits(r)
	s := saisie{Nom: r.PostForm.Get("nom"), Email: r.PostForm.Get("email"), Role: role, Langue: r.PostForm.Get("langue"), TousSites: tous, Sites: sites}
	if err == nil {
		var id int64
		id, _, err = Creer(r.Context(), d, Nouveau{Nom: s.Nom, Email: s.Email, Role: role, TousSites: tous, Sites: sites, Langue: s.Langue}, u.ID)
		if err == nil {
			c, err := inviterCompte(r, d, id, u)
			if err != nil {
				erreurInterne(w, r, err)
				return
			}
			rendreUtilisateurs(w, r, d, http.StatusOK, 0, messageInvitation(r.Context(), c), &vueUtilisateurs{Cree: c, Saisie: nouvelleSaisie(r.Context())})
			return
		}
	}
	code, ok := codeSaisie(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	rendreUtilisateurs(w, r, d, code, 0, messageErreur(r.Context(), err), &vueUtilisateurs{Saisie: s, Ko: true})
}

// codeSaisie rend le code HTTP d'une erreur de saisie ; faux pour une
// erreur interne.
func codeSaisie(err error) (int, bool) {
	switch err {
	case ErrEmailPris, ErrDernierAdmin:
		return http.StatusConflict, true
	case errNom, errEmail, errRole, errCourt, errLangue, ErrSiteInconnu:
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
	role, tous, sites, err := lireDroits(r)
	if err == nil {
		err = func() error {
			tx, err := d.DB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			_, ancien, actif, ok, err := lireCompte(ctx, tx, id)
			if err != nil || !ok {
				return errIntrouvable(err)
			}
			if ancien == "admin" && actif && role != "admin" {
				if autre, err := autreAdminActif(ctx, tx, id); err != nil || !autre {
					return ouSinon(err, ErrDernierAdmin)
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET role = ?, tous_sites = ? WHERE id = ?`, role, tous, id); err != nil {
				return err
			}
			if !tous {
				if err := ecrireSites(ctx, tx, id, sites); err != nil {
					return err
				}
			}
			return tx.Commit()
		}()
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
		rendreUtilisateurs(w, r, d, code, id, messageErreur(ctx, err), &vueUtilisateurs{Ko: true})
		return
	}
	nom, _, _, _, err := lireCompte(ctx, d.DB, id)
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.user_rights_changed", nom+" · "+resumeDroits(ctx, d, role, tous, sites))
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Interne : internal/acces ferme ce que le compte ne voit plus.
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"nom": nom}})
	rendreUtilisateurs(w, r, d, http.StatusOK, id, i18n.TC(ctx, "users.saved"), &vueUtilisateurs{})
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
		rendreUtilisateurs(w, r, d, http.StatusConflict, id, messageErreur(ctx, err), &vueUtilisateurs{Ko: true})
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
	rendreUtilisateurs(w, r, d, http.StatusOK, id, message, &vueUtilisateurs{})
}
