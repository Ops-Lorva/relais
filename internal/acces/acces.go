// Package acces ferme les terminaux et les rebonds SSH d'un utilisateur
// qui perd l'accès à un boîtier : boîtier déplacé, droits retirés, compte
// désactivé, clé SSH retirée. Il écoute le bus d'événements et appelle
// chaque Fermeur enregistré (console et shell, rebond SSH).
package acces

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"log"
	"slices"
	"sync"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Fermeur ferme ce qu'un utilisateur a d'ouvert sur des boîtiers.
type Fermeur interface {
	// FermerUtilisateur ferme les terminaux ou rebonds de l'utilisateur
	// vers les boîtiers pour lesquels garder rend faux, et rend le nombre
	// de fermetures.
	FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int
}

// FermeurCle est un Fermeur qui sait aussi fermer ce qui a été ouvert
// avec une clé SSH (le rebond).
type FermeurCle interface {
	// FermerCle ferme ce que l'utilisateur a ouvert avec la clé
	// d'empreinte donnée (SHA256:…) et rend le nombre de rebonds fermés.
	FermerCle(utilisateurID int64, empreinte string) int
}

// FermeurCompte est un Fermeur qui tient des connexions propres à un
// compte, hors de tout boîtier (connexion SSH du rebond).
type FermeurCompte interface {
	// FermerCompte ferme les connexions du compte (désactivé).
	FermerCompte(utilisateurID int64)
}

var (
	mu    sync.Mutex
	liste []Fermeur
)

// Enregistrer ajoute f aux Fermeurs appelés à chaque perte d'accès.
func Enregistrer(f Fermeur) {
	mu.Lock()
	defer mu.Unlock()
	liste = append(liste, f)
}

// Retirer ôte f des Fermeurs (un banc de test qui s'arrête).
func Retirer(f Fermeur) {
	mu.Lock()
	defer mu.Unlock()
	liste = slices.DeleteFunc(liste, func(g Fermeur) bool { return g == f })
}

// fermeurs rend une copie des Fermeurs enregistrés.
func fermeurs() []Fermeur {
	mu.Lock()
	defer mu.Unlock()
	return append([]Fermeur(nil), liste...)
}

// Demarrer abonne le paquet au bus d'événements de d, jusqu'à la fin de
// ctx : chaque perte d'accès ferme aussitôt ce que l'utilisateur ne doit
// plus avoir d'ouvert, une ligne de journal par terminal ou rebond fermé.
func Demarrer(ctx context.Context, d *app.Deps) {
	d.Evenements.Abonner(func(e evenements.Evenement) {
		if ctx.Err() != nil {
			return
		}
		if err := traiter(ctx, d, e); err != nil {
			log.Printf("acces: %s : %v", e.Type, err)
		}
	})
}

// traiter ferme ce qu'un événement retire.
func traiter(ctx context.Context, d *app.Deps, e evenements.Evenement) error {
	switch e.Type {
	case evenements.BoitierDeplace:
		if e.BoitierID == nil {
			return nil
		}
		return deplace(ctx, d, e, *e.BoitierID)
	case evenements.UtilisateurDroits, evenements.UtilisateurDesactive:
		if e.SujetID == nil {
			return nil
		}
		if err := revoir(ctx, d, e, *e.SujetID, nil); err != nil {
			return err
		}
		if e.Type == evenements.UtilisateurDesactive {
			if u, _, err := charger(ctx, d.DB, *e.SujetID); err == nil && u == nil {
				for _, f := range fermeurs() {
					if fc, ok := f.(FermeurCompte); ok {
						fc.FermerCompte(*e.SujetID)
					}
				}
			}
		}
		return nil
	case evenements.UtilisateurCleRetiree:
		if e.SujetID == nil || e.Detail["empreinte"] == "" {
			return nil
		}
		_, nom, err := charger(ctx, d.DB, *e.SujetID)
		if err != nil {
			return err
		}
		n := 0
		for _, f := range fermeurs() {
			if fc, ok := f.(FermeurCle); ok {
				n += fc.FermerCle(*e.SujetID, e.Detail["empreinte"])
			}
		}
		return journaliser(ctx, d, e, nom, nil, n)
	}
	return nil
}

