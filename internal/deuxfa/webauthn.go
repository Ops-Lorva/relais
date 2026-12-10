package deuxfa

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/Ops-Lorva/relais/internal/app"
)

// dureeDefi is the validity of a WebAuthn challenge; it only serves once.
const dureeDefi = 5 * time.Minute

// WebAuthn errors.
var (
	// ErrDefiInconnu: challenge absent, expired, already used or of another
	// usage.
	ErrDefiInconnu = errors.New("défi WebAuthn inconnu")
	// ErrPasskeyRefusee: authenticator response refused (signature, origin,
	// RP ID, counter, unknown or removed passkey, inactive account).
	ErrPasskeyRefusee = errors.New("passkey refusée")
)

// WebAuthn registers and verifies the hub's passkeys.
type WebAuthn struct {
	w *webauthn.WebAuthn
}

// NouveauWebAuthn returns the hub's WebAuthn service, or nil, nil if the
// RP ID is empty (passkeys disabled). The accepted origin is the public
// URL, failing that https://<RP ID>.
func NouveauWebAuthn(cfg app.Config) (*WebAuthn, error) {
	if cfg.RPID == "" {
		return nil, nil
	}
	origine := strings.TrimSuffix(cfg.URLPublique, "/")
	if origine == "" {
		origine = "https://" + cfg.RPID
	}
	w, err := webauthn.New(&webauthn.Config{
		RPID:          cfg.RPID,
		RPDisplayName: "Relais",
		RPOrigins:     []string{origine},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationPreferred,
		},
		AttestationPreference: protocol.PreferNoAttestation,
	})
	if err != nil {
		return nil, err
	}
	return &WebAuthn{w: w}, nil
}

// compte is a user as seen by the WebAuthn library. Its WebAuthn
// identifier (user handle) is its id on 8 bytes.
type compte struct {
	id         int64
	nom, email string
	cles       []webauthn.Credential
}

func (c *compte) WebAuthnID() []byte                         { return identifiantWebAuthn(c.id) }
func (c *compte) WebAuthnName() string                       { return c.email }
func (c *compte) WebAuthnDisplayName() string                { return c.nom }
func (c *compte) WebAuthnCredentials() []webauthn.Credential { return c.cles }

func identifiantWebAuthn(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) }

// chargerCompte reads an active account and its active passkeys; ErrPasskeyRefusee
// if it does not exist or is disabled.
func chargerCompte(ctx context.Context, d *app.Deps, id int64) (*compte, error) {
	c := &compte{id: id}
	err := d.DB.QueryRowContext(ctx, `SELECT nom, email FROM utilisateurs WHERE id = ? AND actif = 1`, id).Scan(&c.nom, &c.email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPasskeyRefusee
	}
	if err != nil {
		return nil, err
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT credential_id, cle_publique, IFNULL(aaguid, x''), compteur, IFNULL(transports, ''), IFNULL(drapeaux, 0)
		FROM passkeys WHERE utilisateur_id = ? AND retiree_le IS NULL ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k webauthn.Credential
		var compteur int64
		var transports string
		var drapeaux int64
		if err := rows.Scan(&k.ID, &k.PublicKey, &k.Authenticator.AAGUID, &compteur, &transports, &drapeaux); err != nil {
			return nil, err
		}
		k.Authenticator.SignCount = uint32(compteur)
		k.Flags = webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(drapeaux))
		for _, t := range strings.Fields(transports) {
			k.Transport = append(k.Transport, protocol.AuthenticatorTransport(t))
		}
		c.cles = append(c.cles, k)
	}
	return c, rows.Err()
}

func (c *compte) descripteurs() []protocol.CredentialDescriptor {
	var l []protocol.CredentialDescriptor
	for i := range c.cles {
		l = append(l, c.cles[i].Descriptor())
	}
	return l
}

