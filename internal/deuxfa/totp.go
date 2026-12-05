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

// Paramètres TOTP : SHA-1, 6 chiffres, pas de 30 s, ce que toutes les
// applications d'authentification comprennent.
const (
	periodeTOTP  = 30
	chiffresTOTP = 6
	tailleSecret = 20
	fenetreTOTP  = 1 // pas acceptés de part et d'autre du pas courant
)

var base32SansBourrage = base32.StdEncoding.WithPadding(base32.NoPadding)

// pasTOTP rend le numéro du pas de 30 s de l'instant t.
func pasTOTP(t time.Time) int64 { return t.Unix() / periodeTOTP }

// codeTOTP calcule le code à 6 chiffres du pas (RFC 4226, RFC 6238).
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

// emetteur est le nom affiché par l'application d'authentification :
// l'hôte de l'URL publique, ou « Relais ».
func emetteur(cfg app.Config) string {
	if u, err := url.Parse(cfg.URLPublique); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "Relais"
}

// CommencerTOTP tire un secret de 20 octets, le garde scellé (inscription
// non confirmée) et rend l'id, le secret en base32, l'URI otpauth et son
// QR code en PNG.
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

// ReprendreTOTP rend de nouveau le secret, l'URI et le QR code du TOTP id
// encore en attente de confirmation pour u (après un code refusé) ;
// ErrFacteurInconnu s'il n'est plus en attente.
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

// presenterTOTP rend le secret brut en base32, son URI otpauth et le QR
// code de l'URI en PNG.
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

// ConfirmerTOTP termine l'inscription du TOTP id avec un code valide ;
// ErrCodeRefuse sinon, ErrFacteurInconnu s'il n'est pas en attente pour
// ce compte. Le pas du code est noté : il ne resservira pas.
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

// VerifierTOTP dit si le code vaut pour l'un des TOTP confirmés du compte,
// à ±1 pas de maintenant. Un pas déjà accepté (ou antérieur) est refusé :
// un code ne sert qu'une fois.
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
		// La condition sur dernier_pas rend l'usage unique même entre deux
		// requêtes simultanées.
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

// pasValide ouvre le secret scellé et cherche, à ±fenetreTOTP pas de
// maintenant et après le pas dernier, celui dont le code est code.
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
