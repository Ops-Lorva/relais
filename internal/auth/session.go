package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	nomCookie    = "relais_session"
	dureeSession = 12 * time.Hour
	tailleJeton  = 32
	// dureeInactivite: a session without activity for this long ends,
	// within its 12 hours.
	dureeInactivite = 2 * time.Hour
	// pasActivite: the last activity of a session is written at most once
	// per this interval, not at each request.
	pasActivite = time.Minute
	// tailleUserAgent bounds the user agent kept with a session.
	tailleUserAgent = 256
)

// pasActiviteWS: interval at which an open WebSocket counts as activity
// of its session; replaceable by the tests.
var pasActiviteWS = pasActivite

// cheminsPublics are served without a session: exact, or by prefix if
// they end with "/". /agent/v1 is served by the router before this
// middleware. /ssh-config authenticates with a personal token, /mcp with
// an API key. /login/forgot and /login/reset/ (forgotten password) never
// open a session.
var cheminsPublics = []string{"/static/", "/health", "/login", "/login/passkey", "/login/passkey/options", "/login/forgot", "/login/reset/",
	"/setup", "/api/v1/pairing", "/invite/", "/ssh-config", "/mcp"}

// cheminsDeuxFA and cheminsInscription are the only paths allowed to a
// session that is waiting for its second factor, or that must register one.
var (
	cheminsDeuxFA      = []string{"/login/verify", "/login/verify/", "/logout"}
	cheminsInscription = []string{"/account/security", "/profile/security", "/profile/security/", "/logout"}
)

func dans(chemin string, liste []string) bool {
	for _, p := range liste {
		if chemin == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(chemin, p)) {
			return true
		}
	}
	return false
}

func estPublic(chemin string) bool { return dans(chemin, cheminsPublics) }

// States of a web session.
const (
	etatDeuxFA      = "deuxfa"      // password given, second factor expected
	etatInscription = "inscription" // no factor: forced registration
	etatOK          = "ok"
)

// horloge gives the time for elevations and second factors; replaceable
// by the tests.
var horloge = time.Now

// session is the request's web session; cree, its opening (Unix s).
type session struct {
	hash, etat, facteur string
	cree                int64
}

// toucher writes now as the last activity of the session hash.
func toucher(ctx context.Context, d *app.Deps, hash string, now time.Time) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE sessions_web SET last_seen_at = ? WHERE jeton_hash = ?`, now.Unix(), hash)
	return err
}

// garderActive counts the session hash as active, once per
// pasActiviteWS, until the returned function is called: an open
// WebSocket (terminal, screen) is activity without any request. At each
// tick, a session that has ended meanwhile (12 hours, password reset,
// account disabled) calls fermer.
func garderActive(d *app.Deps, hash string, fermer func()) (arreter func()) {
	fin, pas := make(chan struct{}), pasActiviteWS
	go func() {
		t := time.NewTicker(pas)
		defer t.Stop()
		for {
			select {
			case <-fin:
				return
			case <-t.C:
				if err := toucher(context.Background(), d, hash, horloge()); err != nil {
					log.Printf("auth: session activity: %v", err)
				}
				if ouverte, err := sessionEnCours(context.Background(), d, hash); err != nil {
					log.Printf("auth: session activity: %v", err)
				} else if !ouverte {
					fermer()
				}
			}
		}
	}()
	return func() { close(fin) }
}

// sessionEnCours says whether the session hash has not ended.
func sessionEnCours(ctx context.Context, d *app.Deps, hash string) (bool, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions_web WHERE jeton_hash = ? AND expire_le > ?`, hash, time.Now().Unix()).Scan(&n)
	return n > 0, err
}

// wsOuverts holds the cancel functions of the open WebSockets, by session
// hash: closing a session ends them at once.
var wsOuverts = struct {
	sync.Mutex
	m map[string]map[*context.CancelFunc]struct{}
}{m: map[string]map[*context.CancelFunc]struct{}{}}

