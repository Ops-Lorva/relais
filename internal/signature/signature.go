// Package signature signe et vérifie les scripts et les paquets de
// l'agent : Ed25519 pur sur une charge canonique, clé privée chiffrée par
// phrase de passe (argon2id 64 Mio, t = 3, puis AES-256-GCM). Paquet pur,
// importé par le hub, l'agent et relais-sign : rien du hub ni de l'agent.
//
// Les charges sont le contrat de docs/protocole-agent.md (§ 14).
package signature

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// ChargeScript rend la charge signée d'une version de script :
// "relais-script-v1\n<slug>\n<version>\n<sha256 hex de l'archive>\n".
func ChargeScript(slug, version string, sha256 []byte) []byte {
	return []byte("relais-script-v1\n" + slug + "\n" + version + "\n" + hex.EncodeToString(sha256) + "\n")
}

// ChargeAgent rend la charge signée d'un paquet de l'agent :
// "relais-agent-v1\n<version>\n<arch>\n<sha256 hex du .deb>\n".
func ChargeAgent(version, arch string, sha256 []byte) []byte {
	return []byte("relais-agent-v1\n" + version + "\n" + arch + "\n" + hex.EncodeToString(sha256) + "\n")
}

// ChargeCle rend la charge d'une rotation : la nouvelle clé (id, publique
// en base64) signée par une clé de confiance :
// "relais-cle-v1\n<id>\n<publique>\n".
func ChargeCle(id, publique string) []byte {
	return []byte("relais-cle-v1\n" + id + "\n" + publique + "\n")
}

// Generer tire une paire de clés Ed25519.
func Generer() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// ID rend l'identifiant d'une clé publique : 16 hex de son SHA-256.
func ID(pub ed25519.PublicKey) string {
	h := sha256.Sum256(pub)
	return hex.EncodeToString(h[:8])
}

// Signer rend la signature de charge en base64 standard ; vide si priv
// n'est pas une clé privée Ed25519.
func Signer(priv ed25519.PrivateKey, charge []byte) string {
	if len(priv) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, charge))
}

// Verifier dit si sig (base64) signe charge avec pub (clé publique
// Ed25519 en base64). Toute entrée mal formée est un refus.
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
