package techniciens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/pin"
)

// empreinteScellee is the content, sealed by d.Cles, of
// utilisateurs.pin_empreinte: the computation's parameters (salt
// included) and the hash. The PIN itself is never kept.
type empreinteScellee struct {
	KDF       pin.Parametres `json:"kdf"`
	Empreinte []byte         `json:"empreinte"`
}

// Allowed lengths of a short credential.
const (
	identifiantMin = 2
	identifiantMax = 32
)

var formatIdentifiant = regexp.MustCompile(`^[a-z0-9._-]{2,32}$`)

// TirerPIN draws a new PIN for u, records it and returns it: it is the
// only time it is readable.
func TirerPIN(ctx context.Context, d *app.Deps, u *app.Utilisateur) (string, error) {
	p, err := pin.Generer()
	if err != nil {
		return "", err
	}
	if err := enregistrerPIN(ctx, d, u, p, "journal.pin_renewed"); err != nil {
		return "", err
	}
	return p, nil
}

// ChoisirPIN records the PIN chosen by u; ErrPINFormat or ErrPINTrivial
// if it is refused. Two users can have the same PIN.
func ChoisirPIN(ctx context.Context, d *app.Deps, u *app.Utilisateur, p string) error {
	if !pin.ValideNouveau(p) {
		return ErrPINFormat
	}
	if pin.Trivial(p) {
		return ErrPINTrivial
	}
	return enregistrerPIN(ctx, d, u, p, "journal.pin_chosen")
}

// enregistrerPIN hashes p with a fresh salt, seals the hash, assigns the
// credential if missing, logs action and publishes compte.securite.
func enregistrerPIN(ctx context.Context, d *app.Deps, u *app.Utilisateur, p, action string) error {
	kdf, err := pin.Nouveaux()
	if err != nil {
		return err
	}
	empreinte, err := pin.Empreinte(p, kdf)
	if err != nil {
		return err
	}
	clair, err := json.Marshal(empreinteScellee{KDF: kdf, Empreinte: empreinte})
	if err != nil {
		return err
	}
	scelle, err := d.Cles.Sceller(clair)
	if err != nil {
		return err
	}
	maintenant := time.Now()
	res, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET pin_empreinte = ?, pin_le = ?, pin_a_changer = 0 WHERE id = ?`,
		scelle, maintenant.Unix(), u.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUtilisateurInconnu
	}
	if _, err := Identifiant(ctx, d, u.ID); err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, action, ""); err != nil {
		return err
	}
	id := u.ID
	d.Evenements.Publier(evenements.Evenement{
		Type: evenements.CompteSecurite, Quand: maintenant, SujetID: &id, ActeurID: &id, Acteur: u.Nom,
		Detail: map[string]string{"action": strings.TrimPrefix(action, "journal.")},
	})
	return nil
}

// Identifiant returns the user's short credential, assigned at first
// need: local part of the e-mail, in lowercase, reduced to [a-z0-9._-],
// suffixed with a number if it is already taken.
func Identifiant(ctx context.Context, d *app.Deps, utilisateurID int64) (string, error) {
	var actuel sql.NullString
	var email string
	err := d.DB.QueryRowContext(ctx, `SELECT identifiant, email FROM utilisateurs WHERE id = ?`, utilisateurID).Scan(&actuel, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUtilisateurInconnu
	}
	if err != nil {
		return "", err
	}
	if actuel.Valid && actuel.String != "" {
		return actuel.String, nil
	}
	base := identifiantDe(email)
	for n := 1; ; n++ {
		candidat := base
		if n > 1 {
			suffixe := strconv.Itoa(n)
			candidat = base[:min(len(base), identifiantMax-len(suffixe))] + suffixe
		}
		// The condition on identifiant IS NULL avoids overwriting a concurrent
		// assignment; the unique index decides between two users who aim for the
		// same credential.
		res, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET identifiant = ? WHERE id = ? AND identifiant IS NULL`,
			candidat, utilisateurID)
		if estDoublon(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return Identifiant(ctx, d, utilisateurID)
		}
		return candidat, nil
	}
}

// identifiantDe proposes a credential from an e-mail.
func identifiantDe(email string) string {
	local, _, _ := strings.Cut(strings.ToLower(email), "@")
	var b strings.Builder
	for _, r := range local {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > identifiantMax {
		s = s[:identifiantMax]
	}
	if len(s) < identifiantMin {
		s = fmt.Sprintf("tech%s", s)
	}
	return s
}

// ChangerIdentifiant replaces u's short credential; ErrIdentifiantPris or
// ErrIdentifiantFormat if it is refused. The credential is not a secret:
// saying it is taken reveals nothing.
func ChangerIdentifiant(ctx context.Context, d *app.Deps, u *app.Utilisateur, id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if !formatIdentifiant.MatchString(id) {
		return ErrIdentifiantFormat
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET identifiant = ? WHERE id = ?`, id, u.ID)
	if estDoublon(err) {
		return ErrIdentifiantPris
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrUtilisateurInconnu
	}
	return nil
}

// estDoublon says whether err comes from a unique index.
func estDoublon(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
