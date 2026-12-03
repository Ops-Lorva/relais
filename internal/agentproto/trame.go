package agentproto

import (
	"encoding/binary"
	"fmt"
)

// tailleEntete est la taille du numéro de canal en tête de chaque trame binaire.
const tailleEntete = 4

// EncoderTrame préfixe la charge du numéro de canal (4 octets big-endian).
func EncoderTrame(canal uint32, p []byte) []byte {
	b := make([]byte, tailleEntete+len(p))
	binary.BigEndian.PutUint32(b, canal)
	copy(b[tailleEntete:], p)
	return b
}

// DecoderTrame sépare le numéro de canal de la charge. La charge rendue
// partage la mémoire de b.
func DecoderTrame(b []byte) (canal uint32, p []byte, err error) {
	if len(b) < tailleEntete {
		return 0, nil, fmt.Errorf("agentproto: trame de %d octets, %d attendus au moins", len(b), tailleEntete)
	}
	return binary.BigEndian.Uint32(b), b[tailleEntete:], nil
}
