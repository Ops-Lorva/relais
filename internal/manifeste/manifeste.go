// Package manifeste lit et valide le relais.yaml d'un script (spec 7.1).
// Paquet pur, partagé par le hub (catalogue, sources, formulaires) et
// l'agent (magasin de scripts) : il n'importe rien du hub.
package manifeste

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Manifeste est le relais.yaml d'un script (spec 7.1).
type Manifeste struct {
	Nom         string      `yaml:"nom"`
	Description string      `yaml:"description"`
	Version     string      `yaml:"version"`
	Public      string      `yaml:"public"`
	Besoin      []string    `yaml:"besoin"`
	Parametres  []Parametre `yaml:"parametres"`
	Etapes      []string    `yaml:"etapes"`
	DureeMax    string      `yaml:"duree_max"`
	Executable  string      `yaml:"executable"`
	// Depose : le script dépose des fichiers (relais_deposer) ; le
	// formulaire propose alors « Ranger le résultat dans ».
	Depose bool `yaml:"depose"`
	// Compatibilite et Notes viennent des sources ; facultatifs.
	Compatibilite Textes `yaml:"compatibilite"`
	Notes         string `yaml:"notes"`
}

// Textes accepte une liste YAML ou un texte seul.
type Textes []string

// UnmarshalYAML lit un texte seul comme une liste d'un élément.
func (l *Textes) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*l = []string{n.Value}
		return nil
	}
	var s []string
	if err := n.Decode(&s); err != nil {
		return err
	}
	*l = s
	return nil
}

// String rend les textes séparés par des virgules.
func (l Textes) String() string { return strings.Join(l, ", ") }

// Parametre est un champ du formulaire d'un script (spec 7.1 bis).
type Parametre struct {
	ID        string   `yaml:"id"`
	Type      string   `yaml:"type"`
	Libelle   string   `yaml:"libelle"`
	Aide      string   `yaml:"aide"`
	Source    string   `yaml:"source"`
	Filtre    string   `yaml:"filtre"`
	Dossier   string   `yaml:"dossier"`
	VisibleSi string   `yaml:"visible_si"`
	Motif     string   `yaml:"motif"`
	Requis    bool     `yaml:"requis"`
	Multiple  bool     `yaml:"multiple"`
	Defaut    any      `yaml:"defaut"`
	Min       *float64 `yaml:"min"`
	Max       *float64 `yaml:"max"`
	Options   []string `yaml:"options"`
}

// ExecutableDefaut est l'exécutable d'un manifeste sans « executable » ;
// qui lit l'archive vérifie qu'il y est.
const ExecutableDefaut = "run.sh"

var (
	publics = []string{"client", "technicien"}
	besoins = []string{"equipement", "console", "reseau", "aucun"}
	types   = []string{"texte", "nombre", "choix", "case", "ip", "reseau", "vlan", "interface",
		"mot_de_passe", "identifiant", "fichier", "port_console"}
	sources = []string{"interfaces", "vlans", "script"}
	// motifID : l'id devient la variable RELAIS_PARAM_<ID> ; « _ » en tête
	// est réservé aux champs ajoutés par le formulaire.
	motifID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// Lire lit et valide un relais.yaml. Les erreurs sont en
// français, une par champ fautif, jointes.
func Lire(b []byte) (Manifeste, error) {
	var m Manifeste
	if err := yaml.Unmarshal(b, &m); err != nil {
		return Manifeste{}, fmt.Errorf("relais.yaml illisible : %v", err)
	}
	var errs []error
	faute := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if strings.TrimSpace(m.Nom) == "" {
		faute("nom : absent")
	}
	if !slices.Contains(publics, m.Public) {
		faute("public : %q, client ou technicien attendu", m.Public)
	}
	for _, b := range m.Besoin {
		if !slices.Contains(besoins, b) {
			faute("besoin : %q inconnu", b)
		}
	}
	if m.Executable == "" {
		m.Executable = ExecutableDefaut
	}
	if !CheminSur(m.Executable) {
		faute("executable : chemin %q refusé", m.Executable)
	}
	if m.DureeMax != "" {
		if d, err := time.ParseDuration(m.DureeMax); err != nil || d <= 0 {
			faute("duree_max : %q n'est pas une durée", m.DureeMax)
		}
	}
	vus := map[string]bool{}
	for i, p := range m.Parametres {
		nom := p.ID
		switch {
		case p.ID == "":
			nom = fmt.Sprintf("n°%d", i+1)
			faute("paramètre %s : id absent", nom)
		case vus[p.ID]:
			faute("paramètre %s : id en double", nom)
		case !motifID.MatchString(p.ID):
			faute("paramètre %s : id invalide (minuscules, chiffres et _, une lettre d'abord, 32 au plus)", nom)
		}
		vus[p.ID] = true
		if !slices.Contains(types, p.Type) {
			faute("paramètre %s : type inconnu %q", nom, p.Type)
		}
		if p.Source != "" && !slices.Contains(sources, p.Source) {
			faute("paramètre %s : source %q inconnue", nom, p.Source)
		}
		if p.Type == "choix" && len(p.Options) == 0 && p.Source == "" {
			faute("paramètre %s : choix sans options ni source", nom)
		}
		if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			faute("paramètre %s : min supérieur à max", nom)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return Manifeste{}, err
	}
	return m, nil
}

// CheminSur dit si p est un chemin relatif qui reste dans le dossier du
// script : ni absolu, ni « .. », ni barre oblique inverse.
func CheminSur(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || path.IsAbs(p) {
		return false
	}
	if len(p) >= 2 && p[1] == ':' {
		return false // C:…
	}
	for _, e := range strings.Split(p, "/") {
		if e == ".." {
			return false
		}
	}
	return true
}
