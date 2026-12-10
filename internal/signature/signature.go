// Package signature signs and verifies the scripts and the agent's
// packages: pure Ed25519 over a canonical payload, private key encrypted
// by passphrase (argon2id 64 MiB, t = 3, then AES-256-GCM). Pure package,
// imported by the hub, the agent and relais-sign: nothing from the hub or
// the agent.
//
// The payloads are the contract of docs/protocole-agent.md (§ 14).
package signature

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// ChargeScript returns the signed payload of a script version:
// "relais-script-v1\n<slug>\n<version>\n<sha256 hex de l'archive>\n".
func ChargeScript(slug, version string, sha256 []byte) []byte {
	return []byte("relais-script-v1\n" + slug + "\n" + version + "\n" + hex.EncodeToString(sha256) + "\n")
}

// ChargeAgent returns the signed payload of an agent package:
// "relais-agent-v1\n<version>\n<arch>\n<sha256 hex du .deb>\n".
func ChargeAgent(version, arch string, sha256 []byte) []byte {
	return []byte("relais-agent-v1\n" + version + "\n" + arch + "\n" + hex.EncodeToString(sha256) + "\n")
}

// ChargeCle returns the payload of a rotation: the new key (id, public in
// base64) signed by a trusted key:
// "relais-cle-v1\n<id>\n<publique>\n".
func ChargeCle(id, publique string) []byte {
	return []byte("relais-cle-v1\n" + id + "\n" + publique + "\n")
}

// Generer draws an Ed25519 key pair.
func Generer() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// ID returns the identifier of a public key: 16 hex of its SHA-256.
func ID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

// Signer returns the signature of charge in standard base64; empty if
// priv is not an Ed25519 private key.
func Signer(priv ed25519.PrivateKey, charge []byte) string {
	if len(priv) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, charge))
}

// Verifier says whether sig (base64) signs charge with pub (Ed25519
// public key in base64). Any malformed input is a refusal.
func Verifier(pub string, charge []byte, sig string) bool {
	p, err := base64.StdEncoding.DecodeString(pub)
	if err != nil || len(p) != ed25519.PublicKeySize {
		return false
	}
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(s) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(p, charge, s)
}