// suivreWS records annuler for the session hash until the returned
// function is called.
func suivreWS(hash string, annuler context.CancelFunc) (retirer func()) {
	cle := &annuler
	wsOuverts.Lock()
	if wsOuverts.m[hash] == nil {
		wsOuverts.m[hash] = map[*context.CancelFunc]struct{}{}
	}
	wsOuverts.m[hash][cle] = struct{}{}
	wsOuverts.Unlock()
	return func() {
		wsOuverts.Lock()
		delete(wsOuverts.m[hash], cle)
		if len(wsOuverts.m[hash]) == 0 {
			delete(wsOuverts.m, hash)
		}
		wsOuverts.Unlock()
	}
}

// fermerWS ends the open WebSockets of the session hash.
func fermerWS(hash string) {
	wsOuverts.Lock()
	var l []context.CancelFunc
	for a := range wsOuverts.m[hash] {
		l = append(l, *a)
	}
	wsOuverts.Unlock()
	for _, annuler := range l {
		annuler()
	}
}

// fermerWSFinies ends the open WebSockets of the sessions that have ended.
func fermerWSFinies(ctx context.Context, d *app.Deps) {
	wsOuverts.Lock()
	hashes := make([]string, 0, len(wsOuverts.m))
	for h := range wsOuverts.m {
		hashes = append(hashes, h)
	}
	wsOuverts.Unlock()
	for _, h := range hashes {
		ouverte, err := sessionEnCours(ctx, d, h)
		if err != nil {
			log.Printf("auth: session WebSockets: %v", err)
			continue
		}
		if !ouverte {
			fermerWS(h)
		}
	}
}

// CloseEndedWebSockets ends at once the open WebSockets of the sessions
// that have ended, for the packages that end sessions themselves
// (password change or reset); otherwise they last until their next tick
// of activity.
func CloseEndedWebSockets(ctx context.Context, d *app.Deps) { fermerWSFinies(ctx, d) }

// passkeyRecente says whether s was opened with a passkey less than duree
// ago: that sign-in is worth a revalidation, the rest of its 12 hours is
// not (a session left open on a computer).
func (s *session) passkeyRecente(duree time.Duration) bool {
	return s != nil && s.etat == etatOK && s.facteur == "passkey" && horloge().Unix() < s.cree+int64(duree/time.Second)
}

type cleSession struct{}

// sessionDe returns the session set by Middleware, or nil.
func sessionDe(ctx context.Context) *session {
	s, _ := ctx.Value(cleSession{}).(*session)
	return s
}

// SessionHash returns the hash of the request's session token, "" outside
// a web session.
func SessionHash(ctx context.Context) string {
	if s := sessionDe(ctx); s != nil {
		return s.hash
	}
	return ""
}

// attendJSON says whether the request expects something other than a
// page: WebSocket, API or fetch in JSON.
func attendJSON(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") ||
		strings.Contains(r.Header.Get("Accept"), "application/json") ||
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

// Middleware refuses requests from another origin, places the session's
// user and their language in the context (the browser's for an anonymous
// user) and sends anonymous users to /login, or to /setup as long as no
// user exists. A session waiting for its second factor only reaches
// /login/verify, a session without a factor only /profile/security, an
// admin whose installation is not finished only the current wizard step;
// elsewhere, a page is redirected, a WebSocket or a JSON request gets 401.
// A client account only reaches its allow-list (client.go), 404 elsewhere.
func Middleware(d *app.Deps, suivant http.Handler) http.Handler {
	origine := http.NewCrossOriginProtection()
	origine.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.origin"))
	}))
	return origine.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(i18n.AvecLangue(r.Context(), i18n.Negocier(r.Header.Get("Accept-Language"))))
		if estPublic(r.URL.Path) {
			suivant.ServeHTTP(w, r)
			return
		}
		u, s, langue, err := utilisateurSession(r, d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if u == nil {
			cible := "/login"
			if n, err := nombreUtilisateurs(r.Context(), d); err == nil && n == 0 {
				cible = "/setup"
			}
			http.Redirect(w, r, cible, http.StatusSeeOther)
			return
		}
		ctx := i18n.AvecLangue(app.AvecUtilisateur(r.Context(), u), langue)
		ctx = context.WithValue(ctx, cleSession{}, s)
		cible := cibleIncomplete(s.etat, r.URL.Path)
		if cible == "" && s.etat == etatOK {
			if cible, err = cibleInstallation(ctx, d, u, r.URL.Path); err != nil {
				erreurInterne(w, r, err)
				return
			}
		}
		if cible != "" {
			if attendJSON(r) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(`{"session":"incomplete"}`))
				return
			}
			http.Redirect(w, r, cible, http.StatusSeeOther)
			return
		}
		// A client account: default deny, outside its allow-list. A session
		// still awaiting its second factor or its enrolment is already held
		// to cheminsDeuxFA or cheminsInscription above.
		if s.etat == etatOK && !gardeClient(w, r.WithContext(ctx), u) {
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			// The WebSocket lives as long as its session: closing the
			// session cancels the context its handler reads from.
			var annuler context.CancelFunc
			ctx, annuler = context.WithCancel(ctx)
			defer annuler()
			defer suivreWS(s.hash, annuler)()
			defer garderActive(d, s.hash, annuler)()
		}
		suivant.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// cibleIncomplete returns the page to which to send a session in state
