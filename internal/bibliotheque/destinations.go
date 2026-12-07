package bibliotheque

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// Destination des fichiers déposés par un script (« Ranger le résultat
// dans », agentproto.LireDestination) : "site" est la racine de l'arbre du
// site du boîtier, "bibliotheque" le dossier du réglage dossier_resultats,
// "dossier:<id>" un dossier précis.

// ErrDestination : destination mal formée, inconnue ou interdite. Un
// dossier ou un boîtier invisible est refusé comme un dossier inconnu.
var ErrDestination = errors.New("bibliotheque: destination refusée")

var errResultatsSite = errors.New("bibliotheque: résultats dans un dossier de site")

// cleResultats est le réglage du dossier des dépôts « bibliotheque ».
const cleResultats = "dossier_resultats"

// resultatsRegle rend le dossier du réglage dossier_resultats s'il est
// posé et vise encore un dossier de la bibliothèque, 0 sinon.
func resultatsRegle(ctx context.Context, d *app.Deps) (int64, error) {
	var v string
	err := d.DB.QueryRowContext(ctx, `SELECT CAST(valeur AS TEXT) FROM reglages WHERE cle = ?`, cleResultats).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, nil
	}
	site, _, err := portee(ctx, d, id)
	switch {
	case errors.Is(err, errIntrouvable) || err == nil && site != 0:
		return 0, nil
	case err != nil:
		return 0, err
	}
	return id, nil
}

// reglerResultats pose le réglage dossier_resultats.
func reglerResultats(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
		ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cleResultats, strconv.FormatInt(id, 10))
	return err
}

// DossierResultats rend le dossier des dépôts « bibliotheque » : celui du
// réglage dossier_resultats, à défaut « Résultats » à la racine de la
// bibliothèque, créé au premier usage (ou repris s'il existe) et retenu
// dans le réglage.
func DossierResultats(ctx context.Context, d *app.Deps) (int64, error) {
	if id, err := resultatsRegle(ctx, d); err != nil || id != 0 {
		return id, err
	}
	nom := i18n.TC(ctx, "library.results.folder")
	// L'index unique dossiers_nom_bibliotheque rend l'insertion idempotente.
	if _, err := d.DB.ExecContext(ctx, `INSERT OR IGNORE INTO dossiers (parent_id, nom, site_id, cree_le) VALUES (NULL, ?, NULL, ?)`,
		nom, time.Now().Unix()); err != nil {
		return 0, err
	}
	var id int64
	if err := d.DB.QueryRowContext(ctx, `SELECT id FROM dossiers WHERE parent_id IS NULL AND site_id IS NULL AND nom = ?`, nom).Scan(&id); err != nil {
		return 0, err
	}
	return id, reglerResultats(ctx, d, id)
}

// NomsAffiches rend la fonction qui donne le nom affiché d'un dossier
// (id, parent, nom en base, sensible) : le dossier des résultats et les
// dossiers Configurations créés par le hub (sensibles, sous le dossier
// des résultats ou à la racine d'un site, racine = vrai) dans la langue
// de ctx, tant qu'ils portent leur nom d'origine ; les autres tels quels.
// La base garde le nom donné à la création.
func NomsAffiches(ctx context.Context, d *app.Deps) (func(id, parent int64, nom string, sensible, racine bool) string, error) {
	resultats, err := resultatsRegle(ctx, d)
	if err != nil {
		return nil, err
	}
	langue := i18n.LangueDe(ctx)
	return func(id, parent int64, nom string, sensible, racine bool) string {
		switch {
		case id != 0 && id == resultats && nomDeLangue(nom, "library.results.folder"):
			return i18n.T(langue, "library.results.folder")
		case sensible && nom == DossierConfigurations && (racine || parent != 0 && parent == resultats):
			return i18n.T(langue, "library.configurations.folder")
		case !sensible && nom == DossierPlans && racine:
			return i18n.T(langue, "library.plans.folder")
		}
		return nom
	}, nil
}

// nomDeLangue dit si nom est la traduction de cle dans l'une des langues.
func nomDeLangue(nom, cle string) bool {
	for _, l := range i18n.Langues {
		if nom == i18n.T(l, cle) {
			return true
		}
	}
	return false
}

