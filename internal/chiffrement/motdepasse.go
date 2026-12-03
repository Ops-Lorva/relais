package chiffrement

import (
	"crypto/rand"
	"strings"
)

const alphabetMotDePasse = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// MotDePasseAleatoire rend n caractères [A-Za-z0-9] tirés sans biais
// (mot de passe Wi-Fi proposé par l'assistant et par les réglages).
func MotDePasseAleatoire(n int) (string, error) {
	var b strings.Builder
	octet := make([]byte, 1)
	for b.Len() < n {
		if _, err := rand.Read(octet); err != nil {
			return "", err
		}
		if octet[0] < 248 { // 248 = 4 × 62
			b.WriteByte(alphabetMotDePasse[int(octet[0])%len(alphabetMotDePasse)])
		}
	}
	return b.String(), nil
}
