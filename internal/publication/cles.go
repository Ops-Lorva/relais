package publication

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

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
	// ErrPhrase : phrase de passe fausse d'une clé chiffrée par phrase.
	ErrPhrase = errors.New("publication: phrase de passe fausse")
	// ErrClePublique : clé publique Ed25519 (base64) mal formée.
	ErrClePublique = errors.New("publication: clé publique invalide")
	// ErrSignature : signature collée absente ou fausse pour la charge.
	ErrSignature = errors.New("publication: signature invalide")
	// ErrHorsLigne : la clé n'a pas de partie privée sur le hub ; il faut
	// une signature collée.
	ErrHorsLigne = errors.New("publication: clé hors ligne")
)

// Cle est une clé de publication. HorsLigne : la partie privée n'est pas
// sur le hub (relais-sign). Phrase : la partie privée est chiffrée par une
// phrase de passe (clé d'avant la clé maîtresse). RotationPar : clé qui a signé celle-ci
// (RotationSignature, charge relais-cle-v1), "" pour une première clé.
type Cle struct {
	ID, Publique                   string
	HorsLigne, Phrase              bool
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

// kdfMaitre marque une clé privée scellée par la clé maîtresse du hub ;
// usageMaitre est l'usage de la clé AES qui en est dérivée.
const (
	kdfMaitre   = "maitre"
	usageMaitre = "publication-cle"
)

const requeteCles = `SELECT c.id, c.publique, c.privee IS NULL, c.privee IS NOT NULL AND IFNULL(c.kdf, '') <> '` + kdfMaitre + `', IFNULL(u.nom, ''), IFNULL(c.cree_le, 0), IFNULL(c.retiree_le, 0),
	IFNULL(c.rotation_par, ''), IFNULL(c.rotation_signature, '')
	FROM cles_publication c LEFT JOIN utilisateurs u ON u.id = c.cree_par`

func scannerCle(sc interface{ Scan(...any) error }) (Cle, error) {
	var c Cle
	err := sc.Scan(&c.ID, &c.Publique, &c.HorsLigne, &c.Phrase, &c.CreePar, &c.CreeLe, &c.RetireeLe, &c.RotationPar, &c.RotationSignature)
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

// aeadMaitre rend le chiffreur des clés du hub (AES-256-GCM, clé dérivée
// de la clé maîtresse) ; la clé dérivée est effacée avant le retour.
func aeadMaitre(d *app.Deps) (cipher.AEAD, error) {
	k := d.Cles.Deriver(usageMaitre)
	defer clear(k)
	bloc, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloc)
}

// nouvelleCle tire une paire de clés et rend la publique (base64), son id
// et le blob : nonce puis graine chiffrée, l'id en données associées. La
// privée en clair est effacée.
func nouvelleCle(d *app.Deps) (id, publique string, blob []byte, err error) {
	pub, priv, err := signature.Generer()
	if err != nil {
		return "", "", nil, err
	}
	defer clear(priv)
	aead, err := aeadMaitre(d)
	if err != nil {
		return "", "", nil, err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+ed25519.SeedSize+aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", nil, err
	}
	id = signature.ID(pub)
	return id, base64.StdEncoding.EncodeToString(pub), aead.Seal(nonce, nonce, priv[:ed25519.SeedSize], []byte(id)), nil
}

// ouvrirCle rend la clé privée id scellée par la clé maîtresse ;
// l'appelant l'efface (clear) dès la signature faite.
func ouvrirCle(d *app.Deps, id string, blob []byte) (ed25519.PrivateKey, error) {
	aead, err := aeadMaitre(d)
	if err != nil {
		return nil, err
	}
	n := aead.NonceSize()
	if len(blob) != n+ed25519.SeedSize+aead.Overhead() {
		return nil, fmt.Errorf("publication: clé %s : blob de %d octets", id, len(blob))
	}
	graine, err := aead.Open(nil, blob[:n], blob[n:], []byte(id))
	if err != nil {
		return nil, fmt.Errorf("publication: clé %s illisible : %w", id, err)
	}
	defer clear(graine)
	return ed25519.NewKeyFromSeed(graine), nil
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

// signerAvec ouvre la clé id du hub (par la clé maîtresse, ou par phrase
// pour une clé chiffrée par phrase), signe charge et efface la clé.
func signerAvec(ctx context.Context, d *app.Deps, id, phrase string, charge []byte) (string, error) {
	var blob []byte
	var kdf sql.NullString
	if err := d.DB.QueryRowContext(ctx, `SELECT privee, kdf FROM cles_publication WHERE id = ?`, id).Scan(&blob, &kdf); err != nil {
		return "", err
	}
	if blob == nil {
		return "", ErrHorsLigne
	}
	var priv ed25519.PrivateKey
	var err error
	if kdf.String == kdfMaitre {
		priv, err = ouvrirCle(d, id, blob)
	} else if priv, err = signature.Dechiffrer(blob, kdf.String, phrase); errors.Is(err, signature.ErrPhraseFausse) {
		return "", ErrPhrase
	}
	if err != nil {
		return "", err
	}
	defer clear(priv)
	return signature.Signer(priv, charge), nil
}

// CreerCle crée la première clé, sur le hub, scellée par la clé
// maîtresse ; ErrCleExiste si une clé est active.
func CreerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur) (Cle, error) {
	id, publique, blob, err := nouvelleCle(d)
	if err != nil {
		return Cle{}, err
	}
	return enregistrerPremiere(ctx, d, u, id, publique, blob, "publication.audit.key_created")
}

// declarerCle garde la clé publique d'une clé hors ligne, première clé.
func declarerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur, publique string) (Cle, error) {
	id, publique, err := lirePublique(publique)
	if err != nil {
		return Cle{}, err
	}
	return enregistrerPremiere(ctx, d, u, id, publique, nil, "publication.audit.key_declared")
}

