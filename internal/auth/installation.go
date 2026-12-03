package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// LongueurMinMotDePasse est la longueur minimale d'un mot de passe, en caractères.
const LongueurMinMotDePasse = 12

// errDejaInstalle signale une installation tentée alors qu'un utilisateur existe.
var errDejaInstalle = errors.New("hub déjà installé")

// PreparerInstallation, si aucun utilisateur n'existe, tire un nouveau
// jeton d'installation, en garde le hash dans meta.jeton_installation et
// l'écrit dans le log : c'est lui qui permet de créer le premier admin.
func PreparerInstallation(ctx context.Context, d *app.Deps) error {
	n, err := nombreUtilisateurs(ctx, d)
	if err != nil || n > 0 {
		return err
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	if _, err := d.DB.ExecContext(ctx,
		`INSERT INTO meta (cle, valeur) VALUES ('jeton_installation', ?)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur`, store.HashJeton(jeton)); err != nil {
		return err
	}
	log.Printf("jeton d'installation : %s", jeton)
	return nil
}

func pageInstallation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	n, err := nombreUtilisateurs(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if n > 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	ui.Afficher(w, r, gabarits, "installation", ui.Page{Titre: i18n.TC(r.Context(), "setup.title"), Nu: true})
}

// formInstallation est repassé à la page pour ne pas faire tout ressaisir.
type formInstallation struct {
	Nom, Email string
}

func installer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	if !jetonInstallationValide(ctx, d, r.PostFormValue("jeton")) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "setup.error.token"))
		return
	}
	f := formInstallation{
		Nom:   strings.TrimSpace(r.PostFormValue("nom")),
		Email: strings.ToLower(strings.TrimSpace(r.PostFormValue("email"))),
	}
	mdp := r.PostFormValue("mot_de_passe")
	refus := func(message string) {
		ui.Afficher(w, r, gabarits, "installation", ui.Page{Titre: i18n.TC(ctx, "setup.title"), Nu: true, Message: message, Donnees: f})
	}
	if a, err := mail.ParseAddress(f.Email); err != nil || a.Address != f.Email {
		refus(i18n.TC(ctx, "setup.error.email"))
		return
	}
	if utf8.RuneCountInString(mdp) < LongueurMinMotDePasse {
		refus(i18n.TC(ctx, "setup.error.password_short"))
		return
	}
	if mdp != r.PostFormValue("confirmation") {
		refus(i18n.TC(ctx, "setup.error.password_mismatch"))
		return
	}
	if f.Nom == "" {
		f.Nom = f.Email[:strings.IndexByte(f.Email, '@')]
	}
	hash, err := HacherMotDePasse(mdp)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	id, err := creerAdmin(ctx, d, f, hash)
	if errors.Is(err, errDejaInstalle) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "setup.error.token"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &id, f.Nom, nil, "journal.hub_installed", f.Email); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	if err := ouvrirSession(w, r, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}

// jetonInstallationValide compare le jeton présenté à celui de meta, tant
// qu'aucun utilisateur n'existe.
func jetonInstallationValide(ctx context.Context, d *app.Deps, jeton string) bool {
	if jeton == "" {
		return false
	}
	if n, err := nombreUtilisateurs(ctx, d); err != nil || n > 0 {
		return false
	}
	var attendu []byte
	if err := d.DB.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'jeton_installation'`).Scan(&attendu); err != nil || len(attendu) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(store.HashJeton(jeton)), attendu) == 1
}

// creerAdmin crée le premier admin et consomme le jeton d'installation,
// dans une même transaction ; errDejaInstalle si un utilisateur existe.
func creerAdmin(ctx context.Context, d *app.Deps, f formInstallation, hash string) (int64, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM utilisateurs`).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errDejaInstalle
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, actif, cree_le) VALUES (?, ?, 'admin', 1, ?, 1, ?)`,
		f.Email, f.Nom, hash, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE meta SET valeur = NULL WHERE cle = 'jeton_installation'`); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return id, tx.Commit()
}