// etat that requests chemin, or "" if the path is allowed to it.
func cibleIncomplete(etat, chemin string) string {
	switch {
	case etat == etatOK:
		return ""
	case etat == etatDeuxFA && !dans(chemin, cheminsDeuxFA):
		return "/login/verify"
	case etat == etatInscription && !dans(chemin, cheminsInscription):
		return "/account/security"
	case etat != etatDeuxFA && etat != etatInscription:
		return "/login"
	}
	return ""
}

// utilisateurSession returns the active user of the cookie's session, the
// session and its language, or nil.
func utilisateurSession(r *http.Request, d *app.Deps) (*app.Utilisateur, *session, string, error) {
	c, err := r.Cookie(nomCookie)
	if err != nil || c.Value == "" {
		return nil, nil, "", nil
	}
	ctx := r.Context()
	s := &session{hash: store.HashJeton(c.Value)}
	var id int64
	var facteur sql.NullString
	var vu sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT utilisateur_id, etat, facteur, cree_le, last_seen_at FROM sessions_web WHERE jeton_hash = ? AND expire_le > ?`,
		s.hash, time.Now().Unix()).Scan(&id, &s.etat, &facteur, &s.cree, &vu)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	s.facteur = facteur.String
	// Idle for two hours: the session ends here. A session without a
	// last activity (opened before it was kept) starts counting now.
	maintenant := horloge()
	if vu.Valid && maintenant.Sub(time.Unix(vu.Int64, 0)) > dureeInactivite {
		if _, err := d.DB.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ?`, time.Now().Unix(), s.hash); err != nil {
			return nil, nil, "", err
		}
		return nil, nil, "", nil
	}
	if !vu.Valid || maintenant.Sub(time.Unix(vu.Int64, 0)) >= pasActivite {
		if err := toucher(ctx, d, s.hash, maintenant); err != nil {
			return nil, nil, "", err
		}
	}
	u, langue, err := UtilisateurActif(ctx, d, id)
	if u == nil || err != nil {
		return nil, nil, "", err
	}
	return u, s, langue, nil
}

