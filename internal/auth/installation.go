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
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// LongueurMinMotDePasse is the minimum length of a password, in characters.
const LongueurMinMotDePasse = 12

// errDejaInstalle signals an installation attempted while a user exists.
var errDejaInstalle = errors.New("hub déjà installé")

// PreparerInstallation, if no user exists, draws a new installation
// token, keeps its hash in meta.jeton_installation and writes it to the
// log: it is what allows creating the first admin.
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
	if err := poserEtape(ctx, d.DB, etapeCompte); err != nil {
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
	ui.Afficher(w, r, gabarits, "installation", ui.Page{Titre: i18n.TC(r.Context(), "setup.title"), Nu: true, Donnees: formInstallation{}})
}

// formInstallation is passed back to the page so that nothing has to be
// typed again.
type formInstallation struct {
	Nom, Email string
}

// Etapes returns the page's step indicator.
func (formInstallation) Etapes() []etapeVue { return etapesVues(etapeCompte) }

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
	id, err := creerAdmin(ctx, d, f, hash, i18n.TC(ctx, "setup.default_site"))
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

// jetonInstallationValide compares the token presented with the one in
// meta, as long as no user exists.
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

// creerAdmin creates the first admin, in the language of the installation
// page, and the default site, named site, and consumes the installation
// token, in a single transaction; errDejaInstalle if a user exists.
func creerAdmin(ctx context.Context, d *app.Deps, f formInstallation, hash, site string) (int64, error) {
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
		`INSERT INTO utilisateurs (email, nom, role, groupe_droits_id, tous_sites, mdp_hash, actif, cree_le, langue) VALUES (?, ?, 'admin', 1, 1, ?, 1, ?, ?)`,
		f.Email, f.Nom, hash, time.Now().Unix(), i18n.LangueDe(ctx))
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := store.CreerSiteParDefaut(ctx, tx, site); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE meta SET valeur = NULL WHERE cle = 'jeton_installation'`); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err := poserEtape(ctx, tx, etapeDeuxFA); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Steps of the installation wizard (meta.installation_etape). Without a
// value in the database, the hub is deemed installed: the milestone 2
// migration sets "fini" on a hub that already has users, and only
// PreparerInstallation sets "compte".
const (
	etapeCompte   = "compte"
	etapeDeuxFA   = "deuxfa"
	etapeReseau   = "reseau"
	etapeWifi     = "wifi"
	etapeFini     = "fini"
	wifiDefaut    = "Relais"
	mdpWifiTaille = 16
)

// ordreEtapes gives the order of the steps and the page of each.
var ordreEtapes = []struct{ etape, page, cle string }{
	{etapeCompte, "/setup", "setup.step.account"},
	{etapeDeuxFA, "/account/security", "setup.step.2fa"},
	{etapeReseau, "/setup/network", "setup.step.network"},
	{etapeWifi, "/setup/wifi", "setup.step.wifi"},
}

// etapeVue is a step of the indicator.
type etapeVue struct {
	Numero          int
	Cle             string
	Faite, Courante bool
}

func etapesVues(courante string) []etapeVue {
	var r []etapeVue
	faite := true
	for i, e := range ordreEtapes {
		if e.etape == courante {
			faite = false
		}
		r = append(r, etapeVue{Numero: i + 1, Cle: e.cle, Faite: faite, Courante: e.etape == courante})
	}
	return r
}

func pageEtape(etape string) string {
	for _, e := range ordreEtapes {
		if e.etape == etape {
			return e.page
		}
	}
	return "/devices"
}

// executeur is *sql.DB or *sql.Tx.
type executeur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func poserEtape(ctx context.Context, db executeur, etape string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO meta (cle, valeur) VALUES ('installation_etape', ?)
		ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur`, etape)
	return err
}

// installes remembers the hubs (*app.Deps) whose installation is
// finished: the step never goes back, the database is no longer reread.
var installes sync.Map

