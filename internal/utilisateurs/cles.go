package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

var (
	ErrCleInvalide = errors.New("clé SSH invalide")
	ErrCleConnue   = errors.New("clé déjà enregistrée")
)

// Cle est une clé SSH publique en cours d'un utilisateur.
type Cle struct {
	ID                   int64
	Nom, Type, Empreinte string
	AjouteeLe            int64
}

// lireCle analyse une ligne au format authorized_keys et rend la clé
// normalisée (sans commentaire), son type court (ed25519, ecdsa, rsa…),
// son empreinte SHA256:… et son commentaire.
func lireCle(texte string) (cle, typ, empreinte, commentaire string, err error) {
	pub, commentaire, _, reste, err := ssh.ParseAuthorizedKey([]byte(strings.TrimSpace(texte)))
	if err != nil || strings.TrimSpace(string(reste)) != "" {
		return "", "", "", "", ErrCleInvalide
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))), typeCourt(pub.Type()), ssh.FingerprintSHA256(pub), commentaire, nil
}

func typeCourt(t string) string {
	switch {
	case strings.HasPrefix(t, "ecdsa-"):
		return "ecdsa"
	case strings.HasPrefix(t, "sk-ecdsa-"):
		return "ecdsa-sk"
	case strings.HasPrefix(t, "sk-ssh-ed25519"):
		return "ed25519-sk"
	}
	return strings.TrimPrefix(t, "ssh-")
}

// ajouterCle enregistre une clé pour l'utilisateur ; le nom vaut, à
// défaut, le commentaire de la clé.
func ajouterCle(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	cle, typ, empreinte, commentaire, err := lireCle(r.PostFormValue("cle"))
	nom := strings.TrimSpace(r.PostFormValue("nom"))
	if nom == "" {
		nom = strings.TrimSpace(commentaire)
	}
	if err == nil && nom == "" {
		err = errNom
	}
	if err == nil {
		err = enregistrerCle(ctx, d, u.ID, nom, typ, cle, empreinte)
	}
	switch {
	case errors.Is(err, ErrCleInvalide), errors.Is(err, errNom):
		pageProfil(w, r, d, http.StatusBadRequest, messageErreur(ctx, err), true)
		return
	case errors.Is(err, ErrCleConnue):
		pageProfil(w, r, d, http.StatusConflict, messageErreur(ctx, err), true)
		return
	case err != nil:
		erreurInterne(w, r, err)
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_key_added", nom+" · "+empreinte); err != nil {
		erreurInterne(w, r, err)
		return
	}
	pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.keys.added"), false)
}

func enregistrerCle(ctx context.Context, d *app.Deps, utilisateurID int64, nom, typ, cle, empreinte string) error {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var connue bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cles_ssh
		WHERE utilisateur_id = ? AND empreinte = ? AND retiree_le IS NULL)`, utilisateurID, empreinte).Scan(&connue); err != nil {
		return err
	}
	if connue {
		return ErrCleConnue
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cles_ssh (utilisateur_id, nom, type, cle, empreinte, ajoutee_le) VALUES (?, ?, ?, ?, ?, ?)`,
		utilisateurID, nom, typ, cle, empreinte, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// retirerCle marque la clé retirée ; la ligne reste.
func retirerCle(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id := idChemin(r)
	var nom, empreinte string
	err := d.DB.QueryRowContext(ctx, `UPDATE cles_ssh SET retiree_le = ?
		WHERE id = ? AND utilisateur_id = ? AND retiree_le IS NULL RETURNING nom, empreinte`,
		time.Now().Unix(), id, u.ID).Scan(&nom, &empreinte)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "profile.keys.not_found"))
			return
		}
		erreurInterne(w, r, err)
		return
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.ssh_key_removed", nom+" · "+empreinte); err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Interne : internal/acces ferme les rebonds ouverts avec cette clé.
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurCleRetiree, Quand: time.Now(), SujetID: &u.ID, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"empreinte": empreinte}})
	pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.keys.removed"), false)
}

func clesDe(ctx context.Context, d *app.Deps, utilisateurID int64) ([]Cle, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom, type, empreinte, ajoutee_le FROM cles_ssh
		WHERE utilisateur_id = ? AND retiree_le IS NULL ORDER BY ajoutee_le, id`, utilisateurID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Cle
	for rows.Next() {
		var c Cle
		if err := rows.Scan(&c.ID, &c.Nom, &c.Type, &c.Empreinte, &c.AjouteeLe); err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}
