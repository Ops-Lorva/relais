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
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// dureeElevation est la validité d'un jeton d'élévation.
const dureeElevation = 15 * time.Minute

// enteteElevation porte le jeton d'élévation d'un fetch ; un formulaire
// le passe dans le champ « elevation », un WebSocket dans son
// sous-protocole (ProtocoleElevation). Jamais dans l'adresse : elle finit
// dans les journaux, l'historique et l'en-tête Referer.
const enteteElevation = "X-Relais-Elevation"

// ProtocoleElevation préfixe le jeton offert en sous-protocole WebSocket
// (Sec-WebSocket-Protocol), à côté de ProtocoleRelais, seul retenu.
const ProtocoleElevation = "relais.elevation."

// ProtocoleRelais est le sous-protocole que le hub accepte d'un
// WebSocket qui offre son jeton d'élévation.
const ProtocoleRelais = "relais"

// ExigerElevation réserve h aux sessions revalidées depuis moins de
// 15 min : une session ouverte par passkey passe toujours ; sinon il faut
// un jeton d'élévation de cette session, non expiré, en en-tête
// X-Relais-Elevation, champ « elevation » ou sous-protocole WebSocket ;
// un jeton dans l'adresse est ignoré. À défaut : 403
// {"elevation":"requise"} en JSON, ou une page de revalidation.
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

// ElevationSiJeton passe par ExigerElevation une requête qui présente un
// jeton en en-tête ; sans, la requête va telle quelle à h (un envoi
// multipart porte son jeton dans son premier champ : ElevationDuChamp),
// qui exige l'élévation (Eleve, RefuserSansElevation) s'il touche un
// contenu sensible.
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

// RefuserSansElevation répond comme ExigerElevation à une requête sans
// jeton : 403 {"elevation":"requise"} en JSON, ou la page de revalidation.
func RefuserSansElevation(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	refuserElevation(w, r, d)
}

// cleEleve marque le contexte d'une requête passée par ExigerElevation.
type cleEleve struct{}

// MarquerEleve rend ctx marqué « sous élévation ». Réservé à
// ExigerElevation (et aux tests) : un contexte ne se marque qu'après une
// revalidation.
func MarquerEleve(ctx context.Context) context.Context {
	return context.WithValue(ctx, cleEleve{}, true)
}

// Eleve dit si ctx est celui d'une requête passée par ExigerElevation :
// les contrôles au plus près d'une action sensible (préparer un fichier
// sensible sur un boîtier…) s'y fient, quel que soit le chemin suivi.
func Eleve(ctx context.Context) bool {
	v, _ := ctx.Value(cleEleve{}).(bool)
	return v
}

// jetonElevation lit le jeton présenté par la requête, sans lire un corps
// multipart.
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

// websocketProtocoles rend les sous-protocoles offerts par la requête.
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

// ElevationDuChamp rend r marqué « sous élévation » si jeton, lu dans le
// premier champ d'un envoi multipart, est un jeton valide de la session ;
// ok est faux sinon.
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

// jetonValide dit si la session de r est ouverte par passkey ou si jeton
// est un jeton d'élévation non expiré de cette session.
func jetonValide(r *http.Request, d *app.Deps, jeton string) (bool, error) {
	s := sessionDe(r.Context())
	if s == nil || s.etat != etatOK {
		return false, nil
	}
	if s.facteur == "passkey" {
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

// pageElevation rend la boîte de revalidation : en 403 si requise (page
// atteinte sans jeton), sinon en 200 pour elevation.js.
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

// verification est la donnée de verification.html.
type verification struct {
	Elevation bool // revalidation (sinon second facteur de connexion)
	Requise   bool // page atteinte sans jeton : elevation.js l'ouvre seule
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

// etatElevation sert GET /auth/elevate/state, hors limiteur :
// {"libre": true} quand la session passe sans jeton (ouverte par
// passkey). elevation.js s'y fie avant d'ouvrir la boîte de revalidation,
// sans poster /auth/elevate ni entamer le quota de saisie du code.
func etatElevation(w http.ResponseWriter, r *http.Request) {
	s := sessionDe(r.Context())
	repondreJSON(w, http.StatusOK, map[string]bool{"libre": s != nil && s.etat == etatOK && s.facteur == "passkey"})
}

// elever sert POST /auth/elevate : sans code, un jeton pour une session
// ouverte par passkey, hors limiteur ; sinon contre un code TOTP, essais
// limités.
func (c *controle) elever(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	if s.facteur != "passkey" {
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
		ok, err := deuxfa.VerifierTOTP(ctx, c.d, u.ID, code, horloge())
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if !ok {
			c.echec(r, u)
			repondreJSON(w, http.StatusForbidden, map[string]string{"elevation": "refusee"})
			return
		}
		c.echecs.reussite(u.ID)
	}
	c.emettreElevation(w, r)
}

// eleverPasskey sert POST /auth/elevate/passkey.
func (c *controle) eleverPasskey(w http.ResponseWriter, r *http.Request) {
	if c.verifierPasskey(w, r, "elevation") {
		c.emettreElevation(w, r)
	}
}

// emettreElevation crée un jeton d'élévation lié à la session et le rend
// en JSON : {"jeton": …, "expire": <s Unix>}.
func (c *controle) emettreElevation(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, tailleJeton)
	if _, err := rand.Read(b); err != nil {
		erreurInterne(w, r, err)
		return
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	maintenant := horloge()
	expire := maintenant.Add(dureeElevation).Unix()
	if _, err := c.d.DB.ExecContext(r.Context(), `INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), sessionDe(r.Context()).hash, maintenant.Unix(), expire); err != nil {
		erreurInterne(w, r, err)
		return
	}
	repondreJSON(w, http.StatusOK, map[string]any{"jeton": jeton, "expire": expire})
}
