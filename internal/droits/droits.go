// Package droits holds the catalog of the rights a rights group grants
// (migration 850). An account has a group; app.Utilisateur.Peut says
// whether it has a right. The Administrator group (id 1) has them all and
// sees all sites; it cannot be modified.
//
// The rights say what an account can do; the sites it sees stay set
// separately (all sites, chosen sites, site groups). Elevation (second
// factor asked again) does not depend on the rights.
//
// A right opens a function (a tab, an action), it never narrows what the
// function does once open: no right per destination.
//
// The codes are written to the database: never rename one, never reuse a
// retired one. Retired: ssh.libre and web.libre (an entered address, the
// declared ones being for ssh.declare and web.ouvrir), merged into the
// right of their function by migration 999_web_ssh_rights_merged; their
// rows stay in the database, ignored (Connu).
package droits

// Shipped groups.
const (
	GroupeAdministrateur int64 = 1
	GroupeTechnicien     int64 = 2
)

// Field: what a technician does on the sites they see.
const (
	ConsoleOuvrir    = "console.ouvrir"    // box serial console and shell
	SSHDeclare       = "ssh.declare"       // SSH and telnet: connect, declare an address
	WebOuvrir        = "web.ouvrir"        // Web tab, any address
	ScriptsLancer    = "scripts.lancer"    // run a script, prepare an operation
	OutilsLancer     = "outils.lancer"     // network tools and captures
	ReseauProfil     = "reseau.profil"     // apply a network profile to the box
	FichiersSite     = "fichiers.site"     // site files: read, drop
	IdentifiantsVoir = "identifiants.voir" // display a credential's values
	SessionsSiennes  = "sessions.siennes"  // replay one's own sessions
	SiteDocumenter   = "site.documenter"   // networks, devices and racks of a site
	// APICles: create API keys and use them (MCP server, POST /mcp). Outside
	// the shipped Technician group: an AI reads what the account sees, this
	// is granted one group at a time.
	APICles = "api.cles"
)

// Management: what changes what the others see.
const (
	SessionsToutes    = "sessions.toutes"    // replay everyone's sessions
	SitesGerer        = "sites.gerer"        // sites and site groups
	IdentifiantsGerer = "identifiants.gerer" // create, modify, file the credentials
	AdressesGerer     = "adresses.gerer"     // declared addresses and network profile templates
	BoitiersGerer     = "boitiers.gerer"     // add, move, revoke, update
	ScriptsGerer      = "scripts.gerer"      // import, publish, remove, sources
	BibliothequeGerer = "bibliotheque.gerer" // library folders and documents
	JournalVoir       = "journal.voir"       // audit log
)

// Hub administration.
const (
	UtilisateursGerer = "utilisateurs.gerer" // accounts and rights groups
	ReglagesGerer     = "reglages.gerer"     // settings, backups, notifications
)

// Section gathers the rights of the same kind, in screen order.
type Section struct {
	Cle    string // i18n key of the title
	Droits []string
}

// Sections is the catalog, in screen order.
var Sections = []Section{
	{"rights.section.field", []string{ConsoleOuvrir, SSHDeclare, WebOuvrir, ScriptsLancer,
		OutilsLancer, ReseauProfil, FichiersSite, IdentifiantsVoir, SessionsSiennes, SiteDocumenter, APICles}},
	{"rights.section.management", []string{SessionsToutes, SitesGerer, IdentifiantsGerer, AdressesGerer,
		BoitiersGerer, ScriptsGerer, BibliothequeGerer, JournalVoir}},
	{"rights.section.admin", []string{UtilisateursGerer, ReglagesGerer}},
}

// Terrain says whether code applies to the sites the account sees: the
// field rights, and sessions.toutes. The others concern the whole hub and require an
// account open to all sites (app.Utilisateur.Peut).
func Terrain(code string) bool {
	if code == SessionsToutes {
		// Replaying the others' sessions stays bounded to the sites seen.
		return true
	}
	for _, d := range Sections[0].Droits {
		if d == code {
			return true
		}
	}
	return false
}

// Connu says whether code is a right of the catalog.
func Connu(code string) bool {
	for _, s := range Sections {
		for _, d := range s.Droits {
			if d == code {
				return true
			}
		}
	}
	return false
}

// Cle returns the i18n key of a right's label.
func Cle(code string) string { return "rights.right." + code }

// Technicien returns the rights of the shipped Technician group: the
// field ones, except API keys. The tests use it to build an
// app.Utilisateur.
func Technicien() map[string]bool {
	m := map[string]bool{}
	for _, d := range Sections[0].Droits {
		if d != APICles {
			m[d] = true
		}
	}
	return m
}
