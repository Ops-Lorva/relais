// Package lignes parses the structured lines the scripts write on their
// output (milestone 6, decision 1): "@<type> key=value …", a value in
// quotes if it contains spaces, "\"" and "\\" to escape. The agent
// removes them from the readable output and passes them to the hub
// (execution.donnees). Pure package, shared by the hub and the agent: it
// imports nothing from the project. Reference: docs/en/scripts.md, "What
// the script returns".
package lignes

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Line types (decision 1).
const (
	TypeEquipement = "equipement"
	TypeInterface  = "interface"
	TypeVLAN       = "vlan"
	TypeVoisin     = "voisin"
	TypeStockage   = "stockage"
	TypeFichier    = "fichier"
	TypeAlerte     = "alerte"
)

// Bounds of a line and of an execution.
const (
	TailleValeurMax = 1 << 10 // bytes of a value
	ChampsMax       = 32      // fields of a line, unknown keys included
	// TailleLigneMax: beyond it, the line is not read.
	TailleLigneMax = ChampsMax * (TailleValeurMax + 64)
	// ParExecutionMax: lines kept per execution; the following ones are
	// ignored and counted.
	ParExecutionMax = 10000
)

// cles: keys recognised per type; an unknown key is set aside.
var cles = map[string][]string{
	TypeEquipement: {"serie", "nom", "modele", "version", "plateforme", "rommon", "adresse", "mode"},
	TypeInterface:  {"nom", "etat", "mode", "vlan", "poe", "description"},
	TypeVLAN:       {"id", "nom"},
	TypeVoisin:     {"nom", "modele", "adresse", "port_local", "port_distant", "protocole"},
	TypeStockage:   {"fs", "total", "libre"},
	TypeFichier:    {"fs", "nom", "taille", "etat"},
	TypeAlerte:     {"niveau", "message"},
}

// Allowed values of the closed-list fields.
var (
	Modes = []string{"install", "bundle"}              // equipement.mode
	Etats = []string{"en_service", "inactif", "autre"} // fichier.etat
)

// Ligne is a parsed structured line. Champs only carries the keys
// recognised for Type; the values are raw text, never HTML: whoever
// displays them escapes them.
type Ligne struct {
	Type   string            `json:"type"`
	Champs map[string]string `json:"champs"`
}

// typeDe returns the type announced by "@<type>" at the start of s, ""
// otherwise.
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

// EstDonnee says whether s announces a structured line ("@<type>" of a
// known type), well-formed or not: the agent then removes it from the
// readable output. "@etape" is not one.
func EstDonnee(s string) bool { return typeDe(s) != "" }

// Analyser reads a structured line. False if it is malformed: unknown
// type, unclosed quote, unknown escape, key without a value or
// duplicated, control character, invalid UTF-8, value longer than
// TailleValeurMax, more than ChampsMax fields, or value outside its list
// (mode, etat) or non-numeric (vlan.id, sizes).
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

// champ reads "key=value" at the start of s and returns the rest.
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
				return "", "", "", false // unclosed quote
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

// cleValide: lowercase, digits and "_", a letter first, 32 at most.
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

// valide checks the closed-list values and the numbers.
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
