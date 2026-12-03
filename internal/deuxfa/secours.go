package deuxfa

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Codes de secours : 10 codes de 10 caractères, tirés dans un alphabet de
// 32 signes sans I ni O, ni 0 ni 1, affichés en deux groupes de 5.
const (
	nombreCodes   = 10
	longueurCode  = 10
	alphabetCodes = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

// NouveauxCodesSecours tire 10 nouveaux codes, n'en garde que l'empreinte
// et rend les codes en clair, à afficher une fois. Les codes précédents
// encore valables passent remplace_le.
func NouveauxCodesSecours(ctx context.Context, d *app.Deps, utilisateurID int64) ([]string, error) {
	codes := make([]string, nombreCodes)
	for i := range codes {
		b := make([]byte, longueurCode)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		for j := range b {
			b[j] = alphabetCodes[b[j]%byte(len(alphabetCodes))] // 32 divise 256 : sans biais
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

// normaliserCode met une saisie sous la forme hachée : majuscules, sans
// tiret ni espace.
func normaliserCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
}

// UtiliserCodeSecours dit si le code est un code valable du compte, et le
// consomme : il ne sert qu'une fois.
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
