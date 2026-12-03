package deuxfa

import "rsc.io/qr"

// QR rend le QR code du texte en PNG (correction d'erreur moyenne).
func QR(texte string) ([]byte, error) {
	c, err := qr.Encode(texte, qr.M)
	if err != nil {
		return nil, err
	}
	c.Scale = 4
	return c.PNG(), nil
}
