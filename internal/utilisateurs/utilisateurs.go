package utilisateurs

import (
	"context"
	"crypto/rand"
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
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Nouveau décrit un compte à créer.
type Nouveau struct {
	Nom, Email, Role string
	TousSites        bool
	Sites            []int64
	MotDePasse       string // "" = généré
}

// Erreurs de saisie : leur texte est affiché tel quel.
var (
	ErrEmailPris    = errors.New("Cette adresse e-mail existe déjà")
	ErrDernierAdmin = errors.New("Il faut au moins un admin actif")
	ErrSiteInconnu  = errors.New("Site inconnu")
	errNom          = errors.New("Nom requis")
	errEmail        = errors.New("Adresse e-mail invalide")
	errRole         = errors.New("Rôle invalide")
	errCourt        = errors.New("Au moins 12 caractères")
)

const (
	longueurMotDePasse = 16
	minMotDePasse      = 12
	alphabetMotDePasse = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
)

// Creer crée un compte actif et rend son id et son mot de passe initial
// (celui de n, ou un mot de passe généré de 16 caractères). parID est
// l'admin qui crée le compte, 0 pour le système.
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
	}
	motDePasse = n.MotDePasse
	if motDePasse == "" {
		motDePasse = genererMotDePasse()
	} else if len([]rune(motDePasse)) < minMotDePasse {
		return 0, "", errCourt
	}
	hash, err := auth.HacherMotDePasse(motDePasse)
	if err != nil {
		return 0, "", err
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
	res, err := tx.ExecContext(ctx, `INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, actif, cree_le) VALUES (?, ?, ?, ?, ?, 1, ?)`,
		n.Email, n.Nom, n.Role, n.TousSites, hash, time.Now().Unix())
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
	err = journal.Ecrire(ctx, d.DB, acteurID, acteur, nil, fmt.Sprintf("Crée le compte de %s (%s)", n.Nom, n.Role), n.Email)
	return id, motDePasse, err
}

func genererMotDePasse() string {
	b := make([]byte, longueurMotDePasse)
	for i := range b {
		b[i] = alphabetMotDePasse[randN(len(alphabetMotDePasse))]
	}
	return string(b)
}

// randN rend un entier uniforme dans [0, n), n ≤ 256.
func randN(n int) int {
	limite := 256 - 256%n
	var b [1]byte
	for {
		rand.Read(b[:])
		if int(b[0]) < limite {
			return int(b[0]) % n
		}
	}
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
}

// Sites rend la colonne Sites : « tous », « 2 sites » ou « — ».
func (l ligne) Sites() string {
	switch {
	case !l.Actif || (!l.TousSites && l.NbSites == 0 && l.Role != "admin"):
		return "—"
	case l.TousSites || l.Role == "admin":
		return "tous"
	case l.NbSites == 1:
		return "1 site"
	}
	return strconv.Itoa(l.NbSites) + " sites"
}

type caseSite struct {
	ID    int64
	Nom   string
	Coche bool
}

// saisie garde le formulaire de création pour le réafficher après une erreur.
type saisie struct {
	Nom, Email, Role string
	TousSites        bool
	Sites            []int64
}

type cree struct{ Nom, MotDePasse string }

type acces struct {
	Tous  bool
	Sites []caseSite
}

type vueUtilisateurs struct {
	Lignes   []ligne
	Modifier *ligne
	Acces    acces // du panneau Modifier, ou du formulaire de création
	Saisie   saisie
	Cree     *cree
	Ko       bool
}

func pageUtilisateurs(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	var id int64
	if s := r.URL.Query().Get("modifier"); s != "" {
		id, _ = strconv.ParseInt(s, 10, 64)
		if id <= 0 {
			ui.Erreur(w, r, http.StatusNotFound, "Utilisateur introuvable")
			return
		}
	}
	rendreUtilisateurs(w, r, d, http.StatusOK, id, "", &vueUtilisateurs{Saisie: saisie{Role: "technicien", TousSites: true}})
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
			ui.Erreur(w, r, http.StatusNotFound, "Utilisateur introuvable")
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
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Code: code, Titre: "Utilisateurs", Nav: "utilisateurs", Donnees: v, Message: message})
}

