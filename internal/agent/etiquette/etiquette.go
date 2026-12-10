// Package etiquette produces the box's printable label (PDF: name,
// management Wi‑Fi, QR code to join it, address of the web page,
// fingerprint of the certificate) and the certificate of the web page
// served on eth0.
package etiquette

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// AdresseWifi is the address of the web page on the management Wi‑Fi.
const AdresseWifi = "http://10.42.0.1"

// Etiquette is the printed content.
type Etiquette struct {
	Nom        string // box name
	SSID       string // management Wi‑Fi
	MotDePasse string
	Adresse    string // AdresseWifi
	Empreinte  string // GroupesEmpreinte of the certificate; empty: line omitted
}

// textesEtiquette are the printed labels, per language.
type textesEtiquette struct {
	wifi, motDePasse, scanner, page, empreinte string
}

var textes = map[string]textesEtiquette{
	"fr": {wifi: "Wi‑Fi du boîtier", motDePasse: "Mot de passe", scanner: "Scannez pour rejoindre le Wi‑Fi",
		page: "Page du boîtier", empreinte: "Empreinte du certificat (SHA-256)"},
	"en": {wifi: "Device Wi‑Fi", motDePasse: "Password", scanner: "Scan to join the Wi‑Fi",
		page: "Device page", empreinte: "Certificate fingerprint (SHA-256)"},
	"es": {wifi: "Wi‑Fi del equipo", motDePasse: "Contraseña", scanner: "Escanee para unirse al Wi‑Fi",
		page: "Página del equipo", empreinte: "Huella del certificado (SHA-256)"},
}

// Langues returns the label's languages.
func Langues() []string { return []string{"fr", "en", "es"} }

// TexteQRWifi returns the text of the QR code that joins a WPA Wi‑Fi:
// \ ; , : and " are escaped.
func TexteQRWifi(ssid, mdp string) string {
	return "WIFI:T:WPA;S:" + echapperWifi(ssid) + ";P:" + echapperWifi(mdp) + ";;"
}

var echappementWifi = strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)

func echapperWifi(s string) string { return echappementWifi.Replace(s) }

// GroupesEmpreinte returns the SHA-256 fingerprint of a certificate (DER)
// in four groups of sixteen hexadecimal digits, to compare with the one
// the browser shows.
func GroupesEmpreinte(der []byte) string {
	h := fmt.Sprintf("%X", sha256.Sum256(der))
	return h[0:16] + " " + h[16:32] + " " + h[32:48] + " " + h[48:64]
}
