// Package auth: hub installation, login with e-mail and password, web
// sessions and per-site rights.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/crypto/argon2"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// argon2id parameters.
const (
	argonTemps     = 2
	argonMemoire   = 64 * 1024 // KiB
	argonParallele = 1
	argonSel       = 16
	argonCle       = 32
)

// argonSimultanes bounds the argon2 computations in progress (64 MiB each).
const argonSimultanes = 4

// calculArgon is argon2.IDKey, replaceable by the tests.
var calculArgon = argon2.IDKey

// jetonsArgon is the semaphore of the argon2 computations: without it,
// bursts of logins each ask for 64 MiB and exhaust the memory.
var jetonsArgon = make(chan struct{}, argonSimultanes)

func deriver(mdp, sel []byte, temps, memoire uint32, par uint8, n uint32) []byte {
	jetonsArgon <- struct{}{}
	defer func() { <-jetonsArgon }()
	return calculArgon(mdp, sel, temps, memoire, par, n)
}

// Login or installation attempts allowed per address and per minute.
const (
	essaisMax     = 5
	essaisFenetre = time.Minute
)

// HacherMotDePasse returns the argon2id hash of the password, in PHC format.
func HacherMotDePasse(mdp string) (string, error) {
	sel := make([]byte, argonSel)
	if _, err := rand.Read(sel); err != nil {
		return "", err
	}
	cle := deriver([]byte(mdp), sel, argonTemps, argonMemoire, argonParallele, argonCle)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemoire, argonTemps, argonParallele,
		base64.RawStdEncoding.EncodeToString(sel), base64.RawStdEncoding.EncodeToString(cle)), nil
}

// VerifierMotDePasse says whether mdp matches the hash; a malformed hash
// returns false.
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

// hashLeurre is used to verify a password when the e-mail is unknown or
// the account has no password yet (pending invitation), so that the
// response takes the same time.
var hashLeurre = sync.OnceValue(func() string {
	h, _ := HacherMotDePasse("relais-leurre")
	return h
})

// Monter mounts GET/POST /setup and the wizard steps (/setup/network,
// /setup/wifi), GET/POST /login, POST /logout, the second-factor steps
// (/login/verify, /login/passkey), elevation (/auth/elevate) and
// /profile/security.
func Monter(mux *http.ServeMux, d *app.Deps) {
	lim := &limiteur{essais: map[string][]time.Time{}, fiables: d.Cfg.ProxiesFiables}
	c := nouveauControle(d)
	c.monterDeuxEtapes(mux)
	c.monterElevation(mux)
	c.monterSecurite(mux)
	mux.HandleFunc("GET /setup", func(w http.ResponseWriter, r *http.Request) { pageInstallation(w, r, d) })
	mux.HandleFunc("POST /setup", lim.limiter(func(w http.ResponseWriter, r *http.Request) { installer(w, r, d) }))
	monterAssistant(mux, d)
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, r *http.Request) {
		pageConnexion(w, r, d, c.wa != nil, r.URL.Query().Get("reset") == "1")
	})
	mux.HandleFunc("POST /login", lim.limiter(func(w http.ResponseWriter, r *http.Request) { connecter(w, r, d, c.wa != nil) }))
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) { deconnecter(w, r, d) })
}

// formConnexion is the data of connexion.html.
type formConnexion struct {
	Email   string
	Passkey bool // passkeys enabled: passkey login button
	// Forgot: the forgotten password link is offered; ResetDone: back from
	// a password reset.
	Forgot, ResetDone bool
}

// PasswordResetOffered says whether the forgotten password path is open
// (a mail server is configured); set by the package that serves it, nil
// means closed.
var PasswordResetOffered func(ctx context.Context, d *app.Deps) bool

func resetOffered(ctx context.Context, d *app.Deps) bool {
	return PasswordResetOffered != nil && PasswordResetOffered(ctx, d)
}