// etapeCourante returns the wizard step; "fini" without a value in the
// database.
func etapeCourante(ctx context.Context, d *app.Deps) (string, error) {
	if _, ok := installes.Load(d); ok {
		return etapeFini, nil
	}
	var e sql.NullString
	err := d.DB.QueryRowContext(ctx, `SELECT valeur FROM meta WHERE cle = 'installation_etape'`).Scan(&e)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !e.Valid || e.String == "" || e.String == etapeFini {
		installes.Store(d, true)
		return etapeFini, nil
	}
	return e.String, nil
}

// cheminsAssistant are the only paths allowed to an admin as long as the
// installation is not finished.
var cheminsAssistant = []string{"/setup/network", "/setup/wifi", "/logout"}

// cibleInstallation returns the page of the current step to which to send
// an admin with a complete session who requests chemin, or "" if they are
// allowed. The complete session proves the second factor: the "deuxfa"
// step then moves on to "reseau".
func cibleInstallation(ctx context.Context, d *app.Deps, u *app.Utilisateur, chemin string) (string, error) {
	if !u.EstAdmin() {
		return "", nil
	}
	e, err := etapeCourante(ctx, d)
	if err != nil || e == etapeFini {
		return "", err
	}
	if e == etapeCompte || e == etapeDeuxFA {
		e = etapeReseau
		if err := poserEtape(ctx, d.DB, e); err != nil {
			return "", err
		}
	}
	if dans(chemin, cheminsAssistant) {
		return "", nil
	}
	return pageEtape(e), nil
}

// enregistrerWifi and errWifiInvalide are reglages.EnregistrerWifi and
// reglages.ErrWifiInvalide, wired by reglages (which imports auth).
var (
	enregistrerWifi func(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error
	errWifiInvalide error
)

// BrancherWifi gives the wizard the recording of the management Wi‑Fi and
// the error it wraps when the input is refused.
func BrancherWifi(f func(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error, invalide error) {
	enregistrerWifi, errWifiInvalide = f, invalide
}

// monterAssistant mounts the wizard steps that follow the account and
// two-factor authentication.
func monterAssistant(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /setup/network", etape(d, etapeReseau, func(w http.ResponseWriter, r *http.Request) {
		afficherReseau(w, r, d, vueReseau{}, http.StatusOK, "")
	}))
	mux.HandleFunc("POST /setup/network", etape(d, etapeReseau, func(w http.ResponseWriter, r *http.Request) { choisirReseau(w, r, d) }))
	mux.HandleFunc("GET /setup/wifi", etape(d, etapeWifi, func(w http.ResponseWriter, r *http.Request) {
		pageWifi(w, r, vueWifi{Nom: wifiDefaut}, http.StatusOK, "")
	}))
	mux.HandleFunc("POST /setup/wifi", etape(d, etapeWifi, func(w http.ResponseWriter, r *http.Request) { choisirWifi(w, r, d) }))
}