// garderDefi records a challenge and returns its identifier (the
// challenge itself).
func garderDefi(ctx context.Context, d *app.Deps, s *webauthn.SessionData, utilisateurID *int64, sessionHash, usage string) (string, error) {
	donnees, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	maintenant := time.Now()
	var sh any
	if sessionHash != "" {
		sh = sessionHash
	}
	_, err = d.DB.ExecContext(ctx, `INSERT INTO defis_webauthn (id, utilisateur_id, session_hash, usage, donnees, cree_le, expire_le)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, s.Challenge, utilisateurID, sh, usage, string(donnees), maintenant.Unix(), maintenant.Add(dureeDefi).Unix())
	return s.Challenge, err
}

// consommerDefi marks the challenge used and returns its session and its
// user; ErrDefiInconnu if it is not valid for this session and one of the
// usages. An attempt from another session or for another usage does not
// consume the challenge.
func consommerDefi(ctx context.Context, d *app.Deps, sessionHash, defi string, usages ...string) (webauthn.SessionData, sql.NullInt64, error) {
	var s webauthn.SessionData
	var uid sql.NullInt64
	var usage, donnees string
	maintenant := time.Now().Unix()
	err := d.DB.QueryRowContext(ctx, `UPDATE defis_webauthn SET utilise_le = ?
		WHERE id = ? AND utilise_le IS NULL AND expire_le > ? AND IFNULL(session_hash, '') = ?
		AND usage IN (SELECT value FROM json_each(?)) RETURNING utilisateur_id, usage, donnees`,
		maintenant, defi, maintenant, sessionHash, jsonListe(usages)).Scan(&uid, &usage, &donnees)
	if errors.Is(err, sql.ErrNoRows) {
		return s, uid, ErrDefiInconnu
	}
	if err != nil {
		return s, uid, err
	}
	return s, uid, json.Unmarshal([]byte(donnees), &s)
}

func jsonListe(l []string) string {
	b, _ := json.Marshal(l)
	return string(b)
}

// CommencerInscription prepares the registration of a passkey for u:
// returns the options to pass to navigator.credentials.create (JSON) and
// the challenge. Resident passkey and "preferred" verification; the
// account's passkeys are excluded.
func (w *WebAuthn) CommencerInscription(ctx context.Context, d *app.Deps, u *app.Utilisateur, sessionHash string) (options []byte, defi string, err error) {
	c, err := chargerCompte(ctx, d, u.ID)
	if err != nil {
		return nil, "", err
	}
	creation, s, err := w.w.BeginRegistration(c, webauthn.WithExclusions(c.descripteurs()))
	if err != nil {
		return nil, "", err
	}
	if options, err = json.Marshal(creation); err != nil {
		return nil, "", err
	}
	defi, err = garderDefi(ctx, d, s, &u.ID, sessionHash, "inscription")
	return options, defi, err
}

// TerminerInscription verifies the authenticator's response to the
// challenge, opened by CommencerInscription from the same session, and
// records the passkey under the given name; ErrDefiInconnu or
// ErrPasskeyRefusee otherwise.
func (w *WebAuthn) TerminerInscription(ctx context.Context, d *app.Deps, u *app.Utilisateur, sessionHash, defi, nom string, reponse []byte) error {
	if sessionHash == "" {
		return ErrDefiInconnu
	}
	s, uid, err := consommerDefi(ctx, d, sessionHash, defi, "inscription")
	if err != nil {
		return err
	}
	if !uid.Valid || uid.Int64 != u.ID {
		return ErrDefiInconnu
	}
	c, err := chargerCompte(ctx, d, u.ID)
	if err != nil {
		return err
	}
	analyse, err := protocol.ParseCredentialCreationResponseBytes(reponse)
	if err != nil {
		return fmt.Errorf("%w : %v", ErrPasskeyRefusee, err)
	}
	k, err := w.w.CreateCredential(c, s, analyse)
	if err != nil {
		return fmt.Errorf("%w : %v", ErrPasskeyRefusee, err)
	}
	var transports []string
	for _, t := range k.Transport {
		transports = append(transports, string(t))
	}
	if nom = strings.TrimSpace(nom); nom == "" {
		nom = "Passkey"
	}
	_, err = d.DB.ExecContext(ctx, `INSERT INTO passkeys (utilisateur_id, nom, credential_id, cle_publique, aaguid, compteur, transports, drapeaux, cree_le)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, u.ID, nom, k.ID, k.PublicKey, k.Authenticator.AAGUID, int64(k.Authenticator.SignCount),
		strings.Join(transports, " "), int64(k.Flags.ProtocolValue()), time.Now().Unix())
	return err
}

