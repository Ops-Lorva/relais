// Package signature signe et vérifie les scripts et les paquets de
// l'agent : Ed25519 pur sur une charge canonique, clé privée chiffrée par
// phrase de passe (argon2id 64 Mio, t = 3, puis AES-256-GCM). Paquet pur,
// importé par le hub, l'agent et relais-sign : rien du hub ni de l'agent.
//
// Bouchon de la tâche 0 du jalon 5 : les charges sont le contrat
// (docs/protocole-agent.md) ; le reste est la tâche 1, et d'ici là rien
// ne se signe ni ne se vérifie.
package signature

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
)

// ErrNonImplemente : bouchon, tâche 1 du jalon 5.
var ErrNonImplemente = errors.New("signature: non implémenté")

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
	return nil, nil, ErrNonImplemente
}

// ID rend l'identifiant d'une clé publique : 16 hex de son SHA-256.
func ID(pub ed25519.PublicKey) string { return "" }

// Chiffrer scelle priv par phrase ; kdf décrit les paramètres
// (« argon2id$m=65536,t=3,p=<n>$<sel base64> »).
func Chiffrer(priv ed25519.PrivateKey, phrase string) (blob []byte, kdf string, err error) {
	return nil, "", ErrNonImplemente
}

// Dechiffrer ouvre un blob de Chiffrer ; erreur si la phrase est fausse.
func Dechiffrer(blob []byte, kdf, phrase string) (ed25519.PrivateKey, error) {
	return nil, ErrNonImplemente
}

// Signer rend la signature de charge en base64 standard.
func Signer(priv ed25519.PrivateKey, charge []byte) string { return "" }

// Verifier dit si sig (base64) signe charge avec pub (clé publique
// Ed25519 en base64). Bouchon : toujours faux, rien n'est accepté.
func Verifier(pub string, charge []byte, sig string) bool { return false }