// deplace revoit, pour le boîtier déplacé, chaque compte qui ne voit
// plus son site.
func deplace(ctx context.Context, d *app.Deps, e evenements.Evenement, boitierID int64) error {
	rows, err := d.DB.QueryContext(ctx, `SELECT id FROM utilisateurs ORDER BY id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		errs = append(errs, revoir(ctx, d, e, id, &boitierID))
	}
	return errors.Join(errs...)
}

// revoir ferme, chez chaque Fermeur, ce que le compte a d'ouvert sur des
// boîtiers qu'il ne voit plus (droits relus en base), boîtier par boîtier
// pour journaliser chaque fermeture. seul restreint l'examen à un
// boîtier.
func revoir(ctx context.Context, d *app.Deps, e evenements.Evenement, utilisateurID int64, seul *int64) error {
	u, nom, err := charger(ctx, d.DB, utilisateurID)
	if err != nil {
		return err
	}
	if u.EstAdmin() || (u != nil && u.TousSites) {
		return nil
	}
	sites := map[int64]*int64{}
	voit := func(boitierID int64) bool {
		if seul != nil && boitierID != *seul {
			return true
		}
		site, ok := sites[boitierID]
		if !ok {
			var s sql.NullInt64
			if err := d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ?`, boitierID).Scan(&s); err != nil &&
				!errors.Is(err, sql.ErrNoRows) {
				log.Printf("acces: boîtier %d : %v", boitierID, err)
			}
			if s.Valid {
				site = &s.Int64
			}
			sites[boitierID] = site
		}
		return auth.PeutVoirSite(u, site)
	}
	var errs []error
	for _, f := range fermeurs() {
		// Premier passage sans rien fermer : les boîtiers à revoir.
		var perdus []int64
		f.FermerUtilisateur(utilisateurID, func(b int64) bool {
			if !voit(b) && !slices.Contains(perdus, b) {
				perdus = append(perdus, b)
			}
			return true
		})
		for _, b := range perdus {
			n := f.FermerUtilisateur(utilisateurID, func(x int64) bool { return x != b })
			errs = append(errs, journaliser(ctx, d, e, nom, &b, n))
		}
	}
	return errors.Join(errs...)
}

// charger relit le compte et ses sites ; u est nil s'il n'existe pas ou
// n'est plus actif, nom est rendu dans les deux cas.
func charger(ctx context.Context, db *sql.DB, id int64) (u *app.Utilisateur, nom string, err error) {
	var actif bool
	u = &app.Utilisateur{ID: id}
	err = db.QueryRowContext(ctx, `SELECT nom, email, role, (SELECT droits FROM utilisateur_droits WHERE utilisateur_id = utilisateurs.id), tous_sites, actif FROM utilisateurs WHERE id = ?`, id).
		Scan(&u.Nom, &u.Email, &u.Role, &u.Droits, &u.TousSites, &actif)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !actif {
		return nil, u.Nom, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT site_id FROM sites_visibles WHERE utilisateur_id = ? ORDER BY site_id`, id)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, "", err
		}
		u.Sites = append(u.Sites, s)
	}
	return u, u.Nom, rows.Err()
}

// journaliser écrit une ligne par terminal ou rebond fermé, au nom de
// l'auteur de l'événement : « Léa · boitier.deplace ».
func journaliser(ctx context.Context, d *app.Deps, e evenements.Evenement, nom string, boitierID *int64, n int) error {
	acteur := e.Acteur
	if acteur == "" {
		acteur = "système"
	}
	for range n {
		if err := journal.Ecrire(ctx, d.DB, e.ActeurID, acteur, boitierID, "journal.access_closed", nom+" · "+string(e.Type)); err != nil {
			return err
		}
	}
	return nil
}
