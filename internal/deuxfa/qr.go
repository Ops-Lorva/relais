package deuxfa

import "rsc.io/qr"

// QR returns the text's QR code as PNG (medium error correction).
func QR(texte string) ([]byte, error) {
	c, err := qr.Encode(texte, qr.M)
	if err != nil {
		return nil, err
	}
	c.Scale = 4
	return c.PNG(), nil
}
