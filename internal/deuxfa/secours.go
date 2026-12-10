package deuxfa

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Recovery codes: 10 codes of 10 characters, drawn from an alphabet of 32
// signs without I or O, nor 0 or 1, displayed in two groups of 5.
const (
	nombreCodes   = 10
	longueurCode  = 10
	alphabetCodes = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

// NouveauxCodesSecours draws 10 new codes, keeps only their hash and
// returns the codes in clear, to display once. The previous still-valid
// codes get remplace_le.
func NouveauxCodesSecours(ctx context.Context, d *app.Deps, utilisateurID int64) ([]string, error) {
	codes := make([]string, nombreCodes)
	for i := range codes {
		b := make([]byte, longueurCode)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		for j := range b {
			b[j] = alphabetCodes[b[j]%byte(len(alphabetCodes))] // 32 divides 256: no bias
		}
		codes[i] = string(b[:5]) + "-" + string(b[5:])
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	maintenant := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE codes_secours SET remplace_le = ?
		WHERE utilisateur_id = ? AND utilise_le IS NULL AND remplace_le IS NULL`, maintenant, utilisateurID); err != nil {
		return nil, err
	}
	for _, c := range codes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO codes_secours (utilisateur_id, code_hash, cree_le) VALUES (?, ?, ?)`,
			utilisateurID, store.HashJeton(normaliserCode(c)), maintenant); err != nil {
			return nil, err
		}
	}
	return codes, tx.Commit()
}

// normaliserCode puts an input in the hashed form: uppercase, without
// hyphen or space.
func normaliserCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// UtiliserCodeSecours says whether the code is a valid code of the
// account, and consumes it: it only serves once.
func UtiliserCodeSecours(ctx context.Context, d *app.Deps, utilisateurID int64, code string) (bool, error) {
	code = normaliserCode(code)
	if len(code) != longueurCode {
		return false, nil
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE codes_secours SET utilise_le = ?
		WHERE utilisateur_id = ? AND code_hash = ? AND utilise_le IS NULL AND remplace_le IS NULL`,
		time.Now().Unix(), utilisateurID, store.HashJeton(code))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
