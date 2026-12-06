package scripts

import (
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// ErreursManifeste : fautes d'un relais.yaml (manifeste.Lire,
// RolesRetires), traduites à l'affichage ; les sources s'en servent aussi.
// Les listes fermées (roles, familles), au format générique, viennent en
// dernier.
var ErreursManifeste = []i18n.Erreur{
	{Format: manifeste.FauteIllisible, Cle: "scripts.manifest.unreadable"},
	{Format: manifeste.FauteNom, Cle: "scripts.manifest.name"},
	{Format: manifeste.FautePublic, Cle: "scripts.manifest.audience"},
	{Format: manifeste.FauteBesoin, Cle: "scripts.manifest.need"},
	{Format: manifeste.FauteExecutable, Cle: "scripts.manifest.executable"},
	{Format: manifeste.FauteDureeMax, Cle: "scripts.manifest.max_duration"},
	{Format: manifeste.FauteParamIDAbsent, Cle: "scripts.manifest.param_id_missing"},
	{Format: manifeste.FauteParamIDDouble, Cle: "scripts.manifest.param_id_duplicate"},
	{Format: manifeste.FauteParamIDInvalide, Cle: "scripts.manifest.param_id_invalid"},
	{Format: manifeste.FauteParamType, Cle: "scripts.manifest.param_type"},
	{Format: manifeste.FauteParamSource, Cle: "scripts.manifest.param_source"},
	{Format: manifeste.FauteParamBoitier, Cle: "scripts.manifest.param_box"},
	{Format: manifeste.FauteParamChoix, Cle: "scripts.manifest.param_choice"},
	{Format: manifeste.FauteParamMinMax, Cle: "scripts.manifest.param_min_max"},
	{Format: manifeste.FauteFamilles, Cle: "scripts.manifest.families"},
	{Format: manifeste.FauteRoleRetire, Cle: "scripts.manifest.role_removed"},
	{Format: manifeste.FauteListeInconnu, Cle: "scripts.manifest.list_unknown"},
	{Format: manifeste.FauteListeDouble, Cle: "scripts.manifest.list_duplicate"},
}

// erreursImport : refus d'une archive importée (refus), même texte que
// dans le code d'import.
var erreursImport = []i18n.Erreur{
	{Format: "archive de plus de %d Mio une fois décompressée", Cle: "scripts.archive.uncompressed_too_large"},
	{Format: "archive de plus de %d Mio", Cle: "scripts.archive.too_large"},
	{Format: "archive .zip illisible : %s", Cle: "scripts.archive.unreadable_entry"},
	{Format: "archive .zip illisible", Cle: "scripts.archive.unreadable"},
	{Format: "executable : %s absent de l'archive", Cle: "scripts.archive.executable_missing"},
	{Format: "nom : aucun identifiant n'en est tiré", Cle: "scripts.archive.no_identifier"},
	{Format: "nom : identifiant %q de plus de %d caractères", Cle: "scripts.archive.identifier_too_long"},
	{Format: "archive de plus de %d fichiers", Cle: "scripts.archive.too_many_files"},
	{Format: "chemin refusé dans l'archive : %q", Cle: "scripts.archive.path_refused"},
	{Format: "fichier spécial refusé dans l'archive : %q", Cle: "scripts.archive.special_refused"},
	{Format: "relais.yaml trop long", Cle: "scripts.archive.manifest_too_long"},
	{Format: "relais.yaml absent de l'archive", Cle: "scripts.archive.manifest_missing"},
	{Format: "archive avec plusieurs dossiers racine", Cle: "scripts.archive.several_roots"},
	{Format: "archive vide", Cle: "scripts.archive.empty"},
}

// Erreurs traduit les refus d'import d'un script, gardés en français.
var Erreurs = i18n.NouvellesErreurs(erreursImport, ErreursManifeste)
