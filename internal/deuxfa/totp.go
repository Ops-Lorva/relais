package deuxfa

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
)

// TOTP parameters: SHA-1, 6 digits, 30 s step, what every authenticator
// app understands.
const (
	periodeTOTP  = 30
	chiffresTOTP = 6
	tailleSecret = 20
	fenetreTOTP  = 1 // steps accepted on either side of the current step
)

var base32SansBourrage = base32.StdEncoding.WithPadding(base32.NoPadding)

// pasTOTP returns the number of the 30 s step of instant t.
func pasTOTP(t time.Time) int64 { return t.Unix() / periodeTOTP }

// codeTOTP computes the step's 6-digit code (RFC 4226, RFC 6238).
func codeTOTP(secret []byte, pas int64) string {
	var compteur [8]byte
	binary.BigEndian.PutUint64(compteur[:], uint64(pas))
	m := hmac.New(sha1.New, secret)
	m.Write(compteur[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 0x0f
	n := binary.BigEndian.Uint32(h[o:o+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// emetteur is the name displayed by the authenticator app: the public
// URL's host, or "Relais".
func emetteur(cfg app.Config) string {
	if u, err := url.Parse(cfg.URLPublique); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "Relais"
}

// CommencerTOTP draws a 20-byte secret, keeps it sealed (unconfirmed
// registration) and returns the id, the secret in base32, the otpauth URI
// and its QR code as PNG.
func CommencerTOTP(ctx context.Context, d *app.Deps, u *app.Utilisateur, nom string) (id int64, secret, uri string, qrPNG []byte, err error) {
	brut := make([]byte, tailleSecret)
	if _, err := rand.Read(brut); err != nil {
		return 0, "", "", nil, err
	}
	scelle, err := d.Cles.Sceller(brut)
	if err != nil {
		return 0, "", "", nil, err
	}
	res, err := d.DB.ExecContext(ctx, `INSERT INTO totp (utilisateur_id, nom, secret, cree_le) VALUES (?, ?, ?, ?)`,
		u.ID, strings.TrimSpace(nom), scelle, time.Now().Unix())
	if err != nil {
		return 0, "", "", nil, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, "", "", nil, err
	}
	secret, uri, qrPNG, err = presenterTOTP(d.Cfg, u, brut)
	if err != nil {
		return 0, "", "", nil, err
	}
	return id, secret, uri, qrPNG, nil
}

// ReprendreTOTP returns again the secret, the URI and the QR code of TOTP
// id still awaiting confirmation for u (after a refused code);
// ErrFacteurInconnu if it is no longer pending.
func ReprendreTOTP(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (secret, uri string, qrPNG []byte, err error) {
	var scelle []byte
	err = d.DB.QueryRowContext(ctx, `SELECT secret FROM totp
		WHERE id = ? AND utilisateur_id = ? AND confirme_le IS NULL AND retire_le IS NULL`, id, u.ID).Scan(&scelle)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, ErrFacteurInconnu
	}
	if err != nil {
		return "", "", nil, err
	}
	brut, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return "", "", nil, err
	}
	return presenterTOTP(d.Cfg, u, brut)
}

// presenterTOTP returns the raw secret in base32, its otpauth URI and the
// URI's QR code as PNG.
func presenterTOTP(cfg app.Config, u *app.Utilisateur, brut []byte) (secret, uri string, qrPNG []byte, err error) {
	secret = base32SansBourrage.EncodeToString(brut)
	em := emetteur(cfg)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", em)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(chiffresTOTP))
	q.Set("period", fmt.Sprint(periodeTOTP))
	uri = (&url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + em + ":" + u.Email, RawQuery: q.Encode()}).String()
	if qrPNG, err = QR(uri); err != nil {
		return "", "", nil, err
	}
	return secret, uri, qrPNG, nil
}

// ConfirmerTOTP finishes the registration of TOTP id with a valid code;
// ErrCodeRefuse otherwise, ErrFacteurInconnu if it is not pending for
// this account. The code's step is recorded: it will not serve again.
func ConfirmerTOTP(ctx context.Context, d *app.Deps, utilisateurID, id int64, code string) error {
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT secret FROM totp
		WHERE id = ? AND utilisateur_id = ? AND confirme_le IS NULL AND retire_le IS NULL`, id, utilisateurID).Scan(&scelle)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFacteurInconnu
	}
	if err != nil {
		return err
	}
	maintenant := time.Now()
	pas, ok, err := pasValide(d, scelle, code, maintenant, 0)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCodeRefuse
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE totp SET confirme_le = ?, dernier_pas = ? WHERE id = ? AND confirme_le IS NULL`,
		maintenant.Unix(), pas, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrFacteurInconnu
	}
	return nil
}

// VerifierTOTP says whether the code is valid for one of the account's
// confirmed TOTPs, within ±1 step of now. A step already accepted (or
// earlier) is refused: a code only serves once.
func VerifierTOTP(ctx context.Context, d *app.Deps, utilisateurID int64, code string, maintenant time.Time) (bool, error) {
	code = strings.TrimSpace(code)
	if len(code) != chiffresTOTP {
		return false, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, secret, dernier_pas FROM totp
		WHERE utilisateur_id = ? AND confirme_le IS NOT NULL AND retire_le IS NULL`, utilisateurID)
	if err != nil {
		return false, err
	}
	type candidat struct {
		id, dernier int64
		scelle      []byte
	}
	var cs []candidat
	for rows.Next() {
		var c candidat
		if err := rows.Scan(&c.id, &c.scelle, &c.dernier); err != nil {
			rows.Close()
			return false, err
		}
		cs = append(cs, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, c := range cs {
		pas, ok, err := pasValide(d, c.scelle, code, maintenant, c.dernier)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		// The condition on dernier_pas makes the use single even between two
		// simultaneous requests.
		res, err := d.DB.ExecContext(ctx, `UPDATE totp SET dernier_pas = ? WHERE id = ? AND dernier_pas < ?`, pas, c.id, pas)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			return true, nil
		}
	}
	return false, nil
}

// pasValide opens the sealed secret and looks, within ±fenetreTOTP steps
// of now and after step dernier, for the one whose code is code.
func pasValide(d *app.Deps, scelle []byte, code string, maintenant time.Time, dernier int64) (int64, bool, error) {
	secret, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return 0, false, err
	}
	courant := pasTOTP(maintenant)
	for pas := courant - fenetreTOTP; pas <= courant+fenetreTOTP; pas++ {
		if pas <= dernier {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(codeTOTP(secret, pas)), []byte(code)) == 1 {
			return pas, true, nil
		}
	}
	return 0, false, nil
}
