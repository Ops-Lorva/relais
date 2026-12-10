package connexions

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// ErrCleAutre: the key seen no longer has the fingerprint the admin read
// (it has changed again since it was displayed); nothing is accepted.
var ErrCleAutre = errors.New("connexions: clé d'hôte différente de celle affichée")

// AdresseSSH is a declared SSH address of a box, for the hub's SSH
// terminal. The keys are in authorized_keys format, without a line
// ending.
type AdresseSSH struct {
	ID      int64
	Adresse netip.Addr
	Port    int
	Nom     string // displayed name
	// CleHote: host key retained at the first connection (trust on first
	// use); empty before. CleVue: key presented since, other than CleHote:
	// the connection stays refused until an admin has accepted it
	// (AccepterCleHote).
	CleHote, CleVue string
}

// AdresseDeclaree returns the declared SSH address valeur
// ("ssh:<adresse>") of the non-revoked box; ErrInconnue if it is not
// declared, has been removed, or if valeur is not an SSH address. No
// rights check: up to the caller.
func AdresseDeclaree(ctx context.Context, d *app.Deps, boitierID int64, valeur string) (AdresseSSH, error) {
	c, ok := lireValeur(valeur)
	if !ok || c.typ != "ssh" || "ssh:"+c.adresse != valeur {
		return AdresseSSH{}, ErrInconnue
	}
	var a AdresseSSH
	var adresse, lu, choisi string
	err := d.DB.QueryRowContext(ctx, `SELECT c.id, c.adresse, c.port, IFNULL(c.nom_lu, ''), IFNULL(c.nom_choisi, ''), IFNULL(c.cle_hote, ''), IFNULL(c.cle_hote_vue, '')
		FROM connexions_declarees c JOIN boitiers b ON b.id = c.boitier_id
		WHERE c.boitier_id = ? AND c.type = 'ssh' AND c.adresse = ? AND c.retiree_le IS NULL AND b.revoque_le IS NULL`,
		boitierID, c.adresse).Scan(&a.ID, &adresse, &a.Port, &lu, &choisi, &a.CleHote, &a.CleVue)
	if errors.Is(err, sql.ErrNoRows) {
		return AdresseSSH{}, ErrInconnue
	}
	if err != nil {
		return AdresseSSH{}, err
	}
	if a.Adresse, err = netip.ParseAddr(adresse); err != nil {
		return AdresseSSH{}, ErrInconnue
	}
	a.Nom = nomAffiche(choisi, lu, adresse)
	return a, nil
}

// RetenirCleHote retains cle as the host key of address id if none is
// yet, and returns the retained key: cle, or the one retained before
// (concurrent first connection, or already known). The caller compares.
func RetenirCleHote(ctx context.Context, d *app.Deps, id int64, cle string) (string, error) {
	if _, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET cle_hote = ? WHERE id = ? AND cle_hote IS NULL`, cle, id); err != nil {
		return "", err
	}
	var retenue string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(cle_hote, '') FROM connexions_declarees WHERE id = ?`, id).Scan(&retenue)
	return retenue, err
}

// NoterCleVue records cle, presented by address id and different from the
// retained key, which stays: the connection is refused until an admin
// accepts it.
func NoterCleVue(ctx context.Context, d *app.Deps, id int64, cle string) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET cle_hote_vue = ?, cle_hote_vue_le = ? WHERE id = ?`, cle, time.Now().Unix(), id)
	return err
}

// AccepterCleHote makes the seen key of address valeur its retained key,
// if its fingerprint is the one the admin read (ErrCleAutre otherwise;
// ErrInconnue without a seen key). Admin only (ErrInterdit), on a box
// they see; elevation is required by the route. Logged with the old and
// the new fingerprint.
func AccepterCleHote(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, valeur, empreinte string) error {
	if err := boitierPour(ctx, d, u, boitierID); err != nil {
		return err
	}
	if !u.Peut(droits.AdressesGerer) {
		return ErrInterdit
	}
	a, err := AdresseDeclaree(ctx, d, boitierID, valeur)
	if err != nil {
		return err
	}
	if a.CleVue == "" {
		return ErrInconnue
	}
	if empreinte == "" || Empreinte(a.CleVue) != empreinte {
		return ErrCleAutre
	}
	res, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET cle_hote = cle_hote_vue, cle_hote_vue = NULL, cle_hote_vue_le = NULL
		WHERE id = ? AND cle_hote_vue = ?`, a.ID, a.CleVue)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err == nil {
			err = ErrCleAutre
		}
		return err
	}
	journaliser(ctx, d, u, boitierID, "connexions.audit.host_key_accepted", valeur+" "+Empreinte(a.CleHote)+" → "+empreinte)
	return nil
}

// Empreinte returns the SHA256 fingerprint of a key in authorized_keys
// format ("SHA256:…"), or "" if it is unreadable.
func Empreinte(cle string) string {
	p, _, _, _, err := ssh.ParseAuthorizedKey([]byte(cle))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(p)
}
