// Package auth : installation du hub, connexion par e-mail et mot de
// passe, sessions web et droits par site.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Paramètres argon2id.
const (
	argonTemps     = 2
	argonMemoire   = 64 * 1024 // Kio
	argonParallele = 1
	argonSel       = 16
	argonCle       = 32
)

// argonSimultanes borne les calculs argon2 en cours (64 Mio chacun).
const argonSimultanes = 4

// calculArgon est argon2.IDKey, remplaçable par les tests.
var calculArgon = argon2.IDKey

// jetonsArgon est le sémaphore des calculs argon2 : sans lui, des
// connexions en rafale demandent 64 Mio chacune et épuisent la mémoire.
var jetonsArgon = make(chan struct{}, argonSimultanes)

func deriver(mdp, sel []byte, temps, memoire uint32, par uint8, n uint32) []byte {
	jetonsArgon <- struct{}{}
	defer func() { <-jetonsArgon }()
	return calculArgon(mdp, sel, temps, memoire, par, n)
}

// Essais de connexion ou d'installation permis par adresse et par minute.
const (
	essaisMax     = 5
	essaisFenetre = time.Minute
)

// HacherMotDePasse rend le hash argon2id du mot de passe, au format PHC.
func HacherMotDePasse(mdp string) (string, error) {
	sel := make([]byte, argonSel)
	if _, err := rand.Read(sel); err != nil {
		return "", err
	}
	cle := deriver([]byte(mdp), sel, argonTemps, argonMemoire, argonParallele, argonCle)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemoire, argonTemps, argonParallele,
		base64.RawStdEncoding.EncodeToString(sel), base64.RawStdEncoding.EncodeToString(cle)), nil
}

// VerifierMotDePasse dit si mdp correspond au hash ; un hash mal formé
// rend faux.
func VerifierMotDePasse(hash, mdp string) bool {
	p := strings.Split(hash, "$")
	if len(p) != 6 || p[1] != "argon2id" {
		return false
	}
	var version int
	var m uint32
	var t uint32
	var par uint8
	if _, err := fmt.Sscanf(p[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(p[3], "m=%d,t=%d,p=%d", &m, &t, &par); err != nil || m == 0 || t == 0 || par == 0 {
		return false
	}
	sel, err := base64.RawStdEncoding.DecodeString(p[4])
	if err != nil {
		return false
	}
	attendu, err := base64.RawStdEncoding.DecodeString(p[5])
	if err != nil || len(attendu) == 0 {
		return false
	}
	cle := deriver([]byte(mdp), sel, t, m, par, uint32(len(attendu)))
	return subtle.ConstantTimeCompare(cle, attendu) == 1
}

// hashLeurre sert à vérifier un mot de passe quand l'e-mail est inconnu
// ou que le compte n'a pas encore de mot de passe (invitation en attente),
// pour que la réponse prenne le même temps.
var hashLeurre = sync.OnceValue(func() string {
	h, _ := HacherMotDePasse("relais-leurre")
	return h
})

// Monter monte GET/POST /setup et les étapes de l'assistant
// (/setup/network, /setup/wifi), GET/POST /login, POST /logout, les étapes
// du second facteur (/login/verify, /login/passkey), l'élévation
// (/auth/elevate) et /profile/security.
func Monter(mux *http.ServeMux, d *app.Deps) {
	lim := &limiteur{essais: map[string][]time.Time{}, fiables: d.Cfg.ProxiesFiables}
	c := nouveauControle(d)
	c.monterDeuxEtapes(mux)
	c.monterElevation(mux)
	c.monterSecurite(mux)
	mux.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) { pageInstallation(w, r, d) })
	mux.HandleFunc("POST /setup", lim.limiter(func(w http.ResponseWriter, r *http.Request) { installer(w, r, d) }))
	monterAssistant(mux, d)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) { pageConnexion(w, r, d, c.wa != nil) })
	mux.HandleFunc("POST /login", lim.limiter(func(w http.ResponseWriter, r *http.Request) { connecter(w, r, d, c.wa != nil) }))
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) { deconnecter(w, r, d) })
}

// formConnexion est la donnée de connexion.html.
type formConnexion struct {
	Email   string
	Passkey bool // passkeys actives : bouton de connexion par passkey
}

func pageConnexion(w http.ResponseWriter, r *http.Request, d *app.Deps, passkey bool) {
	if n, err := nombreUtilisateurs(r.Context(), d); err == nil && n == 0 {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	ui.Afficher(w, r, gabarits, "connexion", ui.Page{Titre: i18n.TC(r.Context(), "login.title"), Nu: true, Donnees: formConnexion{Passkey: passkey}})
}

// connecter vérifie le mot de passe et ouvre une session qui attend le
// second facteur, ou doit en inscrire un.
func connecter(w http.ResponseWriter, r *http.Request, d *app.Deps, passkey bool) {
	ctx := r.Context()
	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	mdp := r.PostFormValue("mot_de_passe")

	var id int64
	var hash string
	var actif bool
	err := d.DB.QueryRowContext(ctx, `SELECT id, mdp_hash, actif FROM utilisateurs WHERE email = ?`, email).Scan(&id, &hash, &actif)
	// E-mail inconnu ou invitation en attente (mdp_hash « ! ») : même
	// calcul argon2 qu'un vrai compte, pour que le temps ne dise rien.
	if err != nil || !strings.HasPrefix(hash, "$argon2id$") {
		hash, actif = hashLeurre(), false
	}
	if !VerifierMotDePasse(hash, mdp) || !actif {
		ui.Afficher(w, r, gabarits, "connexion", ui.Page{Titre: i18n.TC(ctx, "login.title"), Nu: true, Message: i18n.TC(ctx, "login.error.refused"),
			Donnees: formConnexion{Email: email, Passkey: passkey}})
		return
	}
	a, err := deuxfa.AuMoinsUn(ctx, d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	etat, cible := etatInscription, "/profile/security"
	if a {
		etat, cible = etatDeuxFA, "/login/verify"
	}
	if _, err := ouvrirSessionEtat(w, r, d, id, etat, ""); err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, cible, http.StatusSeeOther)
}

func deconnecter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	fermerSession(w, r, d)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// limiteur compte les essais par adresse (par /64 en IPv6) sur une
// fenêtre glissante d'une minute.
type limiteur struct {
	mu      sync.Mutex
	essais  map[string][]time.Time
	fiables []netip.Prefix // RELAIS_TRUSTED_PROXIES
	max     int            // essais permis par fenêtre ; 0 vaut essaisMax
}

func (l *limiteur) limiter(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.permettre(app.CleLimite(app.AdresseClient(r, l.fiables)), time.Now()) {
			ui.Erreur(w, r, http.StatusTooManyRequests, i18n.TC(r.Context(), "auth.error.too_many"))
			return
		}
		h(w, r)
	}
}

func (l *limiteur) permettre(cle string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limite := maintenant.Add(-essaisFenetre)
	if len(l.essais) > 10000 {
		for k, e := range l.essais {
			if len(e) == 0 || e[len(e)-1].Before(limite) {
				delete(l.essais, k)
			}
		}
	}
	recents := l.essais[cle][:0]
	for _, t := range l.essais[cle] {
		if t.After(limite) {
			recents = append(recents, t)
		}
	}
	max := l.max
	if max == 0 {
		max = essaisMax
	}
	if len(recents) >= max {
		l.essais[cle] = recents
		return false
	}
	l.essais[cle] = append(recents, maintenant)
	return true
}
