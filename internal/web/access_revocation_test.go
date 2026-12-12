package web

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/clesssh"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

// giveAccess gives account id an SSH key, an API key and an SSH config
// token, all current; returns the SSH key's row and fingerprint.
func giveAccess(t *testing.T, d *app.Deps, id int64) (int64, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	fp := ssh.FingerprintSHA256(k)
	n := strconv.FormatInt(id, 10)
	res, err := d.DB.Exec(`INSERT INTO cles_ssh (utilisateur_id, nom, type, cle, empreinte, ajoutee_le) VALUES (?, 'laptop', 'ed25519', ?, ?, 1)`,
		id, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), fp)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := res.LastInsertId()
	for _, q := range []string{
		`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'ai', 'api-` + n + `', 1)`,
		`INSERT INTO jetons_config_ssh (utilisateur_id, hash, cree_le) VALUES (?, 'cfg-` + n + `', 1)`,
	} {
		if _, err := d.DB.Exec(q, id); err != nil {
			t.Fatal(q, err)
		}
	}
	return row, fp
}

// assertRevoked checks that account id has no usable SSH key, API key or
// SSH config token left, the rows kept and the SSH keys marked revoked;
// and that box boitier no longer receives its keys.
func assertRevoked(t *testing.T, d *app.Deps, id, boitier int64) {
	t.Helper()
	for _, c := range []struct{ what, q string }{
		{"usable SSH key", `SELECT COUNT(*) FROM cles_ssh WHERE utilisateur_id = ? AND retiree_le IS NULL`},
		{"SSH key not marked revoked", `SELECT COUNT(*) FROM cles_ssh WHERE utilisateur_id = ? AND revoquee_le IS NULL`},
		{"usable API key", `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ? AND revoque_le IS NULL`},
		{"usable SSH config token", `SELECT COUNT(*) FROM jetons_config_ssh WHERE utilisateur_id = ? AND revoque_le IS NULL`},
	} {
		var n int
		if err := d.DB.QueryRow(c.q, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("account %d: %d %s", id, n, c.what)
		}
	}
	var n int
	d.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM cles_ssh WHERE utilisateur_id = ?1) + (SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = ?1)
		+ (SELECT COUNT(*) FROM jetons_config_ssh WHERE utilisateur_id = ?1)`, id).Scan(&n)
	if n != 3 {
		t.Errorf("account %d: %d rows left, 3 expected", id, n)
	}
	cles, err := clesssh.Liste(context.Background(), d, boitier)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cles {
		if c.UtilisateurID == id {
			t.Errorf("account %d: key still sent to the box", id)
		}
	}
}

// A password reset by link revokes the account's SSH keys, API keys and
// SSH config token.
func TestPasswordResetRevokesAccess(t *testing.T) {
	d, _, envoyer, ask := resetHub(t)
	giveAccess(t, d, 1)
	ask("admin@example.test", "192.0.2.1")
	lien := resetLink(t, d, "admin@example.test")
	w := envoyer("POST", lien, url.Values{"mot_de_passe": {"a new password, long"}, "confirmation": {"a new password, long"}}, 0)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("reset: %d", w.Code)
	}
	assertRevoked(t, d, 1, 1)
}

// A second factor reset revokes them as well.
func TestTwoFactorResetRevokesAccess(t *testing.T) {
	d, _ := clientHub(t)
	giveAccess(t, d, 2)
	if err := auth.ReinitialiserDeuxFAParID(context.Background(), d, 2, &app.Utilisateur{ID: 1, Nom: "Admin", Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	assertRevoked(t, d, 2, 1)
}

// Disabling revokes them too, and reactivating does not bring them back:
// the profile shows the SSH key revoked, without a remove button.
func TestDisableRevokesAccess(t *testing.T) {
	d, envoyer := clientHub(t)
	row, _ := giveAccess(t, d, 2)
	if w := envoyer("POST", "/users/2/disable", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatalf("disable: %d", w.Code)
	}
	if w := envoyer("POST", "/users/2/enable", url.Values{}, 1); w.Code != http.StatusOK {
		t.Fatalf("enable: %d", w.Code)
	}
	assertRevoked(t, d, 2, 1)
	if _, err := d.DB.Exec(`UPDATE sessions_web SET expire_le = ? WHERE jeton_hash = ?`,
		time.Now().Add(time.Hour).Unix(), store.HashJeton("jeton-2")); err != nil {
		t.Fatal(err)
	}
	var langue string
	d.DB.QueryRow(`SELECT langue FROM utilisateurs WHERE id = 2`).Scan(&langue)
	c := envoyer("GET", "/account/field", nil, 2).Body.String()
	if !strings.Contains(c, "laptop") || !strings.Contains(c, i18n.T(langue, "profile.keys.revoked")) {
		t.Errorf("revoked key not shown as revoked: %s", c)
	}
	if strings.Contains(c, "/profile/keys/"+strconv.FormatInt(row, 10)+"/remove") {
		t.Error("remove offered on a revoked key")
	}
}