// UtilisateurActif loads account id as the middleware sees it: rights of
// its group and, if it is neither admin nor "all sites", its visible
// sites; also returns its language. Unknown or disabled account: nil,
// without error. The web session and the API keys use it, so that an
// account has the same rights and the same sites everywhere.
func UtilisateurActif(ctx context.Context, d *app.Deps, id int64) (*app.Utilisateur, string, error) {
	u := &app.Utilisateur{}
	var langue string
	err := d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom, u.email, u.role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = u.id), u.tous_sites, u.langue, u.client
		FROM utilisateurs u WHERE u.id = ? AND u.actif = 1`, id).Scan(&u.ID, &u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &langue, &u.Client)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	requete := `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`
	switch {
	case u.Client:
		// A client: its granted sites only, nothing of a technician.
		u.Role, u.Droits, u.TousSites = app.RoleClient, app.Droits{}, false
		requete = `SELECT DISTINCT site_id FROM client_sites_current WHERE user_id = ? ORDER BY site_id`
	case u.TousSites || u.EstAdmin():
		return u, langue, nil
	}
	rows, err := d.DB.QueryContext(ctx, requete, u.ID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var site int64
		if err := rows.Scan(&site); err != nil {
			return nil, "", err
		}
		if u.Client {
			u.ClientSites = append(u.ClientSites, site)
		} else {
			u.Sites = append(u.Sites, site)
		}
	}
	return u, langue, rows.Err()
}

// ouvrirSession creates a web session after the password: it waits for
// the second factor if the account has one, and must register one
// otherwise.
func ouvrirSession(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64) error {
	a, err := deuxfa.AuMoinsUn(r.Context(), d, utilisateurID)
	if err != nil {
		return err
	}
	etat := etatInscription
	if a {
		etat = etatDeuxFA
	}
	_, err = ouvrirSessionEtat(w, r, d, utilisateurID, etat, "")
	return err
}

// OuvrirSessionInscription opens for the user a session that must
// register a second factor before any other page (invitation).
func OuvrirSessionInscription(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64) error {
	_, err := ouvrirSessionEtat(w, r, d, utilisateurID, etatInscription, "")
	return err
}

// changerEtat moves the request's session to state etat, with the factor
// that opened it ("" if none). An incomplete session that becomes
// complete receives a new token and the old one expires, against session
// fixation.
func changerEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, etat, facteur string) error {
	s := sessionDe(r.Context())
	if s == nil {
		return errors.New("auth: pas de session")
	}
	if etat != etatOK || s.etat == etatOK {
		_, err := d.DB.ExecContext(r.Context(), `UPDATE sessions_web SET etat = ?, facteur = ? WHERE jeton_hash = ?`, etat, nulSiVide(facteur), s.hash)
		return err
	}
	u := app.UtilisateurDe(r.Context())
	if u == nil {
		return errors.New("auth: pas d'utilisateur")
	}
	hash, err := ouvrirSessionEtat(w, r, d, u.ID, etat, facteur)
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(r.Context(), `UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ?`, time.Now().Unix(), s.hash); err != nil {
		return err
	}
	s.hash, s.etat, s.facteur, s.cree = hash, etat, facteur, time.Now().Unix()
	return nil
}

func nulSiVide(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ouvrirSessionEtat creates a web session in state etat for the user,
// sets the cookie and returns the token's fingerprint.
func ouvrirSessionEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64, etat, facteur string) (string, error) {
	b := make([]byte, tailleJeton)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	hash := store.HashJeton(jeton)
	maintenant := time.Now()
	if _, err := d.DB.ExecContext(r.Context(),
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur, client_address, user_agent, last_seen_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hash, utilisateurID, maintenant.Unix(), maintenant.Add(dureeSession).Unix(), etat, nulSiVide(facteur),
		app.AdresseClient(r, d.Cfg.ProxiesFiables), userAgentBorne(r.UserAgent()), horloge().Unix()); err != nil {
		return "", err
	}
	if _, err := d.DB.ExecContext(r.Context(), `UPDATE utilisateurs SET derniere_connexion = ? WHERE id = ?`,
		maintenant.Unix(), utilisateurID); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     nomCookie,
		Value:    jeton,
		Path:     "/",
		MaxAge:   int(dureeSession / time.Second),
		HttpOnly: true,
		Secure:   d.Cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
	return hash, nil
}

// fermerSession expires the cookie's session and clears the cookie.
func fermerSession(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if c, err := r.Cookie(nomCookie); err == nil && c.Value != "" {
		if _, err := d.DB.ExecContext(r.Context(), `UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ? AND expire_le > ?`,
			time.Now().Unix(), store.HashJeton(c.Value), time.Now().Unix()); err != nil {
			log.Printf("auth: fin de session : %v", err)
		}
		fermerWS(store.HashJeton(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     nomCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   d.Cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
	})
}

func nombreUtilisateurs(ctx context.Context, d *app.Deps) (int, error) {
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM utilisateurs`).Scan(&n)
	return n, err
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("auth: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
