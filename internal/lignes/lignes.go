// Package lignes analyse les lignes structurées que les scripts écrivent
// sur leur sortie (jalon 6, décision 1) : « @<type> clé=valeur … », une
// valeur entre guillemets si elle contient des espaces, « \" » et « \\ »
// pour échapper. L'agent les retire de la sortie lisible et les transmet
// au hub (execution.donnees). Paquet pur, partagé par le hub et l'agent :
// il n'importe rien du projet. Référence : docs/en/scripts.md, « What the
// script returns ».
package lignes

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Types de lignes (décision 1).
const (
	TypeEquipement = "equipement"
	TypeInterface  = "interface"
	TypeVLAN       = "vlan"
	TypeVoisin     = "voisin"
	TypeStockage   = "stockage"
	TypeFichier    = "fichier"
	TypeAlerte     = "alerte"
)

// Bornes d'une ligne et d'une exécution.
const (
	TailleValeurMax = 1 << 10 // octets d'une valeur
	ChampsMax       = 32      // champs d'une ligne, clés inconnues comprises
	// TailleLigneMax : au-delà, la ligne n'est pas lue.
	TailleLigneMax = ChampsMax * (TailleValeurMax + 64)
	// ParExecutionMax : lignes gardées par exécution ; les suivantes sont
	// ignorées et comptées.
	ParExecutionMax = 10000
)

// cles : clés reconnues par type ; une clé inconnue est écartée.
var cles = map[string][]string{
	TypeEquipement: {"serie", "nom", "modele", "version", "plateforme", "rommon", "adresse", "mode"},
	TypeInterface:  {"nom", "etat", "mode", "vlan", "poe", "description"},
	TypeVLAN:       {"id", "nom"},
	TypeVoisin:     {"nom", "modele", "adresse", "port_local", "port_distant", "protocole"},
	TypeStockage:   {"fs", "total", "libre"},
	TypeFichier:    {"fs", "nom", "taille", "etat"},
	TypeAlerte:     {"niveau", "message"},
}

// Valeurs permises des champs à liste fermée.
var (
	Modes = []string{"install", "bundle"}              // equipement.mode
	Etats = []string{"en_service", "inactif", "autre"} // fichier.etat
)

// Ligne est une ligne structurée analysée. Champs ne porte que les clés
// reconnues pour Type ; les valeurs sont du texte brut, jamais du HTML :
// qui les affiche les échappe.
type Ligne struct {
	Type   string            `json:"type"`
	Champs map[string]string `json:"champs"`
}

// typeDe rend le type annoncé par « @<type> » en tête de s, "" sinon.
func typeDe(s string) string {
	reste, ok := strings.CutPrefix(s, "@")
	if !ok {
		return ""
	}
	t, _, _ := strings.Cut(reste, " ")
	t, _, _ = strings.Cut(t, "\t")
	if _, connu := cles[t]; !connu {
		return ""
	}
	return t
}

// EstDonnee dit si s annonce une ligne structurée (« @<type> » d'un type
// connu), bien formée ou non : l'agent la retire alors de la sortie
// lisible. « @etape » n'en est pas une.
func EstDonnee(s string) bool { return typeDe(s) != "" }

// Analyser lit une ligne structurée. Faux si elle est mal formée :
// type inconnu, guillemet non fermé, échappement inconnu, clé sans valeur
// ou en double, caractère de contrôle, UTF-8 invalide, valeur de plus de
// TailleValeurMax, plus de ChampsMax champs, ou valeur hors de sa liste
// (mode, etat) ou non numérique (vlan.id, tailles).
func Analyser(s string) (Ligne, bool) {
	if len(s) > TailleLigneMax || !utf8.ValidString(s) {
		return Ligne{}, false
	}
	t := typeDe(s)
	if t == "" {
		return Ligne{}, false
	}
	reste := s[1+len(t):]
	l := Ligne{Type: t, Champs: map[string]string{}}
	vues := map[string]bool{}
	for {
		reste = strings.TrimLeft(reste, " \t")
		if reste == "" {
			break
		}
		if len(vues) >= ChampsMax {
			return Ligne{}, false
		}
		cle, valeur, apres, ok := champ(reste)
		if !ok || vues[cle] {
			return Ligne{}, false
		}
		vues[cle] = true
		reste = apres
		if slices.Contains(cles[t], cle) {
			l.Champs[cle] = valeur
		}
	}
	if !valide(l) {
		return Ligne{}, false
	}
	return l, true
}

// champ lit « clé=valeur » en tête de s et rend le reste.
func champ(s string) (cle, valeur, reste string, ok bool) {
	i := strings.IndexByte(s, '=')
	if i <= 0 || !cleValide(s[:i]) {
		return "", "", "", false
	}
	cle, s = s[:i], s[i+1:]
	var b strings.Builder
	if strings.HasPrefix(s, `"`) {
		j := 1
		for ; ; j++ {
			if j >= len(s) {
				return "", "", "", false // guillemet non fermé
			}
			c := s[j]
			if c == '"' {
				break
			}
			if c == '\\' {
				if j+1 >= len(s) || (s[j+1] != '"' && s[j+1] != '\\') {
					return "", "", "", false
				}
				j++
				c = s[j]
			}
			b.WriteByte(c)
		}
		reste = s[j+1:]
		if reste != "" && reste[0] != ' ' && reste[0] != '\t' {
			return "", "", "", false
		}
	} else {
		j := strings.IndexAny(s, " \t")
		if j < 0 {
			j = len(s)
		}
		if strings.ContainsRune(s[:j], '"') {
			return "", "", "", false
		}
		b.WriteString(s[:j])
		reste = s[j:]
	}
	valeur = b.String()
	if len(valeur) > TailleValeurMax || strings.ContainsFunc(valeur, controle) {
		return "", "", "", false
	}
	return cle, valeur, reste, true
}

// cleValide : minuscules, chiffres et « _ », une lettre d'abord, 32 au plus.
func cleValide(k string) bool {
	if len(k) > 32 || k[0] < 'a' || k[0] > 'z' {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func controle(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }

// valide vérifie les valeurs à liste fermée et les nombres.
func valide(l Ligne) bool {
	entier := func(k string, min, max int64) bool {
		v, present := l.Champs[k]
		if !present || v == "" {
			return true
		}
		n, err := strconv.ParseInt(v, 10, 64)
		return err == nil && n >= min && n <= max
	}
	dans := func(k string, liste []string) bool {
		v, present := l.Champs[k]
		return !present || v == "" || slices.Contains(liste, v)
	}
	const tailleMax = 1 << 50
	switch l.Type {
	case TypeVLAN:
		return entier("id", 1, 4094)
	case TypeStockage:
		return entier("total", 0, tailleMax) && entier("libre", 0, tailleMax)
	case TypeFichier:
		return entier("taille", 0, tailleMax) && dans("etat", Etats)
	case TypeEquipement:
		return dans("mode", Modes)
	}
	return true
}
