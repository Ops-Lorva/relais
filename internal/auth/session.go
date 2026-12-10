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
)

// cheminsPublics sont servis sans session : exacts, ou par préfixe s'ils
// finissent par « / ». /agent/v1 est servi par le routeur avant ce
// middleware. /ssh-config s'authentifie par jeton personnel, /mcp par clé
// d'API.
var cheminsPublics = []string{"/static/", "/health", "/login", "/login/passkey", "/login/passkey/options", "/setup", "/api/v1/pairing", "/invite/", "/ssh-config", "/mcp"}

// cheminsDeuxFA et cheminsInscription sont les seuls chemins permis à une
// session qui attend son second facteur, ou qui doit en inscrire un.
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

// États d'une session web.
const (
	etatDeuxFA      = "deuxfa"      // mot de passe donné, second facteur attendu
	etatInscription = "inscription" // aucun facteur : inscription forcée
	etatOK          = "ok"
)

// horloge donne l'heure des élévations et des seconds facteurs ;
// remplaçable par les tests.
var horloge = time.Now

// session est la session web de la requête.
type session struct {
	hash, etat, facteur string
}

type cleSession struct{}

// sessionDe rend la session placée par Middleware, ou nil.
func sessionDe(ctx context.Context) *session {
	s, _ := ctx.Value(cleSession{}).(*session)
	return s
}

// attendJSON dit si la requête attend autre chose qu'une page : WebSocket,
// API ou fetch en JSON.
func attendJSON(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
		strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") ||
		strings.Contains(r.Header.Get("Accept"), "application/json") ||
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
}

// Middleware refuse les requêtes d'une autre origine, place l'utilisateur
// de la session et sa langue dans le contexte (celle du navigateur pour un
// anonyme) et renvoie les anonymes vers /login, ou vers /setup tant
// qu'aucun utilisateur n'existe. Une session qui attend son second facteur
// n'atteint que /login/verify, une session sans facteur que
// /profile/security, un admin dont l'installation n'est pas finie que
// l'étape courante de l'assistant ; ailleurs, une page est redirigée, un
// WebSocket ou une requête JSON reçoit 401.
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
		suivant.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// cibleIncomplete rend la page où renvoyer une session d'état etat qui
// demande chemin, ou "" si le chemin lui est permis.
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

// utilisateurSession rend l'utilisateur actif de la session du cookie, la
// session et sa langue, ou nil.
func utilisateurSession(r *http.Request, d *app.Deps) (*app.Utilisateur, *session, string, error) {
	c, err := r.Cookie(nomCookie)
	if err != nil || c.Value == "" {
		return nil, nil, "", nil
	}
	ctx := r.Context()
	s := &session{hash: store.HashJeton(c.Value)}
	var id int64
	var facteur sql.NullString
	err = d.DB.QueryRowContext(ctx, `SELECT utilisateur_id, etat, facteur FROM sessions_web WHERE jeton_hash = ? AND expire_le > ?`,
		s.hash, time.Now().Unix()).Scan(&id, &s.etat, &facteur)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	s.facteur = facteur.String
	u, langue, err := UtilisateurActif(ctx, d, id)
	if u == nil || err != nil {
		return nil, nil, "", err
	}
	return u, s, langue, nil
}

// UtilisateurActif charge le compte id tel que le voit le middleware :
// droits de son groupe et, s'il n'est ni admin ni « tous sites », ses
// sites visibles ; rend aussi sa langue. Compte inconnu ou désactivé :
// nil, sans erreur. La session web et les clés d'API s'en servent, pour
// qu'un compte ait partout les mêmes droits et les mêmes sites.
func UtilisateurActif(ctx context.Context, d *app.Deps, id int64) (*app.Utilisateur, string, error) {
	u := &app.Utilisateur{}
	var langue string
	err := d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom, u.email, u.role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = u.id), u.tous_sites, u.langue
		FROM utilisateurs u WHERE u.id = ? AND u.actif = 1`, id).Scan(&u.ID, &u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &langue)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if u.TousSites || u.EstAdmin() {
		return u, langue, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, u.ID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var site int64
		if err := rows.Scan(&site); err != nil {
			return nil, "", err
		}
		u.Sites = append(u.Sites, site)
	}
	return u, langue, rows.Err()
}

// ouvrirSession crée une session web après le mot de passe : elle attend
// le second facteur si le compte en a un, et doit en inscrire un sinon.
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

// OuvrirSessionInscription ouvre pour l'utilisateur une session qui doit
// inscrire un second facteur avant toute autre page (invitation).
func OuvrirSessionInscription(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64) error {
	_, err := ouvrirSessionEtat(w, r, d, utilisateurID, etatInscription, "")
	return err
}

// changerEtat fait passer la session de la requête à l'état etat, avec le
// facteur qui l'a ouverte ("" si aucun). Une session incomplète qui
// devient complète reçoit un nouveau jeton et l'ancien expire, contre la
// fixation de session.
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
	s.hash, s.etat, s.facteur = hash, etat, facteur
	return nil
}

func nulSiVide(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ouvrirSessionEtat crée une session web d'état etat pour l'utilisateur,
// pose le cookie et rend l'empreinte du jeton.
func ouvrirSessionEtat(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64, etat, facteur string) (string, error) {
	b := make([]byte, tailleJeton)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	hash := store.HashJeton(jeton)
	maintenant := time.Now()
	if _, err := d.DB.ExecContext(r.Context(),
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, ?, ?)`,
		hash, utilisateurID, maintenant.Unix(), maintenant.Add(dureeSession).Unix(), etat, nulSiVide(facteur)); err != nil {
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

// fermerSession fait expirer la session du cookie et efface le cookie.
func fermerSession(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if c, err := r.Cookie(nomCookie); err == nil && c.Value != "" {
		if _, err := d.DB.ExecContext(r.Context(), `UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ? AND expire_le > ?`,
			time.Now().Unix(), store.HashJeton(c.Value), time.Now().Unix()); err != nil {
			log.Printf("auth: fin de session : %v", err)
		}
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