func listerComptes(ctx context.Context, d *app.Deps) ([]ligne, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT u.id, u.nom, u.email, u.role, u.tous_sites, u.actif,
			(SELECT COUNT(*) FROM utilisateur_sites s WHERE s.utilisateur_id = u.id),
			(SELECT COUNT(*) FROM cles_ssh c WHERE c.utilisateur_id = u.id AND c.retiree_le IS NULL),
			u.derniere_connexion, u.desactive_le
		FROM utilisateurs u ORDER BY u.actif DESC, u.nom COLLATE NOCASE, u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ligne
	for rows.Next() {
		var x ligne
		if err := rows.Scan(&x.ID, &x.Nom, &x.Email, &x.Role, &x.TousSites, &x.Actif, &x.NbSites, &x.NbCles,
			&x.DerniereConnexion, &x.DesactiveLe); err != nil {
			return nil, err
		}
		l = append(l, x)
	}
	return l, rows.Err()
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
	s := saisie{Nom: r.PostForm.Get("nom"), Email: r.PostForm.Get("email"), Role: role, TousSites: tous, Sites: sites}
	if err == nil {
		var mdp string
		_, mdp, err = Creer(r.Context(), d, Nouveau{Nom: s.Nom, Email: s.Email, Role: role, TousSites: tous, Sites: sites}, u.ID)
		if err == nil {
			rendreUtilisateurs(w, r, d, http.StatusOK, 0, "", &vueUtilisateurs{
				Cree: &cree{Nom: strings.TrimSpace(s.Nom), MotDePasse: mdp}, Saisie: saisie{Role: "technicien", TousSites: true}})
			return
		}
	}
	code, ok := codeSaisie(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	rendreUtilisateurs(w, r, d, code, 0, err.Error(), &vueUtilisateurs{Saisie: s, Ko: true})
}

// codeSaisie rend le code HTTP d'une erreur de saisie ; faux pour une
// erreur interne.
func codeSaisie(err error) (int, bool) {
	switch err {
	case ErrEmailPris, ErrDernierAdmin:
		return http.StatusConflict, true
	case errNom, errEmail, errRole, errCourt, ErrSiteInconnu:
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
		ui.Erreur(w, r, http.StatusNotFound, "Utilisateur introuvable")
		return
	}
	if err != nil {
		code, ok := codeSaisie(err)
		if !ok {
			erreurInterne(w, r, err)
			return
		}
		rendreUtilisateurs(w, r, d, code, id, err.Error(), &vueUtilisateurs{Ko: true})
		return
	}
	nom, _, _, _, err := lireCompte(ctx, d.DB, id)
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "Modifie les droits de "+nom+" : "+resumeDroits(ctx, d, role, tous, sites), "")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	rendreUtilisateurs(w, r, d, http.StatusOK, id, "Enregistré", &vueUtilisateurs{})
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

// resumeDroits décrit les droits pour le journal : « technicien, tous les
// sites », « technicien, sites : Clinique Nord, Cabinet Est ».
func resumeDroits(ctx context.Context, d *app.Deps, role string, tous bool, sites []int64) string {
	if tous {
		return role + ", tous les sites"
	}
	if len(sites) == 0 {
		return role + ", aucun site"
	}
	var noms []string
	for _, s := range sites {
		var n string
		if err := d.DB.QueryRowContext(ctx, `SELECT nom FROM sites WHERE id = ?`, s).Scan(&n); err == nil {
			noms = append(noms, n)
		}
	}
	return role + ", sites : " + strings.Join(noms, ", ")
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
		}
		if err != nil {
			return err
		}
		change = true
		return tx.Commit()
	}()
	switch {
	case errors.Is(err, errIntrouvableUtilisateur):
		ui.Erreur(w, r, http.StatusNotFound, "Utilisateur introuvable")
		return
	case errors.Is(err, ErrDernierAdmin):
		rendreUtilisateurs(w, r, d, http.StatusConflict, id, err.Error(), &vueUtilisateurs{Ko: true})
		return
	case err != nil:
		erreurInterne(w, r, err)
		return
	}
	message := "Compte réactivé"
	action := "Réactive le compte de " + nom
	if !actif {
		message, action = "Compte désactivé", "Désactive le compte de "+nom
	}
	if change {
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, ""); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	rendreUtilisateurs(w, r, d, http.StatusOK, id, message, &vueUtilisateurs{})
}