func enregistrerPremiere(ctx context.Context, d *app.Deps, u *app.Utilisateur, id, publique string, blob []byte, action string) (Cle, error) {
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
	if err := insererCle(ctx, tx, u, id, publique, blob, "", ""); err != nil {
		return Cle{}, err
	}
	if err := tx.Commit(); err != nil {
		return Cle{}, err
	}
	journaliser(ctx, d, u, nil, action, id)
	diffuserCle(d)
	return CleActive(ctx, d)
}

// insererCle garde une clé ; blob, s'il n'est pas nil, est la graine
// scellée par la clé maîtresse.
func insererCle(ctx context.Context, tx *sql.Tx, u *app.Utilisateur, id, publique string, blob []byte, sig, par string) error {
	var k any
	if blob != nil {
		k = kdfMaitre
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cles_publication (id, publique, privee, kdf, cree_par, cree_le, rotation_signature, rotation_par)
		VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''))`, id, publique, blob, k, u.ID, time.Now().Unix(), sig, par)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrCleExiste
	}
	return err
}

// Rotation décrit le remplacement de la clé active. La nouvelle clé est
// créée sur le hub (Publique vide) ou hors ligne (Publique). L'ancienne la
// signe : le hub signe lui-même avec une clé qu'il garde (par sa phrase,
// PhraseAncienne, pour une clé chiffrée par phrase) ; sinon une signature
// collée de la charge relais-cle-v1 (Signature).
type Rotation struct {
	Publique                  string
	PhraseAncienne, Signature string
}

// tournerCle remplace la clé active par une clé signée par elle.
func tournerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur, r Rotation) (Cle, error) {
	ancienne, err := CleActive(ctx, d)
	if err != nil {
		return Cle{}, err
	}
	sig := strings.TrimSpace(r.Signature)
	if sig == "" && ancienne.HorsLigne {
		return Cle{}, ErrSignature
	}
	var id, publique string
	var blob []byte
	if r.Publique != "" {
		if id, publique, err = lirePublique(r.Publique); err != nil {
			return Cle{}, err
		}
	} else if id, publique, blob, err = nouvelleCle(d); err != nil {
		return Cle{}, err
	}
	charge := signature.ChargeCle(id, publique)
	if sig == "" {
		if sig, err = signerAvec(ctx, d, ancienne.ID, r.PhraseAncienne, charge); err != nil {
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
	if err := insererCle(ctx, tx, u, id, publique, blob, sig, ancienne.ID); err != nil {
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
