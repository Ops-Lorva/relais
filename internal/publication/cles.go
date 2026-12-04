package publication

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/signature"
)

var (
	// ErrPasDeCle : aucune clé de publication active.
	ErrPasDeCle = errors.New("publication: aucune clé de publication")
	// ErrCleExiste : une clé est active ; elle ne se remplace que par une
	// rotation signée.
	ErrCleExiste = errors.New("publication: une clé de publication existe déjà")
	// ErrPhrase : phrase de passe fausse.
	ErrPhrase = errors.New("publication: phrase de passe fausse")
	// ErrPhraseInvalide : phrase trop courte, ou les deux saisies diffèrent.
	ErrPhraseInvalide = errors.New("publication: phrase de passe invalide")
	// ErrClePublique : clé publique Ed25519 (base64) mal formée.
	ErrClePublique = errors.New("publication: clé publique invalide")
	// ErrSignature : signature collée absente ou fausse pour la charge.
	ErrSignature = errors.New("publication: signature invalide")
	// ErrHorsLigne : la clé n'a pas de partie privée sur le hub ; il faut
	// une signature collée.
	ErrHorsLigne = errors.New("publication: clé hors ligne")
)

// Cle est une clé de publication. HorsLigne : la partie privée n'est pas
// sur le hub (relais-sign). RotationPar : clé qui a signé celle-ci
// (RotationSignature, charge relais-cle-v1), "" pour une première clé.
type Cle struct {
	ID, Publique                   string
	HorsLigne                      bool
	CreePar                        string
	CreeLe, RetireeLe              int64
	RotationPar, RotationSignature string
}

// Empreinte rend l'empreinte affichée sur le boîtier : « SHA256: » et le
// SHA-256 de la clé brute en base64 sans remplissage.
func (c Cle) Empreinte() string {
	p, err := base64.StdEncoding.DecodeString(c.Publique)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(p)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])
}

const requeteCles = `SELECT c.id, c.publique, c.privee IS NULL, IFNULL(u.nom, ''), IFNULL(c.cree_le, 0), IFNULL(c.retiree_le, 0),
	IFNULL(c.rotation_par, ''), IFNULL(c.rotation_signature, '')
	FROM cles_publication c LEFT JOIN utilisateurs u ON u.id = c.cree_par`

func scannerCle(sc interface{ Scan(...any) error }) (Cle, error) {
	var c Cle
	err := sc.Scan(&c.ID, &c.Publique, &c.HorsLigne, &c.CreePar, &c.CreeLe, &c.RetireeLe, &c.RotationPar, &c.RotationSignature)
	return c, err
}

// requeteur est une base ou une transaction.
type requeteur interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// CleActive rend la clé de publication en cours, ErrPasDeCle sans clé.
func CleActive(ctx context.Context, d *app.Deps) (Cle, error) {
	return cleActive(ctx, d.DB)
}

func cleActive(ctx context.Context, q requeteur) (Cle, error) {
	c, err := scannerCle(q.QueryRowContext(ctx, requeteCles+` WHERE c.retiree_le IS NULL ORDER BY c.cree_le DESC, c.rowid DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return Cle{}, ErrPasDeCle
	}
	return c, err
}

// cles rend toutes les clés, la plus récente d'abord.
func cles(ctx context.Context, d *app.Deps) ([]Cle, error) {
	rows, err := d.DB.QueryContext(ctx, requeteCles+` ORDER BY c.cree_le DESC, c.rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Cle
	for rows.Next() {
		c, err := scannerCle(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, c)
	}
	return l, rows.Err()
}

// chaine rend la clé active précédée des clés qui l'ont signée, de la
// plus ancienne à l'active.
func chaine(ctx context.Context, d *app.Deps) ([]Cle, error) {
	c, err := CleActive(ctx, d)
	if err != nil {
		return nil, err
	}
	l := []Cle{c}
	vues := map[string]bool{c.ID: true}
	for c.RotationPar != "" && !vues[c.RotationPar] {
		c, err = scannerCle(d.DB.QueryRowContext(ctx, requeteCles+` WHERE c.id = ?`, c.RotationPar))
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, err
		}
		vues[c.ID] = true
		l = append([]Cle{c}, l...)
	}
	return l, nil
}

// verifierPhrase contrôle une nouvelle phrase saisie deux fois.
func verifierPhrase(phrase, confirmation string) error {
	if phrase != confirmation || utf8.RuneCountInString(phrase) < signature.LongueurPhrase {
		return ErrPhraseInvalide
	}
	return nil
}

// nouvelleCle tire une paire de clés et rend la publique (base64), son id
// et la privée chiffrée par phrase ; la privée en clair est effacée.
func nouvelleCle(phrase string) (id, publique string, blob []byte, kdf string, err error) {
	pub, priv, err := signature.Generer()
	if err != nil {
		return "", "", nil, "", err
	}
	defer clear(priv)
	blob, kdf, err = signature.Chiffrer(priv, phrase)
	if err != nil {
		return "", "", nil, "", err
	}
	return signature.ID(pub), base64.StdEncoding.EncodeToString(pub), blob, kdf, nil
}

// lirePublique valide une clé publique Ed25519 collée et rend son id.
func lirePublique(publique string) (string, string, error) {
	publique = strings.Join(strings.Fields(publique), "")
	p, err := base64.StdEncoding.DecodeString(publique)
	if err != nil || len(p) != ed25519.PublicKeySize {
		return "", "", ErrClePublique
	}
	return signature.ID(p), publique, nil
}

// signerAvec ouvre la clé id par phrase, signe charge et efface la clé.
func signerAvec(ctx context.Context, q requeteur, id, phrase string, charge []byte) (string, error) {
	var blob []byte
	var kdf sql.NullString
	if err := q.QueryRowContext(ctx, `SELECT privee, kdf FROM cles_publication WHERE id = ?`, id).Scan(&blob, &kdf); err != nil {
		return "", err
	}
	if blob == nil {
		return "", ErrHorsLigne
	}
	priv, err := signature.Dechiffrer(blob, kdf.String, phrase)
	if errors.Is(err, signature.ErrPhraseFausse) {
		return "", ErrPhrase
	}
	if err != nil {
		return "", err
	}
	defer clear(priv)
	return signature.Signer(priv, charge), nil
}

// creerCle crée la première clé, sur le hub, chiffrée par phrase.
func creerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur, phrase, confirmation string) (Cle, error) {
	if err := verifierPhrase(phrase, confirmation); err != nil {
		return Cle{}, err
	}
	id, publique, blob, kdf, err := nouvelleCle(phrase)
	if err != nil {
		return Cle{}, err
	}
	return enregistrerPremiere(ctx, d, u, id, publique, blob, kdf, "publication.audit.key_created")
}