func pageConnexion(w http.ResponseWriter, r *http.Request, d *app.Deps, passkey, resetDone bool) {
	if n, err := nombreUtilisateurs(r.Context(), d); err == nil && n == 0 {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	ui.Afficher(w, r, gabarits, "connexion", ui.Page{Titre: i18n.TC(r.Context(), "login.title"), Nu: true,
		Donnees: formConnexion{Passkey: passkey, Forgot: resetOffered(r.Context(), d), ResetDone: resetDone}})
}

// connecter checks the password and opens a session that waits for the
// second factor, or must register one.
func connecter(w http.ResponseWriter, r *http.Request, d *app.Deps, passkey bool) {
	ctx := r.Context()
	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	mdp := r.PostFormValue("mot_de_passe")

	var id int64
	var nom, hash string
	var actif bool
	err := d.DB.QueryRowContext(ctx, `SELECT id, nom, mdp_hash, actif FROM utilisateurs WHERE email = ?`, email).Scan(&id, &nom, &hash, &actif)
	// What was typed is only written to the journal when it is an
	// account's address: a password typed in the wrong field must not land
	// there (nor on stdout, where the journal is copied).
	saisie := "unknown"
	if err == nil {
		saisie = saisieBornee(email)
	}
	// Unknown e-mail or pending invitation (mdp_hash "!"): same argon2
	// computation as a real account, so that the timing reveals nothing.
	if err != nil || !strings.HasPrefix(hash, "$argon2id$") {
		hash, actif = hashLeurre(), false
	}
	adresse := app.AdresseClient(r, d.Cfg.ProxiesFiables)
	compte := err == nil && actif && strings.HasPrefix(hash, "$argon2id$")
	retenu := false
	if compte {
		if retenu, err = mdpRetenu(ctx, d, id, adresse, horloge()); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	// The password is checked even when the account is held back: the
	// answer, and its time, are those of a wrong password.
	bon := VerifierMotDePasse(hash, mdp)
	if compte && bon && !retenu {
		// Wrong passwords sent meanwhile may have held the account back
		// during the check.
		if retenu, err = mdpRetenu(ctx, d, id, adresse, horloge()); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if compte && !bon && !retenu {
		if err := mdpEchec(ctx, d, id, horloge()); err != nil {
			log.Printf("auth: password throttle: %v", err)
		}
	}
	if !bon || !actif || retenu {
		// No account linked, whether the address is an account's or not;
		// never the password.
		if _, err := journal.EcrireEchec(ctx, d.DB, nil, "", nil, "journal.login_failed", adresse+" · "+saisie,
			app.CleLimite(adresse)); err != nil {
			log.Printf("auth: journal : %v", err)
		}
		ui.Afficher(w, r, gabarits, "connexion", ui.Page{Titre: i18n.TC(ctx, "login.title"), Nu: true, Message: i18n.TC(ctx, "login.error.refused"),
			Donnees: formConnexion{Email: email, Passkey: passkey, Forgot: resetOffered(ctx, d)}})
		return
	}
	if err := mdpReussite(ctx, d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	a, err := deuxfa.AuMoinsUn(ctx, d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	etat, cible := etatInscription, "/account/security"
	if a {
		etat, cible = etatDeuxFA, "/login/verify"
	}
	if _, err := ouvrirSessionEtat(w, r, d, id, etat, ""); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &id, nom, nil, "journal.login", adresse); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	http.Redirect(w, r, cible, http.StatusSeeOther)
}

// saisieBornee returns a typed value fit for the journal: control
// characters removed, at most 64 characters.
func saisieBornee(s string) string {
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, s)
	if r := []rune(s); len(r) > 64 {
		s = string(r[:63]) + "…"
	}
	return s
}

func deconnecter(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	fermerSession(w, r, d)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// limiteur counts attempts per address (per /64 for IPv6) over a sliding
// one-minute window.
type limiteur struct {
	mu      sync.Mutex
	essais  map[string][]time.Time
	fiables []netip.Prefix // RELAIS_TRUSTED_PROXIES
	max     int            // attempts allowed per window; 0 means essaisMax
	fenetre time.Duration  // 0 means essaisFenetre
}

// Limiteur is the login's limiter, for the public forms of other
// packages: at most max attempts per key over a sliding window.
type Limiteur struct{ l *limiteur }

// NewLimiteur returns a limiter of max attempts per fenetre that reads
// the client's address behind RELAIS_TRUSTED_PROXIES, as the login's.
func NewLimiteur(d *app.Deps, max int, fenetre time.Duration) *Limiteur {
	return &Limiteur{&limiteur{essais: map[string][]time.Time{}, fiables: d.Cfg.ProxiesFiables, max: max, fenetre: fenetre}}
}

// Limiter answers 429 beyond the limit, counted per client address (per
// /64 in IPv6), as /login does.
func (l *Limiteur) Limiter(h http.HandlerFunc) http.HandlerFunc { return l.l.limiter(h) }

// Allow counts an attempt for key cle; false beyond the limit.
func (l *Limiteur) Allow(cle string) bool { return l.l.permettre(cle, time.Now()) }

func (l *limiteur) limiter(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, attente := l.permettreOuAttendre(app.CleLimite(app.AdresseClient(r, l.fiables)), time.Now()); !ok {
			tropDEssais(w, r, attente)
			return
		}
		h(w, r)
	}
}

// tropDEssais answers 429. A known wait (attente > 0) is sent as
// Retry-After and shown, rounded up: seconds under a minute, minutes
// beyond. Only for refusals that already answer 429: a held-back password
// still reads as a wrong one.
func tropDEssais(w http.ResponseWriter, r *http.Request, attente time.Duration) {
	ctx := r.Context()
	message := i18n.TC(ctx, "auth.error.too_many")
	if attente > 0 {
		s := int64((attente + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(s, 10))
		duree := i18n.TC(ctx, "auth.wait.seconds", s)
		if s >= 60 {
			duree = i18n.TC(ctx, "auth.wait.minutes", (s+59)/60)
		}
		message = i18n.TC(ctx, "auth.error.too_many_wait", duree)
	}
	ui.Erreur(w, r, http.StatusTooManyRequests, message)
}

func (l *limiteur) permettre(cle string, maintenant time.Time) bool {
	ok, _ := l.permettreOuAttendre(cle, maintenant)
	return ok
}

// permettreOuAttendre is permettre that also returns, on a refusal, the
// wait until the oldest counted attempt leaves the window.
func (l *limiteur) permettreOuAttendre(cle string, maintenant time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fenetre := l.fenetre
	if fenetre == 0 {
		fenetre = essaisFenetre
	}
	limite := maintenant.Add(-fenetre)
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
		return false, recents[len(recents)-max].Add(fenetre).Sub(maintenant)
	}
	l.essais[cle] = append(recents, maintenant)
	return true, 0
}
