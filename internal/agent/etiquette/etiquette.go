// Package etiquette produit l'étiquette imprimable du boîtier (PDF : nom,
// Wi‑Fi de gestion, QR pour s'y joindre, adresse de la page web, empreinte
// du certificat) et le certificat de la page web servie sur eth0.
package etiquette

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// AdresseWifi est l'adresse de la page web sur le Wi‑Fi de gestion.
const AdresseWifi = "http://10.42.0.1"

// Etiquette est le contenu imprimé.
type Etiquette struct {
	Nom        string // nom du boîtier
	SSID       string // Wi‑Fi de gestion
	MotDePasse string
	Adresse    string // AdresseWifi
	Empreinte  string // GroupesEmpreinte du certificat ; vide : ligne omise
}

// textesEtiquette sont les libellés imprimés, par langue.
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

// Langues rend les langues de l'étiquette.
func Langues() []string { return []string{"fr", "en", "es"} }

// TexteQRWifi rend le texte du QR qui fait rejoindre un Wi‑Fi WPA :
// \ ; , : et " sont échappés.
func TexteQRWifi(ssid, mdp string) string {
	return "WIFI:T:WPA;S:" + echapperWifi(ssid) + ";P:" + echapperWifi(mdp) + ";;"
}

var echappementWifi = strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)

func echapperWifi(s string) string { return echappementWifi.Replace(s) }

// GroupesEmpreinte rend l'empreinte SHA-256 d'un certificat (DER) en
// quatre groupes de seize chiffres hexadécimaux, à comparer à celle que
// montre le navigateur.
func GroupesEmpreinte(der []byte) string {
	h := fmt.Sprintf("%X", sha256.Sum256(der))
	return h[0:16] + " " + h[16:32] + " " + h[32:48] + " " + h[48:64]
}
