package agentproto

import (
	"encoding/binary"
	"fmt"
)

// tailleEntete is the size of the channel number at the head of each
// binary frame.
const tailleEntete = 4

// EncoderTrame prefixes the payload with the channel number (4 bytes
// big-endian).
func EncoderTrame(canal uint32, p []byte) []byte {
	b := make([]byte, tailleEntete+len(p))
	binary.BigEndian.PutUint32(b, canal)
	copy(b[tailleEntete:], p)
	return b
}

// DecoderTrame separates the channel number from the payload. The payload
// returned shares b's memory.
func DecoderTrame(b []byte) (canal uint32, p []byte, err error) {
	if len(b) < tailleEntete {
		return 0, nil, fmt.Errorf("agentproto: trame de %d octets, %d attendus au moins", len(b), tailleEntete)
	}
	return binary.BigEndian.Uint32(b), b[tailleEntete:], nil
}