// declarerCle garde la clé publique d'une clé hors ligne, première clé.
func declarerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur, publique string) (Cle, error) {
	id, publique, err := lirePublique(publique)
	if err != nil {
		return Cle{}, err
	}
	return enregistrerPremiere(ctx, d, u, id, publique, nil, "", "publication.audit.key_declared")
}

func enregistrerPremiere(ctx context.Context, d *app.Deps, u *app.Utilisateur, id, publique string, blob []byte, kdf, action string) (Cle, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return Cle{}, err
	}
	defer tx.Rollback()
	if _, err := cleActive(ctx, tx); err == nil {
		return Cle{}, ErrCleExiste
	} else if !errors.Is(err, ErrPasDeCle) {
		return Cle{}, err
	}
	if err := insererCle(ctx, tx, u, id, publique, blob, kdf, "", ""); err != nil {
		return Cle{}, err
	}
	if err := tx.Commit(); err != nil {
		return Cle{}, err
	}
	journaliser(ctx, d, u, nil, action, id)
	diffuserCle(d)
	return CleActive(ctx, d)
}

func insererCle(ctx context.Context, tx *sql.Tx, u *app.Utilisateur, id, publique string, blob []byte, kdf, sig, par string) error {
	var k any
	if blob != nil {
		k = kdf
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cles_publication (id, publique, privee, kdf, cree_par, cree_le, rotation_signature, rotation_par)
		VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''))`, id, publique, blob, k, u.ID, time.Now().Unix(), sig, par)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrCleExiste
	}
	return err
}

// Rotation décrit le remplacement de la clé active. La nouvelle clé est
// créée sur le hub (Phrase, Confirmation) ou hors ligne (Publique) ;
// l'ancienne la signe par sa phrase (PhraseAncienne, clé du hub) ou par
// une signature collée de la charge relais-cle-v1 (Signature).
type Rotation struct {
	Phrase, Confirmation      string
	Publique                  string
	PhraseAncienne, Signature string
}

// tournerCle remplace la clé active par une clé signée par elle.
func tournerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur, r Rotation) (Cle, error) {
	ancienne, err := CleActive(ctx, d)
	if err != nil {
		return Cle{}, err
	}
	var id, publique, kdf string
	var blob []byte
	if r.Publique != "" {
		if id, publique, err = lirePublique(r.Publique); err != nil {
			return Cle{}, err
		}
	} else {
		if err := verifierPhrase(r.Phrase, r.Confirmation); err != nil {
			return Cle{}, err
		}
		if id, publique, blob, kdf, err = nouvelleCle(r.Phrase); err != nil {
			return Cle{}, err
		}
	}
	charge := signature.ChargeCle(id, publique)
	sig := strings.TrimSpace(r.Signature)
	if sig == "" {
		if ancienne.HorsLigne {
			return Cle{}, ErrSignature
		}
		if sig, err = signerAvec(ctx, d.DB, ancienne.ID, r.PhraseAncienne, charge); err != nil {
			return Cle{}, err
		}
	}
	if !signature.Verifier(ancienne.Publique, charge, sig) {
		return Cle{}, ErrSignature
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return Cle{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE cles_publication SET retiree_le = ? WHERE id = ? AND retiree_le IS NULL`, time.Now().Unix(), ancienne.ID)
	if err != nil {
		return Cle{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Cle{}, ErrCleExiste // rotation concurrente
	}
	if err := insererCle(ctx, tx, u, id, publique, blob, kdf, sig, ancienne.ID); err != nil {
		return Cle{}, err
	}
	if err := tx.Commit(); err != nil {
		return Cle{}, err
	}
	journaliser(ctx, d, u, nil, "publication.audit.key_rotated", ancienne.ID+" → "+id)
	diffuserCle(d)
	return CleActive(ctx, d)
}

// journaliser écrit une ligne du journal ; une erreur est seulement
// notée.
func journaliser(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID *int64, action, detail string) {
	var id *int64
	nom := "système"
	if u != nil {
		id, nom = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, id, nom, boitierID, action, detail); err != nil {
		logf("journal : %v", err)
	}
}