// CommencerConnexion prepares a passkey verification: returns the options
// to pass to navigator.credentials.get (JSON) and the challenge. With
// utilisateurID nil, the login is discoverable (passkey alone) and
// requires user verification. usage is "connexion" or "elevation". The
// challenge is bound to session sessionHash (empty for a login without a
// session): only TerminerConnexion with the same session and the same
// usage accepts it.
func (w *WebAuthn) CommencerConnexion(ctx context.Context, d *app.Deps, utilisateurID *int64, sessionHash, usage string) (options []byte, defi string, err error) {
	if usage != "connexion" && usage != "elevation" {
		return nil, "", fmt.Errorf("usage WebAuthn %q", usage)
	}
	var assertion *protocol.CredentialAssertion
	var s *webauthn.SessionData
	if utilisateurID == nil {
		assertion, s, err = w.w.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	} else {
		var c *compte
		if c, err = chargerCompte(ctx, d, *utilisateurID); err != nil {
			return nil, "", err
		}
		assertion, s, err = w.w.BeginLogin(c)
	}
	if err != nil {
		return nil, "", err
	}
	if options, err = json.Marshal(assertion); err != nil {
		return nil, "", err
	}
	defi, err = garderDefi(ctx, d, s, utilisateurID, sessionHash, usage)
	return options, defi, err
}

// TerminerConnexion verifies the authenticator's response to the
// challenge, opened from the same session and for the same usage, and
// returns the user. The challenge only serves once; a counter that does
// not progress (cloned authenticator) is refused; the passkey's counter
// and date of use are updated.
func (w *WebAuthn) TerminerConnexion(ctx context.Context, d *app.Deps, sessionHash, usage, defi string, reponse []byte) (utilisateurID int64, err error) {
	if usage != "connexion" && usage != "elevation" {
		return 0, ErrDefiInconnu
	}
	s, uid, err := consommerDefi(ctx, d, sessionHash, defi, usage)
	if err != nil {
		return 0, err
	}
	analyse, err := protocol.ParseCredentialRequestResponseBytes(reponse)
	if err != nil {
		return 0, fmt.Errorf("%w : %v", ErrPasskeyRefusee, err)
	}
	var c *compte
	var k *webauthn.Credential
	if uid.Valid {
		if c, err = chargerCompte(ctx, d, uid.Int64); err != nil {
			return 0, err
		}
		k, err = w.w.ValidateLogin(c, s, analyse)
	} else {
		var trouve webauthn.User
		trouve, k, err = w.w.ValidatePasskeyLogin(func(_, userHandle []byte) (webauthn.User, error) {
			if len(userHandle) != 8 {
				return nil, ErrPasskeyRefusee
			}
			return chargerCompte(ctx, d, int64(binary.BigEndian.Uint64(userHandle)))
		}, s, analyse)
		if err == nil {
			c = trouve.(*compte)
		}
	}
	if err != nil {
		if errors.Is(err, ErrPasskeyRefusee) {
			return 0, err
		}
		return 0, fmt.Errorf("%w : %v", ErrPasskeyRefusee, err)
	}
	if k.Authenticator.CloneWarning {
		return 0, fmt.Errorf("%w : compteur sans progression", ErrPasskeyRefusee)
	}
	// The condition on the counter rules out a second simultaneous login with
	// the same value.
	res, err := d.DB.ExecContext(ctx, `UPDATE passkeys SET compteur = ?, drapeaux = ?, utilisee_le = ?
		WHERE credential_id = ? AND utilisateur_id = ? AND retiree_le IS NULL AND (compteur < ? OR compteur = 0)`,
		int64(k.Authenticator.SignCount), int64(k.Flags.ProtocolValue()), time.Now().Unix(), k.ID, c.id, int64(k.Authenticator.SignCount))
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return 0, ErrPasskeyRefusee
	}
	return c.id, nil
}