// etape serves h to admins as long as the wizard is at the expected step;
// otherwise sends back to the current step, or to the fleet once the
// installation is finished.
func etape(d *app.Deps, attendue string, h http.HandlerFunc) http.HandlerFunc {
	return Admin(func(w http.ResponseWriter, r *http.Request) {
		e, err := etapeCourante(r.Context(), d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if e != attendue {
			http.Redirect(w, r, pageEtape(e), http.StatusSeeOther)
			return
		}
		h(w, r)
	})
}

// vueReseau is the data of installation-reseau.html.
type vueReseau struct {
	Actif    bool
	Courant  string
	Saisi    string
	Conflits []conflitVu
}

type conflitVu struct{ Reseau, Source string }

// Etapes returns the page's step indicator.
func (vueReseau) Etapes() []etapeVue { return etapesVues(etapeReseau) }

// tunnelDe returns the hub's tunnel; failing that, an inactive tunnel on
// the same database.
func tunnelDe(d *app.Deps) *tunnel.Tunnel {
	if t, ok := d.Tunnel.(*tunnel.Tunnel); ok {
		return t
	}
	t, _ := tunnel.New(d)
	return t
}

func afficherReseau(w http.ResponseWriter, r *http.Request, d *app.Deps, v vueReseau, code int, message string) {
	ctx := r.Context()
	t := tunnelDe(d)
	courant, _, err := t.Reseaux(ctx)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Actif, v.Courant = t.Actif(), courant.String()
	if v.Saisi == "" {
		v.Saisi = v.Courant
		if p, err := tunnel.Proposer(ctx, d); err == nil {
			v.Saisi = p.String()
		}
	}
	ui.Afficher(w, r, gabarits, "installation-reseau", ui.Page{Code: code, Titre: i18n.TC(ctx, "setup.title"), Nu: true, Message: message, Donnees: v})
}

// choisirReseau serves POST /setup/network, like POST /settings/network:
// a network that overlaps a known network is only written with force=1
// ("Continuer quand même"). An inactive tunnel does not block: the
// network is kept for the day it becomes active.
func choisirReseau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	saisi := strings.TrimSpace(r.PostFormValue("network"))
	v := vueReseau{Saisi: saisi}
	p, err := netip.ParsePrefix(saisi)
	if err == nil {
		err = tunnel.ValiderReseau(p)
	}
	if err != nil {
		afficherReseau(w, r, d, v, http.StatusBadRequest, i18n.TC(ctx, "settings.network.error.invalid"))
		return
	}
	if r.PostFormValue("force") != "1" {
		conflits, err := tunnel.Chevauchements(ctx, d, p)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if len(conflits) > 0 {
			for _, c := range conflits {
				v.Conflits = append(v.Conflits, conflitVu{Reseau: c.Reseau.String(), Source: tunnel.SourceLisible(ctx, c.Source)})
			}
			afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.overlap"))
			return
		}
	}
	switch err := tunnelDe(d).ChangerReseau(ctx, app.UtilisateurDe(ctx), p); {
	case errors.Is(err, tunnel.ErrRenumerotationEnCours):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.in_progress"))
		return
	case errors.Is(err, tunnel.ErrInactif):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.inactive"))
		return
	case errors.Is(err, tunnel.ErrReseauPlein):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.full"))
		return
	case err != nil:
		erreurInterne(w, r, err)
		return
	}
	if err := poserEtape(ctx, d.DB, etapeWifi); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/setup/wifi", http.StatusSeeOther)
}

// vueWifi is the data of installation-wifi.html.
type vueWifi struct {
	Nom, MotDePasse string
}

// Etapes returns the page's step indicator.
func (vueWifi) Etapes() []etapeVue { return etapesVues(etapeWifi) }

func pageWifi(w http.ResponseWriter, r *http.Request, v vueWifi, code int, message string) {
	if v.MotDePasse == "" {
		mdp, err := chiffrement.MotDePasseAleatoire(mdpWifiTaille)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.MotDePasse = mdp
	}
	w.Header().Set("Cache-Control", "no-store")
	ui.Afficher(w, r, gabarits, "installation-wifi", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "setup.title"), Nu: true, Message: message, Donnees: v})
}

// choisirWifi serves POST /setup/wifi: the Wi‑Fi is recorded and
// broadcast by reglages, the installation is finished.
func choisirWifi(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	v := vueWifi{Nom: strings.TrimSpace(r.PostFormValue("wifi_nom")), MotDePasse: r.PostFormValue("wifi_mdp")}
	if enregistrerWifi == nil {
		erreurInterne(w, r, errors.New("enregistrement du Wi‑Fi non branché"))
		return
	}
	if v.MotDePasse == "" {
		pageWifi(w, r, v, http.StatusBadRequest, i18n.TC(ctx, "setup.wifi.error.password"))
		return
	}
	err := enregistrerWifi(ctx, d, u, v.Nom, v.MotDePasse)
	if errWifiInvalide != nil && errors.Is(err, errWifiInvalide) {
		pageWifi(w, r, v, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errWifiInvalide.Error()+" : "))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := poserEtape(ctx, d.DB, etapeFini); err != nil {
		erreurInterne(w, r, err)
		return
	}
	installes.Store(d, true)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.setup_finished", ""); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	http.Redirect(w, r, "/devices", http.StatusSeeOther)
}
