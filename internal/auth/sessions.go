package auth

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// sessionOuverte is an open web session of the account, as listed in
// Mon compte › Sécurité.
type sessionOuverte struct {
	ID         int64 // rowid: never the token's hash in a page
	CreeLe     int64
	VuLe       int64
	Adresse    string
	Navigateur string // resumeNavigateur of its user agent
	Courante   bool
	Incomplete bool // second factor not given yet
}

// sessionsOuvertes returns the account's sessions neither expired nor
// idle, the most recent first; courante is the hash of the request's.
func sessionsOuvertes(ctx context.Context, d *app.Deps, utilisateurID int64, courante string) ([]sessionOuverte, error) {
	maintenant := horloge()
	rows, err := d.DB.QueryContext(ctx, `SELECT rowid, jeton_hash, IFNULL(cree_le, 0), IFNULL(last_seen_at, 0), IFNULL(client_address, ''), IFNULL(user_agent, ''), etat
		FROM sessions_web WHERE utilisateur_id = ? AND expire_le > ? AND (last_seen_at IS NULL OR last_seen_at >= ?)
		ORDER BY IFNULL(last_seen_at, cree_le) DESC, rowid DESC`,
		utilisateurID, time.Now().Unix(), maintenant.Add(-dureeInactivite).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []sessionOuverte
	for rows.Next() {
		var s sessionOuverte
		var hash, ua, etat string
		if err := rows.Scan(&s.ID, &hash, &s.CreeLe, &s.VuLe, &s.Adresse, &ua, &etat); err != nil {
			return nil, err
		}
		s.Courante, s.Incomplete, s.Navigateur = hash == courante, etat != etatOK, resumeNavigateur(ua)
		l = append(l, s)
	}
	return l, rows.Err()
}

// fermerUneSession serves POST /profile/security/sessions/{id}/close: ends
// one session of the account (never another account's). The current one
// signs out.
func (c *controle) fermerUneSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var hash, adresse string
	err = c.d.DB.QueryRowContext(ctx, `SELECT jeton_hash, IFNULL(client_address, '') FROM sessions_web WHERE rowid = ? AND utilisateur_id = ? AND expire_le > ?`,
		id, u.ID, time.Now().Unix()).Scan(&hash, &adresse)
	if err != nil {
		// Unknown, expired or another account's: nothing to close.
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	}
	if _, err := c.d.DB.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ?`, time.Now().Unix(), hash); err != nil {
		erreurInterne(w, r, err)
		return
	}
	fermerWS(hash)
	if err := journal.Ecrire(ctx, c.d.DB, &u.ID, u.Nom, nil, "journal.session_closed", adresse); err != nil {
		log.Printf("auth: journal: %v", err)
	}
	if hash == s.hash {
		fermerSession(w, r, c.d)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}

// fermerAutresSessions serves POST /profile/security/sessions/close-others:
// ends every session of the account but the request's.
func (c *controle) fermerAutresSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, s := app.UtilisateurDe(ctx), sessionDe(ctx)
	maintenant := time.Now().Unix()
	res, err := c.d.DB.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ? WHERE utilisateur_id = ? AND jeton_hash <> ? AND expire_le > ?`,
		maintenant, u.ID, s.hash, maintenant)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	n, _ := res.RowsAffected()
	fermerWSFinies(ctx, c.d)
	if err := journal.Ecrire(ctx, c.d.DB, &u.ID, u.Nom, nil, "journal.sessions_closed_others", strconv.FormatInt(n, 10)); err != nil {
		log.Printf("auth: journal: %v", err)
	}
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}

// userAgentBorne returns the user agent fit to be kept: control
// characters removed, at most tailleUserAgent bytes, whole characters.
func userAgentBorne(ua string) string {
	ua = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, ua)
	if len(ua) <= tailleUserAgent {
		return ua
	}
	r := []rune(ua[:tailleUserAgent])
	return string(r[:len(r)-1])
}

// navigateurs and systemes: the markers of a user agent, the most
// specific first (Edge and Opera say Chrome, Chrome says Safari, iOS says
// Mac OS X).
var (
	navigateurs = [][2]string{{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"},
		{"CriOS/", "Chrome"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}}
	systemes = [][2]string{{"iPhone", "iOS"}, {"iPad", "iOS"}, {"Android", "Android"}, {"Windows", "Windows"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"}}
)

// resumeNavigateur summarises a user agent as "Firefox · Linux"; the
// first word, bounded, of an unknown one; "—" when empty.
func resumeNavigateur(ua string) string {
	trouver := func(l [][2]string) string {
		for _, m := range l {
			if strings.Contains(ua, m[0]) {
				return m[1]
			}
		}
		return ""
	}
	n, s := trouver(navigateurs), trouver(systemes)
	switch {
	case n != "" && s != "":
		return n + " · " + s
	case n != "" || s != "":
		return n + s
	}
	mot, _, _ := strings.Cut(strings.TrimSpace(ua), " ")
	if mot == "" {
		return "—"
	}
	if r := []rune(mot); len(r) > 40 {
		mot = string(r[:39]) + "…"
	}
	return mot
}
