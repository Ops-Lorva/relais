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

// Destination of the files dropped by a script ("Ranger le résultat
// dans", agentproto.LireDestination): "site" is the root of the tree of
// the box's site, "bibliotheque" the folder of the dossier_resultats
// setting, "dossier:<id>" a specific folder.

// ErrDestination: malformed, unknown or forbidden destination. An
// invisible folder or box is refused like an unknown folder.
var ErrDestination = errors.New("bibliotheque: destination refusée")

var errResultatsSite = errors.New("bibliotheque: résultats dans un dossier de site")

// cleResultats is the setting of the "bibliotheque" drops folder.
const cleResultats = "dossier_resultats"

// resultatsRegle returns the folder of the dossier_resultats setting if
// it is set and still targets a library folder, 0 otherwise.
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

// reglerResultats sets the dossier_resultats setting.
func reglerResultats(ctx context.Context, d *app.Deps, id int64) error {
	_, err := d.DB.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
		ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cleResultats, strconv.FormatInt(id, 10))
	return err
}

// DossierResultats returns the folder of the "bibliotheque" drops: that
// of the dossier_resultats setting, failing that "Résultats" at the root
// of the library, created on first use (or taken over if it exists) and
// recorded in the setting.
func DossierResultats(ctx context.Context, d *app.Deps) (int64, error) {
	if id, err := resultatsRegle(ctx, d); err != nil || id != 0 {
		return id, err
	}
	nom := i18n.TC(ctx, "library.results.folder")
	// The unique index dossiers_nom_bibliotheque makes the insert idempotent.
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

// NomsAffiches returns the function that gives the displayed name of a
// folder (id, parent, name in the database, sensitive): the results
// folder and the Configurations folders created by the hub (sensitive,
// under the results folder or at the root of a site, racine = true) in
// ctx's language, as long as they carry their original name; the others
// as is. The database keeps the name given at creation.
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

// nomDeLangue says whether nom is the translation of cle in one of the
// languages.
func nomDeLangue(nom, cle string) bool {
	for _, l := range i18n.Langues {
		if nom == i18n.T(l, cle) {
			return true
		}
	}
	return false
}

// siteDuBoitier returns the box's site (0 = no site) if it is visible to
// u; u nil: drop from the box itself, authenticated by its agent token.
// Unknown, revoked or invisible box: ErrDestination.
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

// ResoudreDestination returns the folder where to file a file dropped by
// an execution on box boitierID, started by u; 0 for "" (execution only).
// The site's root and the "Résultats" folder are created on first need.
//
// Rights: u must see the box. "site" requires the box to have a site;
// "bibliotheque" is allowed to all; "dossier:<id>" targets a folder of the
// tree of the box's site, the results folder, or, for the admin only, any
// other library folder. u nil designates a local execution (web page or
// box menu): "site" and "bibliotheque" only. Every refusal returns
// ErrDestination.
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

// dossierPermis applies ResoudreDestination's rights to "dossier:<id>".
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

// Destinations returns the choices of "Ranger le résultat dans" for an
// execution started by u on box boitierID (formulaire.Contexte:
// Destinations and DestinationDefaut): the site's folder and its
// subfolders if the box has a site, then the results folder and, for the
// admin, the other library folders. Default: the site if it exists,
// otherwise the library. Nothing is created; every choice returned is
// accepted by ResoudreDestination. Invisible box: ErrDestination.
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
