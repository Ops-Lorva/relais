// Package manifeste reads and validates a script's relais.yaml (spec
// 7.1). Pure package, shared by the hub (catalog, sources, forms) and the
// agent (script store): it imports nothing from the hub.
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

// Manifeste is a script's relais.yaml (spec 7.1).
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
	// Depose: the script drops files (relais_deposer); the form then offers
	// "Ranger le résultat dans".
	Depose bool `yaml:"depose"`
	// Compatibilite and Notes come from the sources; optional.
	Compatibilite Textes `yaml:"compatibilite"`
	Notes         string `yaml:"notes"`
	// Roles: automatic uses of the script (milestone 6, decision 4);
	// Familles: targeted device families, required by a role. Closed lists
	// (RolesConnus, FamillesConnues).
	Roles    []string `yaml:"roles"`
	Familles []string `yaml:"familles"`
	// retires: removed roles (RolesRetires) found at read time, taken out of
	// Roles.
	retires []string
}

// Roles of a script: the hub launches by itself the published script of
// highest version that carries the role for the device's family.
const (
	RoleInventaire       = "inventaire"        // @equipement, @interface, @vlan, @voisin
	RoleSauvegardeConfig = "sauvegarde-config" // typed relais_deposer (running, startup)
)

// RolesConnus and FamillesConnues: the only allowed values of roles and
// familles.
var (
	RolesConnus     = []string{RoleInventaire, RoleSauvegardeConfig}
	FamillesConnues = []string{"cisco-ios", "cisco-iosxe"}
)

// rolesRetires: roles no screen uses any more. An already recorded
// (signed) script that carries one is still read, without it; the import
// refuses it (RolesRetires).
var rolesRetires = []string{"inventaire-stockage"}

// RolesRetires returns a clear error if the read manifest carried a
// removed role; the import of a script or of a catalog refuses it.
func (m Manifeste) RolesRetires() error {
	var errs []error
	for _, r := range m.retires {
		errs = append(errs, fmt.Errorf(FauteRoleRetire, r))
	}
	return errors.Join(errs...)
}

// ARole says whether the script carries role r.
func (m Manifeste) ARole(r string) bool { return slices.Contains(m.Roles, r) }

// PourFamille says whether the script targets family f.
func (m Manifeste) PourFamille(f string) bool { return slices.Contains(m.Familles, f) }

// ComparerVersions compares two X.Y.Z[-suffix] script versions: -1, 0 or
// 1; a missing component counts as 0, a pre-release ("1.0.0-rc.1")
// precedes the version.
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

// Textes accepts a YAML list or a single text.
type Textes []string

// UnmarshalYAML reads a single text as a one-element list.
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

// String returns the texts separated by commas.
func (l Textes) String() string { return strings.Join(l, ", ") }

// Parametre is a field of a script's form (spec 7.1 bis).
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
	// Boitier (interface type): a network interface of the box, chosen among
	// those it reports. A hub or an agent that does not know the key ignores
	// it and keeps the free entry of an interface type.
	Boitier bool `yaml:"boitier"`
}

// InterfaceDuBoitier says whether the parameter asks for a network
// interface of the box.
func (p Parametre) InterfaceDuBoitier() bool { return p.Boitier && p.Type == "interface" }

// ExecutableDefaut is the executable of a manifest without "executable";
// whoever reads the archive checks it is there.
const ExecutableDefaut = "run.sh"

var (
	publics = []string{"client", "technicien"}
	besoins = []string{"equipement", "console", "reseau", "aucun"}
	types   = []string{"texte", "nombre", "choix", "case", "ip", "reseau", "vlan", "interface",
		"mot_de_passe", "identifiant", "fichier", "port_console"}
	sources = []string{"interfaces", "vlans", "script"}
	// motifID: the id becomes the RELAIS_PARAM_<ID> variable; a leading "_"
	// is reserved for the fields added by the form.
	motifID = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
)

// Formats of the faults of Lire and RolesRetires, in French, one per
// faulty field. The hub keeps the text and recognises it on display to
// translate it (scripts.Erreurs): a format changed here changes what is
// recognised, the messages already kept keep the old one.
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

// Lire reads and validates a relais.yaml. The errors are in French, one
// per faulty field, joined.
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

// CheminSur says whether p is a relative path that stays in the script's
// folder: neither absolute, nor "..", nor backslash.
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
