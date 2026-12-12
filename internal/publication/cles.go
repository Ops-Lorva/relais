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
	"github.com/Ops-Lorva/relais/internal/chiffrement"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/signature"
)

var (
	// ErrPasDeCle: no active publishing key.
	ErrPasDeCle = errors.New("publication: aucune clé de publication")
	// ErrCleExiste: a key is active; it can only be replaced by a signed
	// rotation.
	ErrCleExiste = errors.New("publication: une clé de publication existe déjà")
	// ErrPhrase: wrong passphrase for a passphrase-encrypted key.
	ErrPhrase = errors.New("publication: phrase de passe fausse")
	// ErrClePublique: malformed Ed25519 public key (base64).
	ErrClePublique = errors.New("publication: clé publique invalide")
	// ErrSignature: pasted signature missing or wrong for the payload.
	ErrSignature = errors.New("publication: signature invalide")
	// ErrHorsLigne: the key has no private part on the hub; a pasted
	// signature is needed.
	ErrHorsLigne = errors.New("publication: clé hors ligne")
)

// Cle is a publishing key. HorsLigne: the private part is not on the hub
// (relais-sign). Phrase: the private part is encrypted by a passphrase
// (key from before the master key). RotationPar: key that signed this one
// (RotationSignature, relais-cle-v1 payload), "" for a first key.
type Cle struct {
	ID, Publique                   string
	HorsLigne, Phrase              bool
	CreePar                        string
	CreeLe, RetireeLe              int64
	RotationPar, RotationSignature string
}

// Empreinte returns the fingerprint displayed on the box: "SHA256:" and
// the SHA-256 of the raw key in base64 without padding.
func (c Cle) Empreinte() string {
	p, err := base64.StdEncoding.DecodeString(c.Publique)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(p)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])
}

// kdfMaitre marks a private key sealed by the hub's master key;
// usageMaitre is the usage of the AES key derived from it.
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

// requeteur is a database or a transaction.
type requeteur interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// CleActive returns the current publishing key, ErrPasDeCle without a
// key.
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

// cles returns all the keys, the most recent first.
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

// chaine returns the active key preceded by the keys that signed it, from
// the oldest to the active one.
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

// aeadMaitre returns the cipher of the hub's keys (AES-256-GCM, key
// derived from the master key); the derived key is erased before
// returning.
func aeadMaitre(d *app.Deps) (cipher.AEAD, error) {
	return aeadDe(d.Cles)
}

// aeadDe returns the cipher of the hub's keys under master key cles.
func aeadDe(cles *chiffrement.Trousseau) (cipher.AEAD, error) {
	k := cles.Deriver(usageMaitre)
	defer clear(k)
	bloc, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloc)
}

// nouvelleCle draws a key pair and returns the public one (base64), its
// id and the blob: nonce then encrypted seed, the id as associated data.
// The private key in clear is erased.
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

// ouvrirCle returns private key id sealed by the master key; the caller
// erases it (clear) as soon as the signature is done.
func ouvrirCle(d *app.Deps, id string, blob []byte) (ed25519.PrivateKey, error) {
	aead, err := aeadMaitre(d)
	if err != nil {
		return nil, err
	}
	return ouvrirAvec(aead, id, blob)
}

// ouvrirAvec opens private key id with the cipher aead.
func ouvrirAvec(aead cipher.AEAD, id string, blob []byte) (ed25519.PrivateKey, error) {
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

// clesMaitre returns the id and the blob of the private keys sealed by the
// master key.
func clesMaitre(ctx context.Context, tx *sql.Tx) (ids []string, blobs [][]byte, err error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, privee FROM cles_publication WHERE privee IS NOT NULL AND kdf = ? ORDER BY rowid`, kdfMaitre)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return nil, nil, err
		}
		ids, blobs = append(ids, id), append(blobs, blob)
	}
	return ids, blobs, rows.Err()
}

// ReemballerCles reseals, within tx, the private keys sealed by master
// key ancien under nouveau (a change of master key) and returns their
// number. The keys themselves, their ids and signatures do not change.
func ReemballerCles(ctx context.Context, tx *sql.Tx, ancien, nouveau *chiffrement.Trousseau) (int, error) {
	ids, blobs, err := clesMaitre(ctx, tx)
	if err != nil {
		return 0, err
	}
	avant, err := aeadDe(ancien)
	if err != nil {
		return 0, err
	}
	apres, err := aeadDe(nouveau)
	if err != nil {
		return 0, err
	}
	for i, id := range ids {
		priv, err := ouvrirAvec(avant, id, blobs[i])
		if err != nil {
			return 0, err
		}
		nonce := make([]byte, apres.NonceSize(), apres.NonceSize()+ed25519.SeedSize+apres.Overhead())
		if _, err := rand.Read(nonce); err != nil {
			clear(priv)
			return 0, err
		}
		blob := apres.Seal(nonce, nonce, priv[:ed25519.SeedSize], []byte(id))
		clear(priv)
		if _, err := tx.ExecContext(ctx, `UPDATE cles_publication SET privee = ? WHERE id = ?`, blob, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// VerifierCles checks that every private key sealed by the master key
// opens with cles; returns their number.
func VerifierCles(ctx context.Context, tx *sql.Tx, cles *chiffrement.Trousseau) (int, error) {
	ids, blobs, err := clesMaitre(ctx, tx)
	if err != nil {
		return 0, err
	}
	aead, err := aeadDe(cles)
	if err != nil {
		return 0, err
	}
	for i, id := range ids {
		priv, err := ouvrirAvec(aead, id, blobs[i])
		if err != nil {
			return 0, err
		}
		clear(priv)
	}
	return len(ids), nil
}

// lirePublique validates a pasted Ed25519 public key and returns its id.
func lirePublique(publique string) (string, string, error) {
	publique = strings.Join(strings.Fields(publique), "")
	p, err := base64.StdEncoding.DecodeString(publique)
	if err != nil || len(p) != ed25519.PublicKeySize {
		return "", "", ErrClePublique
	}
	return signature.ID(p), publique, nil
}

// signerAvec opens the hub's key id (through the master key, or through a
// passphrase for a passphrase-encrypted key), signs charge and erases the
// key.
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

// CreerCle creates the first key, on the hub, sealed by the master key;
// ErrCleExiste if a key is active.
func CreerCle(ctx context.Context, d *app.Deps, u *app.Utilisateur) (Cle, error) {
	id, publique, blob, err := nouvelleCle(d)
	if err != nil {
		return Cle{}, err
	}
	return enregistrerPremiere(ctx, d, u, id, publique, blob, "publication.audit.key_created")
}

// declarerCle keeps the public key of an offline key, first key.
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

// insererCle keeps a key; blob, if it is not nil, is the seed sealed by
// the master key.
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

// Rotation describes the replacement of the active key. The new key is
// created on the hub (empty Publique) or offline (Publique). The old one
// signs it: the hub signs itself with a key it keeps (through its
// passphrase, PhraseAncienne, for a passphrase-encrypted key); otherwise
// a pasted signature of the relais-cle-v1 payload (Signature).
type Rotation struct {
	Publique                  string
	PhraseAncienne, Signature string
}

// tournerCle replaces the active key with a key signed by it.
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
		return Cle{}, ErrCleExiste // concurrent rotation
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

// journaliser writes a log line; an error is only noted.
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
