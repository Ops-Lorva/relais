// Package droits tient le catalogue des droits qu'un groupe de droits
// accorde (migration 850). Un compte a un groupe ; app.Utilisateur.Peut
// dit s'il a un droit. Le groupe Administrateur (id 1) les a tous et voit
// tous les sites ; il n'est pas modifiable.
//
// Les droits disent ce qu'un compte peut faire ; les sites qu'il voit
// restent réglés à part (tous les sites, sites choisis, groupes de sites).
// L'élévation (second facteur redemandé) ne dépend pas des droits.
//
// Les codes sont écrits en base : ne jamais en renommer un.
package droits

// Groupes livrés.
const (
	GroupeAdministrateur int64 = 1
	GroupeTechnicien     int64 = 2
)

// Terrain : ce que fait un technicien sur les sites qu'il voit.
const (
	ConsoleOuvrir    = "console.ouvrir"    // console série et shell du boîtier
	SSHDeclare       = "ssh.declare"       // SSH vers une adresse déclarée du site
	SSHLibre         = "ssh.libre"         // SSH vers une adresse saisie
	WebOuvrir        = "web.ouvrir"        // onglet Web vers une adresse déclarée
	WebLibre         = "web.libre"         // onglet Web vers une adresse saisie
	ScriptsLancer    = "scripts.lancer"    // lancer un script, préparer une opération
	OutilsLancer     = "outils.lancer"     // outils réseau et captures
	ReseauProfil     = "reseau.profil"     // appliquer un profil réseau au boîtier
	FichiersSite     = "fichiers.site"     // fichiers du site : lire, déposer
	IdentifiantsVoir = "identifiants.voir" // afficher les valeurs d'un identifiant
	SessionsSiennes  = "sessions.siennes"  // relire ses propres sessions
	SiteDocumenter   = "site.documenter"   // réseaux, équipements et baies d'un site
	// APICles : créer des clés d'API et s'en servir (serveur MCP, POST
	// /mcp). Hors du groupe Technicien livré : une IA lit ce que le
	// compte voit, cela s'accorde un groupe à la fois.
	APICles = "api.cles"
)

// Gestion : ce qui change ce que les autres voient.
const (
	SessionsToutes    = "sessions.toutes"    // relire les sessions de tous
	SitesGerer        = "sites.gerer"        // sites et groupes de sites
	IdentifiantsGerer = "identifiants.gerer" // créer, modifier, ranger les identifiants
	AdressesGerer     = "adresses.gerer"     // adresses déclarées et modèles de profil réseau
	BoitiersGerer     = "boitiers.gerer"     // ajouter, déplacer, révoquer, mettre à jour
	ScriptsGerer      = "scripts.gerer"      // importer, publier, retirer, sources
	BibliothequeGerer = "bibliotheque.gerer" // dossiers et documents de la bibliothèque
	JournalVoir       = "journal.voir"       // journal d'audit
)

// Administration du hub.
const (
	UtilisateursGerer = "utilisateurs.gerer" // comptes et groupes de droits
	ReglagesGerer     = "reglages.gerer"     // réglages, sauvegardes, notifications
)

// Section réunit les droits d'un même ordre, dans l'ordre de l'écran.
type Section struct {
	Cle    string // clé i18n du titre
	Droits []string
}

// Sections est le catalogue, dans l'ordre de l'écran.
var Sections = []Section{
	{"rights.section.field", []string{ConsoleOuvrir, SSHDeclare, SSHLibre, WebOuvrir, WebLibre, ScriptsLancer,
		OutilsLancer, ReseauProfil, FichiersSite, IdentifiantsVoir, SessionsSiennes, SiteDocumenter, APICles}},
	{"rights.section.management", []string{SessionsToutes, SitesGerer, IdentifiantsGerer, AdressesGerer,
		BoitiersGerer, ScriptsGerer, BibliothequeGerer, JournalVoir}},
	{"rights.section.admin", []string{UtilisateursGerer, ReglagesGerer}},
}

// Terrain dit si code s'exerce sur les sites que le compte voit : les
// droits de terrain, et sessions.toutes. Les autres portent sur tout le hub et demandent un
// compte ouvert à tous les sites (app.Utilisateur.Peut).
func Terrain(code string) bool {
	if code == SessionsToutes {
		// Relire les sessions des autres reste borné aux sites vus.
		return true
	}
	for _, d := range Sections[0].Droits {
		if d == code {
			return true
		}
	}
	return false
}

// Connu dit si code est un droit du catalogue.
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

// Cle rend la clé i18n du libellé d'un droit.
func Cle(code string) string { return "rights.right." + code }

// Technicien rend les droits du groupe Technicien livré : ceux de
// terrain, sauf les clés d'API. Les tests s'en servent pour bâtir un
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
