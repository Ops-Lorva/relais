package sources

import (
	"strings"

	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/scripts"
)

// erreursSources : erreurs d'une synchronisation gardées en français dans
// la colonne erreur (une faute par ligne, après le chemin qui la préfixe)
// et dans le détail du journal, même texte que dans le code ; les fautes
// d'un relais.yaml viennent de scripts.ErreursManifeste.
var erreursSources = []i18n.Erreur{
	// extraire
	{Format: "archive de plus de %d Mio une fois décompressée", Cle: "sources.failure.uncompressed_too_large"},
	{Format: "archive de plus de %d Mio", Cle: "sources.failure.too_large"},
	{Format: "archive tar.gz illisible : %v", Cle: "sources.failure.unreadable_detail"},
	{Format: "archive tar.gz illisible", Cle: "sources.failure.unreadable"},
	{Format: "archive de plus de %d entrées", Cle: "sources.failure.too_many_entries"},
	{Format: "chemin refusé dans l'archive : %q", Cle: "sources.failure.path_refused"},
	{Format: "fichier hors du dossier racine de l'archive : %q", Cle: "sources.failure.outside_root"},
	{Format: "fichier de plus de %d Mio", Cle: "sources.failure.file_too_large"},
	{Format: "lien refusé dans l'archive : %q", Cle: "sources.failure.archive_link_refused"},
	{Format: "fichier spécial refusé dans l'archive : %q", Cle: "sources.failure.archive_special_refused"},
	{Format: "en double dans l'archive", Cle: "sources.failure.duplicate"},
	// lire, lireEntete, lireScript, lireFichier
	{Format: "trop long", Cle: "sources.failure.too_long"},
	{Format: "absent", Cle: "sources.failure.missing"},
	{Format: "illisible : %v", Cle: "sources.failure.yaml_unreadable"},
	{Format: "format : %d, 1 attendu", Cle: "sources.failure.format"},
	{Format: "description : absent", Cle: "sources.failure.description"},
	{Format: "lien refusé", Cle: "sources.failure.link_refused"},
	{Format: "fichier spécial refusé", Cle: "sources.failure.special_refused"},
	{Format: "executable : %s absent du dossier", Cle: "sources.failure.executable_missing"},
	{Format: "identifiant %s déjà pris par %s", Cle: "sources.failure.identifier_taken"},
	{Format: "script de plus de %d Mio", Cle: "sources.failure.script_too_large"},
	{Format: "fichier.yaml illisible : %v", Cle: "sources.failure.file_manifest_unreadable"},
	{Format: "type : absent", Cle: "sources.failure.type_missing"},
	{Format: "fichier : absent", Cle: "sources.failure.file_missing"},
	{Format: "fichier : nom %q refusé", Cle: "sources.failure.file_name_refused"},
	{Format: "fichier : %s absent du dossier", Cle: "sources.failure.file_not_in_folder"},
	{Format: "fichier : %s de plus de %d Mio", Cle: "sources.failure.file_value_too_large"},
	// demander, revisionGitHub
	{Format: "trop de redirections", Cle: "sources.failure.too_many_redirects"},
	{Format: "redirection hors HTTPS refusée", Cle: "sources.failure.redirect_not_https"},
	{Format: "adresse HTTPS attendue", Cle: "sources.failure.https_expected"},
	{Format: "réponse %s", Cle: "sources.failure.response"},
	{Format: errRevisionGitHub.Error(), Cle: "sources.error.github_revision"},
	// synchroniser, ecrireChiffre
	{Format: "type de source inconnu : %q", Cle: "sources.failure.unknown_type"},
	{Format: "%s existe déjà", Cle: "sources.failure.exists"},
}

var erreurs = i18n.NouvellesErreurs(erreursSources, scripts.ErreursManifeste)

func init() {
	journal.TraduireDetail("journal.source_sync_failed", func(langue, detail string) string {
		nom, cause, ok := strings.Cut(detail, " · ")
		if !ok {
			return detail
		}
		return nom + " · " + traduireErreur(langue, cause)
	})
}

// traduireErreur rend erreur (colonne erreur, une faute par ligne) dans
// langue ; ce qui n'est pas reconnu passe tel quel.
func traduireErreur(langue, erreur string) string { return erreurs.Traduire(langue, erreur) }
