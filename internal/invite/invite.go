// Package invite lit le nom d'hôte d'un équipement sur son invite IOS
// (« sw-acces-01> », « sw-acces-01# », « sw(config-if)# »). Il sert à
// l'agent (sonde d'une console libre) et au hub (flux d'une console ou
// d'une session SSH ouverte). Un nom lu ne déclare rien : il nomme la
// connexion et les fichiers de configuration, rien de plus.
package invite

import (
	"bytes"
	"regexp"
	"strings"
)

// TailleNom borne un nom d'hôte (une étiquette DNS).
const TailleNom = 63

var (
	// motifInvite : nom, mode de configuration facultatif, « > » ou « # »,
	// rien après sauf des blancs. Une sortie de commande ne s'y prend pas :
	// seule la dernière ligne est lue, et elle doit finir sur l'invite.
	motifInvite = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]{0,62})(\([a-z-]+\))?[>#]\s*$`)
	motifNom    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
)

// Lire rend le nom d'hôte porté par la dernière ligne non vide de b (fins
// de ligne \n ou \r), si cette ligne est une invite IOS ; ok faux sinon
// (demande d'identifiant, ROMMON, shell Unix, texte après l'invite, octet
// de contrôle, nom de plus de 63 caractères ou hors [A-Za-z0-9._-]).
func Lire(b []byte) (nom string, ok bool) {
	for fin := len(b); fin > 0; {
		debut := bytes.LastIndexAny(b[:fin], "\r\n") + 1
		ligne := b[debut:fin]
		fin = debut - 1
		if len(bytes.TrimSpace(ligne)) == 0 {
			continue
		}
		m := motifInvite.FindSubmatch(ligne)
		if m == nil {
			return "", false
		}
		return string(m[1]), true
	}
	return "", false
}

// Propre rend s sans blancs autour s'il est un nom d'hôte admis (mêmes
// caractères et même borne que Lire, premier caractère alphanumérique) ;
// ok faux sinon. Un nom propre se met tel quel dans un nom de fichier.
func Propre(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !motifNom.MatchString(s) {
		return "", false
	}
	return s, true
}
