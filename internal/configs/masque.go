package configs

import (
	"regexp"
	"strings"
)

// Masque remplace un secret à l'affichage, dans la comparaison et dans
// l'export masqué.
const Masque = "●●●●"

// Masquage par motifs IOS (décision 3), mot par mot : après un mot-clé
// (password, secret, key, community, pre-shared-key, key-string, md5,
// sha, authentication-key, snmp-server user … auth/priv, snmp-server host
// … community), la valeur est masquée ; un type de chiffrement (0, 5, 6,
// 7, 8, 9) qui la précède reste visible. Dans le doute, on masque : un
// mot de trop masqué ne coûte qu'une ligne moins lisible.

var mots = regexp.MustCompile(`\S+`)

// motsCles : jamais pris pour une valeur, chacun a sa règle.
var motsCles = map[string]bool{
	"password": true, "secret": true, "password-encrypt": true, "key": true, "key-string": true,
	"authentication-key": true, "md5": true, "sha": true, "community": true, "pre-shared-key": true,
	"priv": true, "key-chain": true,
}

// chiffrements : algorithmes de « priv » (snmp-server user v3).
var chiffrements = map[string]bool{"des": true, "3des": true, "aes": true}

// Masquer masque les secrets de chaque ligne de la configuration.
func Masquer(config string) string {
	lignes := strings.Split(config, "\n")
	for i, l := range lignes {
		lignes[i] = MasquerLigne(l)
	}
	return strings.Join(lignes, "\n")
}

// MasquerLigne masque les secrets d'une ligne de configuration IOS.
func MasquerLigne(ligne string) string {
	pos := mots.FindAllStringIndex(ligne, -1)
	if len(pos) == 0 {
		return ligne
	}
	tok := make([]string, len(pos))
	for i, p := range pos {
		tok[i] = strings.ToLower(ligne[p[0]:p[1]])
	}
	n := len(tok)
	masque := make([]bool, n)
	// valeur masque la valeur qui commence en j, après un éventuel type
	// de chiffrement ; un mot-clé n'est jamais une valeur.
	valeur := func(j int) {
		if j < n && estType(tok[j]) && j+1 < n {
			j++
		}
		if j < n && !motsCles[tok[j]] {
			masque[j] = true
		}
	}
	// snmp-server host <adresse> [informs|traps] [version 1|2c] <communauté>
	if n >= 4 && tok[0] == "snmp-server" && tok[1] == "host" {
		j := 3
		if tok[j] == "informs" || tok[j] == "traps" {
			j++
		}
		switch {
		case j < n && tok[j] == "version":
			if j+2 < n && tok[j+1] != "3" {
				masque[j+2] = true
			}
		case j < n:
			masque[j] = true
		}
	}
	for i := 0; i < n; i++ {
		if masque[i] {
			continue
		}
		suivant := func(k int) string {
			if i+k < n {
				return tok[i+k]
			}
			return ""
		}
		switch tok[i] {
		case "password", "secret":
			switch {
			case suivant(1) == "encryption": // password encryption aes
			case suivant(1) == "level":
				valeur(i + 3)
			default:
				valeur(i + 1)
			}
		case "password-encrypt", "key-string", "community":
			valeur(i + 1)
		case "key":
			switch {
			case suivant(1) == "chain":
			case suivant(1) == "config-key": // clé maître : key config-key [password-encrypt|password-encryption|1] <clé>
				j := i + 2
				if j < n && (tok[j] == "password-encrypt" || tok[j] == "password-encryption" || tok[j] == "1") {
					j++
				}
				valeur(j)
			case i == 0 && n == 2 && chiffres(tok[1]): // key <n> d'une key chain
			case i == 1 && tok[0] == "crypto": // crypto key …
			default:
				valeur(i + 1)
			}
		case "authentication-key":
			// ntp authentication-key <n> md5 <valeur> : md5 s'en charge.
			if h := suivant(2); h != "md5" && h != "sha" {
				valeur(i + 1)
			}
		case "md5", "sha":
			valeur(i + 1)
		case "priv":
			if chiffrements[suivant(1)] {
				j := i + 2
				if j < n && (tok[j] == "128" || tok[j] == "192" || tok[j] == "256") {
					j++
				}
				valeur(j)
			}
		case "pre-shared-key":
			j := i + 1
			if j < n && (tok[j] == "local" || tok[j] == "remote") {
				j++
			}
			// pre-shared-key address … key <valeur> : key s'en charge.
			if j < n && tok[j] != "address" && tok[j] != "hostname" {
				valeur(j)
			}
		}
	}
	var b strings.Builder
	fin := 0
	for i, p := range pos {
		if !masque[i] {
			continue
		}
		b.WriteString(ligne[fin:p[0]])
		b.WriteString(Masque)
		fin = p[1]
	}
	if fin == 0 {
		return ligne
	}
	b.WriteString(ligne[fin:])
	return b.String()
}

// estType : type de chiffrement IOS devant une valeur.
func estType(s string) bool {
	switch s {
	case "0", "5", "6", "7", "8", "9":
		return true
	}
	return false
}

func chiffres(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
