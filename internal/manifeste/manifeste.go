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
	// Roles : usages automatiques du script (jalon 6, décision 4) ;
	// Familles : familles d'équipements visées, exigées par un rôle.
	// Listes fermées (RolesConnus, FamillesConnues).
	Roles    []string `yaml:"roles"`
	Familles []string `yaml:"familles"`
	// retires : rôles retirés (RolesRetires) trouvés à la lecture, ôtés
	// de Roles.
	retires []string
}

// Rôles d'un script : le hub lance de lui-même le script publié de plus
// haute version qui porte le rôle pour la famille de l'équipement.
const (
	RoleInventaire       = "inventaire"        // @equipement, @interface, @vlan, @voisin
	RoleSauvegardeConfig = "sauvegarde-config" // relais_deposer typé (running, startup)
)

// RolesConnus et FamillesConnues : seules valeurs permises de roles et
// familles.
var (
	RolesConnus     = []string{RoleInventaire, RoleSauvegardeConfig}
	FamillesConnues = []string{"cisco-ios", "cisco-iosxe"}
)

// rolesRetires : rôles qu'aucun écran n'utilise plus. Un script déjà
// enregistré (signé) qui en porte un se lit encore, sans lui ; l'import le
// refuse (RolesRetires).
var rolesRetires = []string{"inventaire-stockage"}

// RolesRetires rend une erreur claire si le manifeste lu portait un rôle
// retiré ; l'import d'un script ou d'un catalogue la refuse.
func (m Manifeste) RolesRetires() error {
	var errs []error
	for _, r := range m.retires {
		errs = append(errs, fmt.Errorf(FauteRoleRetire, r))
	}
	return errors.Join(errs...)
}

// ARole dit si le script porte le rôle r.
func (m Manifeste) ARole(r string) bool { return slices.Contains(m.Roles, r) }

// PourFamille dit si le script vise la famille f.
func (m Manifeste) PourFamille(f string) bool { return slices.Contains(m.Familles, f) }

// ComparerVersions compare deux versions X.Y.Z[-suffixe] de scripts : -1,
// 0 ou 1 ; une composante absente vaut 0, une préversion (« 1.0.0-rc.1 »)
// précède la version.
func ComparerVersions(a, b string) int {
	na, sa := decouperVersion(a)
	nb, sb := decouperVersion(b)
	for i := range na {
		if na[i] != nb[i] {
			if na[i] < nb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case sa == sb:
		return 0
	case sa == "":
		return 1
	case sb == "":
		return -1
	}
	return strings.Compare(sa, sb)
}

func decouperVersion(v string) ([3]int, string) {
	var n [3]int
	suffixe := ""
	if i := strings.IndexAny(v, "-+~"); i >= 0 {
		v, suffixe = v[:i], v[i+1:]
	}
	for i, p := range strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3) {
		for _, c := range p {
			if c < '0' || c > '9' {
				break
			}
			n[i] = n[i]*10 + int(c-'0')
		}
	}
	return n, suffixe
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
	// Boitier (type interface) : une interface réseau du boîtier, choisie
	// dans celles qu'il remonte. Un hub ou un agent qui ne connaît pas la
	// clé l'ignore et garde la saisie libre d'un type interface.
	Boitier bool `yaml:"boitier"`
}

// InterfaceDuBoitier dit si le paramètre demande une interface réseau du
// boîtier.
func (p Parametre) InterfaceDuBoitier() bool { return p.Boitier && p.Type == "interface" }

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

