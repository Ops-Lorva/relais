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

// ErrCleAutre : la clé vue n'a plus l'empreinte que l'admin a lue (elle a
// encore changé depuis l'affichage) ; rien n'est accepté.
var ErrCleAutre = errors.New("connexions: clé d'hôte différente de celle affichée")

// AdresseSSH est une adresse SSH déclarée d'un boîtier, pour le terminal
// SSH du hub. Les clés sont au format authorized_keys, sans fin de ligne.
type AdresseSSH struct {
	ID      int64
	Adresse netip.Addr
	Port    int
	Nom     string // nom affiché
	// CleHote : clé d'hôte retenue à la première connexion (confiance au
	// premier usage) ; vide avant. CleVue : clé présentée depuis, autre que
	// CleHote : la connexion reste refusée tant qu'un admin ne l'a pas
	// acceptée (AccepterCleHote).
	CleHote, CleVue string
}

// AdresseDeclaree rend l'adresse SSH déclarée valeur (« ssh:<adresse> »)
// du boîtier non révoqué ; ErrInconnue si elle n'est pas déclarée, a été
// retirée, ou si valeur n'est pas une adresse SSH. Aucun contrôle de
// droits : à l'appelant.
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

// RetenirCleHote retient cle comme clé d'hôte de l'adresse id si aucune
// ne l'est encore, et rend la clé retenue : cle, ou celle retenue avant
// (première connexion concurrente, ou déjà connue). L'appelant compare.
func RetenirCleHote(ctx context.Context, d *app.Deps, id int64, cle string) (string, error) {
	if _, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET cle_hote = ? WHERE id = ? AND cle_hote IS NULL`, cle, id); err != nil {
		return "", err
	}
	var retenue string
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(cle_hote, '') FROM connexions_declarees WHERE id = ?`, id).Scan(&retenue)
	return retenue, err
}

// NoterCleVue note cle, présentée par l'adresse id et différente de la clé
// retenue, qui reste : la connexion est refusée jusqu'à ce qu'un admin
// l'accepte.
func NoterCleVue(ctx context.Context, d *app.Deps, id int64, cle string) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE connexions_declarees SET cle_hote_vue = ?, cle_hote_vue_le = ? WHERE id = ?`, cle, time.Now().Unix(), id)
	return err
}

// AccepterCleHote fait de la clé vue de l'adresse valeur sa clé retenue,
// si son empreinte est celle que l'admin a lue (ErrCleAutre sinon ;
// ErrInconnue sans clé vue). Admin seulement (ErrInterdit), sur un boîtier
// qu'il voit ; l'élévation est exigée par la route. Journalisé avec
// l'ancienne et la nouvelle empreinte.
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

// Empreinte rend l'empreinte SHA256 d'une clé au format authorized_keys
// (« SHA256:… »), ou "" si elle est illisible.
func Empreinte(cle string) string {
	p, _, _, _, err := ssh.ParseAuthorizedKey([]byte(cle))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(p)
}