// siteDuBoitier rend le site du boîtier (0 = sans site) s'il est visible
// par u ; u nil : dépôt du boîtier lui-même, authentifié par son jeton
// d'agent. Boîtier inconnu, révoqué ou invisible : ErrDestination.
func siteDuBoitier(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) (site int64, nom string, err error) {
	filtre, args := "1=1", []any(nil)
	if u != nil {
		filtre, args = auth.FiltreBoitiers(u, "b")
	}
	err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(b.site_id, 0), IFNULL(s.nom, '') FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
		WHERE b.id = ? AND b.revoque_le IS NULL AND `+filtre, append([]any{boitierID}, args...)...).Scan(&site, &nom)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrDestination
	}
	return site, nom, err
}

// ResoudreDestination rend le dossier où ranger un fichier déposé par une
// exécution sur le boîtier boitierID, lancée par u ; 0 pour "" (exécution
// seulement). La racine du site et le dossier « Résultats » sont créés au
// premier besoin.
//
// Droits : u doit voir le boîtier. "site" exige que le boîtier ait un site ;
// "bibliotheque" est permis à tous ; "dossier:<id>" vise un dossier de
// l'arbre du site du boîtier, le dossier des résultats, ou, pour l'admin
// seulement, tout autre dossier de la bibliothèque. u nil désigne une
// exécution locale (page web ou menu du boîtier) : "site" et
// "bibliotheque" seulement. Tout refus rend ErrDestination.
func ResoudreDestination(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64, destination string) (int64, error) {
	dossierID, err := agentproto.LireDestination(destination)
	if err != nil {
		return 0, ErrDestination
	}
	if destination == "" {
		return 0, nil
	}
	site, _, err := siteDuBoitier(ctx, d, u, boitierID)
	if err != nil {
		return 0, err
	}
	switch destination {
	case agentproto.DestinationSite:
		if site == 0 {
			return 0, ErrDestination
		}
		return RacineSite(ctx, d, site)
	case agentproto.DestinationBibliotheque:
		return DossierResultats(ctx, d)
	}
	if u == nil {
		return 0, ErrDestination
	}
	if err := dossierPermis(ctx, d, u, site, dossierID); err != nil {
		return 0, err
	}
	return dossierID, nil
}

// dossierPermis applique à "dossier:<id>" les droits de ResoudreDestination.
func dossierPermis(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteBoitier, id int64) error {
	siteDossier, _, err := portee(ctx, d, id)
	switch {
	case errors.Is(err, errIntrouvable):
		return ErrDestination
	case err != nil:
		return err
	case siteDossier != 0:
		if siteDossier != siteBoitier {
			return ErrDestination
		}
		return nil
	case u.Peut(droits.BibliothequeGerer):
		return nil
	}
	resultats, err := resultatsRegle(ctx, d)
	if err != nil {
		return err
	}
	if id != resultats {
		return ErrDestination
	}
	return nil
}

// Destinations rend les choix de « Ranger le résultat dans » pour une
// exécution lancée par u sur le boîtier boitierID (formulaire.Contexte :
// Destinations et DestinationDefaut) : le dossier du site et ses
// sous-dossiers si le boîtier a un site, puis le dossier des résultats et,
// pour l'admin, les autres dossiers de la bibliothèque. Défaut : le site
// s'il existe, sinon la bibliothèque. Rien n'est créé ; tout choix rendu
// est accepté par ResoudreDestination. Boîtier invisible : ErrDestination.
func Destinations(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID int64) ([]formulaire.Option, string, error) {
	if u == nil {
		return nil, "", ErrDestination
	}
	site, nomSite, err := siteDuBoitier(ctx, d, u, boitierID)
	if err != nil {
		return nil, "", err
	}
	var l []formulaire.Option
	defaut := agentproto.DestinationBibliotheque
	if site != 0 {
		defaut = agentproto.DestinationSite
		groupe := i18n.TC(ctx, "library.sites.title")
		l = append(l, formulaire.Option{Valeur: agentproto.DestinationSite, Libelle: nomSite, Groupe: groupe})
		racine, err := racineExistante(ctx, d, site)
		if err != nil {
			return nil, "", err
		}
		if racine != 0 {
			noeuds, err := arbreOu(ctx, d, "d.site_id = ?", []any{site}, 0)
			if err != nil {
				return nil, "", err
			}
			for _, n := range noeuds {
				if !n.Racine {
					l = append(l, formulaire.Option{Valeur: agentproto.DestinationDossier(n.ID), Libelle: n.Option(), Groupe: groupe})
				}
			}
		}
	}
	resultats, err := resultatsRegle(ctx, d)
	if err != nil {
		return nil, "", err
	}
	groupe := i18n.TC(ctx, "library.title")
	nom := i18n.TC(ctx, "library.results.folder")
	var autres []formulaire.Option
	if resultats != 0 || u.Peut(droits.BibliothequeGerer) {
		noeuds, err := arbreOu(ctx, d, "d.site_id IS NULL", nil, 0)
		if err != nil {
			return nil, "", err
		}
		for _, n := range noeuds {
			switch {
			case n.ID == resultats:
				nom = n.Nom
			case u.Peut(droits.BibliothequeGerer):
				autres = append(autres, formulaire.Option{Valeur: agentproto.DestinationDossier(n.ID), Libelle: n.Option(), Groupe: groupe})
			}
		}
	}
	l = append(l, formulaire.Option{Valeur: agentproto.DestinationBibliotheque, Libelle: nom, Groupe: groupe})
	return append(l, autres...), defaut, nil
}
