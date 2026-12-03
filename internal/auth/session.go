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
// finissent par « / ». /agent/v1 est authentifié par le jeton d'agent.
var cheminsPublics = []string{"/static/", "/health", "/login", "/setup", "/api/v1/pairing", "/agent/v1"}

func estPublic(chemin string) bool {
	for _, p := range cheminsPublics {
		if chemin == p || (strings.HasSuffix(p, "/") && strings.HasPrefix(chemin, p)) {
			return true
		}
	}
	return false
}

// Middleware refuse les requêtes d'une autre origine, place l'utilisateur
// de la session et sa langue dans le contexte (celle du navigateur pour un
// anonyme) et renvoie les anonymes vers /login, ou vers /setup tant
// qu'aucun utilisateur n'existe.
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
		u, langue, err := utilisateurSession(r, d)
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
		suivant.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// utilisateurSession rend l'utilisateur actif de la session du cookie et
// sa langue, ou nil.
func utilisateurSession(r *http.Request, d *app.Deps) (*app.Utilisateur, string, error) {
	c, err := r.Cookie(nomCookie)
	if err != nil || c.Value == "" {
		return nil, "", nil
	}
	ctx := r.Context()
	u := &app.Utilisateur{}
	var langue string
	err = d.DB.QueryRowContext(ctx, `SELECT u.id, u.nom, u.email, u.role, u.tous_sites, u.langue
		FROM sessions_web s JOIN utilisateurs u ON u.id = s.utilisateur_id
		WHERE s.jeton_hash = ? AND s.expire_le > ? AND u.actif = 1`,
		store.HashJeton(c.Value), time.Now().Unix()).Scan(&u.ID, &u.Nom, &u.Email, &u.Role, &u.TousSites, &langue)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", nil
		}
		return nil, "", err
	}
	if u.TousSites || u.EstAdmin() {
		return u, langue, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT site_id FROM utilisateur_sites WHERE utilisateur_id = ? ORDER BY site_id`, u.ID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, "", err
		}
		u.Sites = append(u.Sites, s)
	}
	return u, langue, rows.Err()
}

// ouvrirSession crée une session web pour l'utilisateur et pose le cookie.
func ouvrirSession(w http.ResponseWriter, r *http.Request, d *app.Deps, utilisateurID int64) error {
	b := make([]byte, tailleJeton)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	jeton := base64.RawURLEncoding.EncodeToString(b)
	maintenant := time.Now()
	if _, err := d.DB.ExecContext(r.Context(),
		`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton(jeton), utilisateurID, maintenant.Unix(), maintenant.Add(dureeSession).Unix()); err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(r.Context(), `UPDATE utilisateurs SET derniere_connexion = ? WHERE id = ?`,
		maintenant.Unix(), utilisateurID); err != nil {
		return err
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
	return nil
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