// Formats des fautes de Lire et de RolesRetires, en français, une par
// champ fautif. Le hub garde le texte et le reconnaît à l'affichage pour le
// traduire (scripts.Erreurs) : un format changé ici change ce qui est
// reconnu, les messages déjà gardés gardent l'ancien.
const (
	FauteIllisible       = "relais.yaml illisible : %v"
	FauteNom             = "nom : absent"
	FautePublic          = "public : %q, client ou technicien attendu"
	FauteBesoin          = "besoin : %q inconnu"
	FauteExecutable      = "executable : chemin %q refusé"
	FauteDureeMax        = "duree_max : %q n'est pas une durée"
	FauteParamIDAbsent   = "paramètre %s : id absent"
	FauteParamIDDouble   = "paramètre %s : id en double"
	FauteParamIDInvalide = "paramètre %s : id invalide (minuscules, chiffres et _, une lettre d'abord, 32 au plus)"
	FauteParamType       = "paramètre %s : type inconnu %q"
	FauteParamSource     = "paramètre %s : source %q inconnue"
	FauteParamBoitier    = "paramètre %s : boitier n'est permis que sur le type interface"
	FauteParamChoix      = "paramètre %s : choix sans options ni source"
	FauteParamMinMax     = "paramètre %s : min supérieur à max"
	FauteListeInconnu    = "%s : %q inconnu"   // roles, familles
	FauteListeDouble     = "%s : %q en double" // roles, familles
	FauteFamilles        = "familles : absentes, exigées par roles"
	FauteRoleRetire      = "roles : %q retiré en 1.0.0, aucun écran ne s'en sert : à ôter du manifeste"
)

// Lire lit et valide un relais.yaml. Les erreurs sont en
// français, une par champ fautif, jointes.
func Lire(b []byte) (Manifeste, error) {
	var m Manifeste
	if err := yaml.Unmarshal(b, &m); err != nil {
		return Manifeste{}, fmt.Errorf(FauteIllisible, err)
	}
	var errs []error
	faute := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if strings.TrimSpace(m.Nom) == "" {
		faute(FauteNom)
	}
	if !slices.Contains(publics, m.Public) {
		faute(FautePublic, m.Public)
	}
	for _, b := range m.Besoin {
		if !slices.Contains(besoins, b) {
			faute(FauteBesoin, b)
		}
	}
	if m.Executable == "" {
		m.Executable = ExecutableDefaut
	}
	if !CheminSur(m.Executable) {
		faute(FauteExecutable, m.Executable)
	}
	if m.DureeMax != "" {
		if d, err := time.ParseDuration(m.DureeMax); err != nil || d <= 0 {
			faute(FauteDureeMax, m.DureeMax)
		}
	}
	vus := map[string]bool{}
	for i, p := range m.Parametres {
		nom := p.ID
		switch {
		case p.ID == "":
			nom = fmt.Sprintf("n°%d", i+1)
			faute(FauteParamIDAbsent, nom)
		case vus[p.ID]:
			faute(FauteParamIDDouble, nom)
		case !motifID.MatchString(p.ID):
			faute(FauteParamIDInvalide, nom)
		}
		vus[p.ID] = true
		if !slices.Contains(types, p.Type) {
			faute(FauteParamType, nom, p.Type)
		}
		if p.Source != "" && !slices.Contains(sources, p.Source) {
			faute(FauteParamSource, nom, p.Source)
		}
		if p.Boitier && p.Type != "interface" {
			faute(FauteParamBoitier, nom)
		}
		if p.Type == "choix" && len(p.Options) == 0 && p.Source == "" {
			faute(FauteParamChoix, nom)
		}
		if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			faute(FauteParamMinMax, nom)
		}
	}
	listeFermee := func(nom string, l, connus []string) {
		vus := map[string]bool{}
		for _, v := range l {
			if !slices.Contains(connus, v) {
				faute(FauteListeInconnu, nom, v)
			} else if vus[v] {
				faute(FauteListeDouble, nom, v)
			}
			vus[v] = true
		}
	}
	m.Roles = slices.DeleteFunc(m.Roles, func(r string) bool {
		if slices.Contains(rolesRetires, r) {
			m.retires = append(m.retires, r)
			return true
		}
		return false
	})
	listeFermee("roles", m.Roles, RolesConnus)
	listeFermee("familles", m.Familles, FamillesConnues)
	if len(m.Roles) > 0 && len(m.Familles) == 0 {
		faute(FauteFamilles)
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
