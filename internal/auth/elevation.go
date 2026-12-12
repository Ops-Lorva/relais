package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/deuxfa"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// dureeElevation is the validity of an elevation token.
const dureeElevation = 15 * time.Minute

// enteteElevation carries the elevation token of a fetch; a form passes
// it in the "elevation" field, a WebSocket in its subprotocol
// (ProtocoleElevation). Never in the address: it ends up in the logs,
// the history and the Referer header.
const enteteElevation = "X-Relais-Elevation"

// ProtocoleElevation prefixes the token offered as a WebSocket
// subprotocol (Sec-WebSocket-Protocol), next to ProtocoleRelais, the only
// one selected.
const ProtocoleElevation = "relais.elevation."

// ProtocoleRelais is the subprotocol that the hub accepts from a
// WebSocket that offers its elevation token.
const ProtocoleRelais = "relais"

// ExigerElevation restricts h to sessions revalidated less than 15 min
// ago: a session opened with a passkey passes for its first 15 min;
// otherwise an
// unexpired elevation token of this session is required, in the
// X-Relais-Elevation header, the "elevation" field or the WebSocket
// subprotocol; a token in the address is ignored. Failing that: 403
// {"elevation":"requise"} in JSON, or a revalidation page.
func ExigerElevation(d *app.Deps, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ok, err := elevationValide(r, d)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if !ok {
			refuserElevation(w, r, d)
			return
		}
		h(w, r.WithContext(MarquerEleve(r.Context())))
	}
}

// ElevationSiJeton passes through ExigerElevation a request that presents
// a token in a header; without one, the request goes as is to h (a
// multipart upload carries its token in its first field:
// ElevationDuChamp), which requires elevation (Eleve,
// RefuserSansElevation) if it touches sensitive content.
func ElevationSiJeton(d *app.Deps, h http.HandlerFunc) http.HandlerFunc {
	eleve := ExigerElevation(d, h)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(enteteElevation) != "" {
			eleve(w, r)
			return
		}
		h(w, r)
	}
}

// RefuserSansElevation responds like ExigerElevation to a request without
// a token: 403 {"elevation":"requise"} in JSON, or the revalidation page.
func RefuserSansElevation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	refuserElevation(w, r, d)
}

// cleEleve marks the context of a request that went through ExigerElevation.
type cleEleve struct{}

// MarquerEleve returns ctx marked "under elevation". Reserved for
// ExigerElevation (and the tests): a context is only marked after a
// revalidation.
func MarquerEleve(ctx context.Context) context.Context {
	return context.WithValue(ctx, cleEleve{}, true)
}

// Eleve says whether ctx is that of a request that went through
// ExigerElevation: the checks closest to a sensitive action (preparing a
// sensitive file on a box…) rely on it, whatever path was taken.
func Eleve(ctx context.Context) bool {
	v, _ := ctx.Value(cleEleve{}).(bool)
	return v
}

// jetonElevation reads the token presented by the request, without
// reading a multipart body.
func jetonElevation(r *http.Request) string {
	if j := r.Header.Get(enteteElevation); j != "" {
		return j
	}
	for _, p := range websocketProtocoles(r) {
		if j, ok := strings.CutPrefix(p, ProtocoleElevation); ok && j != "" {
			return j
		}
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		return r.PostFormValue("elevation")
	}
	return ""
}

// websocketProtocoles returns the subprotocols offered by the request.
func websocketProtocoles(r *http.Request) []string {
	var l []string
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				l = append(l, p)
			}
		}
	}
	return l
}

// ElevationDuChamp returns r marked "under elevation" if jeton, read from
// the first field of a multipart upload, is a valid token of the session;
// ok is false otherwise.
func ElevationDuChamp(r *http.Request, d *app.Deps, jeton string) (*http.Request, bool, error) {
	ok, err := jetonValide(r, d, jeton)
	if err != nil || !ok {
		return r, false, err
	}
	return r.WithContext(MarquerEleve(r.Context())), true, nil
}

func elevationValide(r *http.Request, d *app.Deps) (bool, error) {
	return jetonValide(r, d, jetonElevation(r))
}

