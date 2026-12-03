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
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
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

// formInstallation est repassé à la page pour ne pas faire tout ressaisir.
type formInstallation struct {
	Nom, Email string
}

// Etapes rend l'indicateur d'étapes de la page.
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
	if err := poserEtape(ctx, tx, etapeDeuxFA); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Étapes de l'assistant d'installation (meta.installation_etape). Sans
// valeur en base, le hub est réputé installé : la migration du jalon 2
// pose « fini » sur un hub qui a déjà des utilisateurs, et seul
// PreparerInstallation pose « compte ».
const (
	etapeCompte   = "compte"
	etapeDeuxFA   = "deuxfa"
	etapeReseau   = "reseau"
	etapeWifi     = "wifi"
	etapeFini     = "fini"
	wifiDefaut    = "Relais"
	mdpWifiTaille = 16
)

// ordreEtapes donne l'ordre des étapes et la page de chacune.
var ordreEtapes = []struct{ etape, page, cle string }{
	{etapeCompte, "/setup", "setup.step.account"},
	{etapeDeuxFA, "/profile/security", "setup.step.2fa"},
	{etapeReseau, "/setup/network", "setup.step.network"},
	{etapeWifi, "/setup/wifi", "setup.step.wifi"},
}

// etapeVue est une étape de l'indicateur.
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

// executeur est *sql.DB ou *sql.Tx.
type executeur interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func poserEtape(ctx context.Context, db executeur, etape string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO meta (cle, valeur) VALUES ('installation_etape', ?)
		ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur`, etape)
	return err
}

// installes retient les hubs (*app.Deps) dont l'installation est finie :
// l'étape ne revient jamais en arrière, la base n'est plus relue.
var installes sync.Map

// etapeCourante rend l'étape de l'assistant ; « fini » sans valeur en base.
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

// cheminsAssistant sont les seuls chemins permis à un admin tant que
// l'installation n'est pas finie.
var cheminsAssistant = []string{"/setup/network", "/setup/wifi", "/logout"}

// cibleInstallation rend la page de l'étape courante où renvoyer un admin
// à session complète qui demande chemin, ou "" s'il y a droit. La session
// complète prouve le second facteur : l'étape « deuxfa » passe alors à
// « reseau ».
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

// enregistrerWifi et errWifiInvalide sont reglages.EnregistrerWifi et
// reglages.ErrWifiInvalide, branchés par reglages (qui importe auth).
var (
	enregistrerWifi func(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error
	errWifiInvalide error
)

// BrancherWifi donne à l'assistant l'enregistrement du Wi‑Fi de gestion
// et l'erreur qu'il enveloppe quand la saisie est refusée.
func BrancherWifi(f func(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom, motDePasse string) error, invalide error) {
	enregistrerWifi, errWifiInvalide = f, invalide
}

// monterAssistant monte les étapes de l'assistant qui suivent le compte
// et la double authentification.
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

// etape sert h aux admins tant que l'assistant est à l'étape attendue ;
// sinon renvoie à l'étape courante, ou au parc une fois l'installation
// finie.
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

// vueReseau est la donnée de installation-reseau.html.
type vueReseau struct {
	Actif    bool
	Courant  string
	Saisi    string
	Conflits []conflitVu
}

type conflitVu struct{ Reseau, Source string }

// Etapes rend l'indicateur d'étapes de la page.
func (vueReseau) Etapes() []etapeVue { return etapesVues(etapeReseau) }

// tunnelDe rend le tunnel du hub ; à défaut, un tunnel inactif sur la
// même base.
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

// choisirReseau sert POST /setup/network, comme POST /settings/network :
// un réseau qui chevauche un réseau connu n'est écrit qu'avec force=1
// (« Continuer quand même »). Un tunnel inactif ne bloque pas : le réseau
// est gardé pour le jour où il sera actif.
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
				v.Conflits = append(v.Conflits, conflitVu{Reseau: c.Reseau.String(), Source: sourceConflit(ctx, c.Source)})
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

// sourceConflit traduit la source d'un conflit (« hote », « conteneur »,
// « boitier:<nom> »).
func sourceConflit(ctx context.Context, s string) string {
	switch {
	case s == "hote":
		return i18n.TC(ctx, "settings.network.conflict.host")
	case s == "conteneur":
		return i18n.TC(ctx, "settings.network.conflict.container")
	case strings.HasPrefix(s, "boitier:"):
		return i18n.TC(ctx, "settings.network.conflict.device", strings.TrimPrefix(s, "boitier:"))
	}
	return s
}

// vueWifi est la donnée de installation-wifi.html.
type vueWifi struct {
	Nom, MotDePasse string
}

// Etapes rend l'indicateur d'étapes de la page.
func (vueWifi) Etapes() []etapeVue { return etapesVues(etapeWifi) }

func pageWifi(w http.ResponseWriter, r *http.Request, v vueWifi, code int, message string) {
	if v.MotDePasse == "" {
		mdp, err := motDePasseWifi()
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		v.MotDePasse = mdp
	}
	w.Header().Set("Cache-Control", "no-store")
	ui.Afficher(w, r, gabarits, "installation-wifi", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "setup.title"), Nu: true, Message: message, Donnees: v})
}

// choisirWifi sert POST /setup/wifi : le Wi‑Fi est enregistré et diffusé
// par reglages, l'installation est finie.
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

const alphabetWifi = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// motDePasseWifi rend 16 caractères [A-Za-z0-9] tirés sans biais.
func motDePasseWifi() (string, error) {
	var b strings.Builder
	octet := make([]byte, 1)
	for b.Len() < mdpWifiTaille {
		if _, err := rand.Read(octet); err != nil {
			return "", err
		}
		if octet[0] < 248 { // 248 = 4 × 62
			b.WriteByte(alphabetWifi[int(octet[0])%len(alphabetWifi)])
		}
	}
	return b.String(), nil
}