// jetonValide says whether r's session was opened with a passkey less
// than 15 min ago or whether jeton is an unexpired elevation token of this
// session.
func jetonValide(r *http.Request, d *app.Deps, jeton string) (bool, error) {
	s := sessionDe(r.Context())
	if s == nil || s.etat != etatOK {
		return false, nil
	}
	if s.passkeyRecente() {
		return true, nil
	}
	if jeton == "" {
		return false, nil
	}
	var n int
	err := d.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM elevations WHERE jeton_hash = ? AND session_hash = ? AND expire_le > ?`,
		store.HashJeton(jeton), s.hash, horloge().Unix()).Scan(&n)
	return n > 0, err
}

func refuserElevation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if attendJSON(r) || !strings.Contains(r.Header.Get("Accept"), "text/html") {
		repondreJSON(w, http.StatusForbidden, map[string]string{"elevation": "requise"})
		return
	}
	pageElevation(w, r, d, true)
}

// pageElevation returns the revalidation box: as 403 if required (page
// reached without a token), otherwise as 200 for elevation.js.
func pageElevation(w http.ResponseWriter, r *http.Request, d *app.Deps, requise bool) {
	u := app.UtilisateurDe(r.Context())
	f, err := deuxfa.Lister(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	code := http.StatusOK
	if requise {
		code = http.StatusForbidden
	}
	ui.Afficher(w, r, gabarits, "verification", ui.Page{Titre: i18n.TC(r.Context(), "verify.elevation.title"), Nu: true, Code: code,
		Donnees: verification{Elevation: true, Requise: requise, TOTP: len(f.TOTP) > 0, Passkey: len(f.Passkeys) > 0 && webAuthnActif(d)}})
}

// verification is the data of verification.html.
type verification struct {
	Elevation bool // revalidation (otherwise login second factor)
	Requise   bool // page reached without a token: elevation.js opens it by itself
	TOTP      bool
	Passkey   bool
}

func repondreJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("auth: réponse JSON : %v", err)
	}
}

func (c *controle) monterElevation(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/elevate", func(w http.ResponseWriter, r *http.Request) { pageElevation(w, r, c.d, false) })
	mux.HandleFunc("GET /auth/elevate/state", etatElevation)
	mux.HandleFunc("POST /auth/elevate", c.elever)
	mux.HandleFunc("POST /auth/elevate/passkey/options", c.lim.limiter(c.optionsPasskey("elevation")))
	mux.HandleFunc("POST /auth/elevate/passkey", c.lim.limiter(c.eleverPasskey))
}

// etatElevation serves GET /auth/elevate/state, outside the limiter:
// {"libre": true} when the session passes without a token (opened with a
// passkey less than 15 min ago). elevation.js relies on it before opening the revalidation
// box, without posting /auth/elevate or eating into the code-entry quota.
func etatElevation(w http.ResponseWriter, r *http.Request) {
	s := sessionDe(r.Context())
	repondreJSON(w, http.StatusOK, map[string]bool{"libre": s.passkeyRecente()})
}

// elever serves POST /auth/elevate: without a code, a token for a session
// opened with a passkey less than 15 min ago, outside the limiter; otherwise in exchange for a
// TOTP code, attempts limited.
func (c *controle) elever(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	if !s.passkeyRecente() {
		if !c.lim.permettre(app.CleLimite(app.AdresseClient(r, c.lim.fiables)), time.Now()) {
			ui.Erreur(w, r, http.StatusTooManyRequests, i18n.TC(ctx, "auth.error.too_many"))
			return
		}
		if c.echecs.bloque(u.ID, horloge()) {
			repondreJSON(w, http.StatusTooManyRequests, map[string]string{"elevation": "bloquee"})
			return
		}
		code := r.PostFormValue("code")
		if code == "" {
			repondreJSON(w, http.StatusForbidden, map[string]string{"elevation": "code"})
			return
		}
		rang, ok := c.echecs.reserver(u.ID, horloge())
		if !ok {
			repondreJSON(w, http.StatusTooManyRequests, map[string]string{"elevation": "bloquee"})
			return
		}
		ok, err := deuxfa.VerifierTOTP(ctx, c.d, u.ID, code, horloge())
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if !ok {
			c.echec(r, u, rang)
			repondreJSON(w, http.StatusForbidden, map[string]string{"elevation": "refusee"})
			return
		}
		// Other attempts may have locked the account during the check.
		if c.echecs.bloque(u.ID, horloge()) {
			repondreJSON(w, http.StatusTooManyRequests, map[string]string{"elevation": "bloquee"})
			return
		}
		c.echecs.reussite(u.ID)
		c.emettreElevation(w, r, 0)
		return
	}
	// Without a code, the token ends with the passkey's own 15 minutes.
	c.emettreElevation(w, r, s.cree+int64(dureeElevation/time.Second))
}

// eleverPasskey serves POST /auth/elevate/passkey.
func (c *controle) eleverPasskey(w http.ResponseWriter, r *http.Request) {
	if c.verifierPasskey(w, r, "elevation") {
		c.emettreElevation(w, r, 0)
	}
}

// emettreElevation creates an elevation token bound to the session and
// returns it as JSON: {"jeton": …, "expire": <Unix s>}; it expires after
// dureeElevation, or at jusqua (Unix s) if that comes first and is not 0.
func (c *controle) emettreElevation(w http.ResponseWriter, r *http.Request, jusqua int64) {
	b := make([]byte, tailleJeton)
	if _, err := rand.Read(b); err != nil {
		erreurInterne(w, r, err)
		return
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	maintenant := horloge()
	expire := maintenant.Add(dureeElevation).Unix()
	if jusqua != 0 && jusqua < expire {
		expire = jusqua
	}
	if _, err := c.d.DB.ExecContext(r.Context(), `INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), sessionDe(r.Context()).hash, maintenant.Unix(), expire); err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(r.Context())
	if err := journal.Ecrire(r.Context(), c.d.DB, &u.ID, u.Nom, nil, "journal.elevation", app.AdresseClient(r, c.d.Cfg.ProxiesFiables)); err != nil {
		log.Printf("auth: journal : %v", err)
	}
	repondreJSON(w, http.StatusOK, map[string]any{"jeton": jeton, "expire": expire})
}
