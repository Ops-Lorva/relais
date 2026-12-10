// Package acces closes the terminals and SSH jumps of a user who loses
// access to a box: box moved, rights removed, account disabled, SSH key
// removed. It listens to the event bus and calls each registered Fermeur
// (console and shell, SSH jump).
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

// Fermeur closes what a user has open on boxes.
type Fermeur interface {
	// FermerUtilisateur closes the user's terminals or jumps to the boxes for
	// which garder returns false, and returns the number of closings.
	FermerUtilisateur(utilisateurID int64, garder func(boitierID int64) bool) int
}

// FermeurCle is a Fermeur that can also close what was opened with an
// SSH key (the jump).
type FermeurCle interface {
	// FermerCle closes what the user opened with the key of the given
	// fingerprint (SHA256:…) and returns the number of jumps closed.
	FermerCle(utilisateurID int64, empreinte string) int
}

// FermeurCompte is a Fermeur that holds connections specific to an
// account, outside any box (the jump host's SSH connection).
type FermeurCompte interface {
	// FermerCompte closes the account's connections (disabled).
	FermerCompte(utilisateurID int64)
}

var (
	mu    sync.Mutex
	liste []Fermeur
)

// Enregistrer adds f to the Fermeurs called at each loss of access.
func Enregistrer(f Fermeur) {
	mu.Lock()
	defer mu.Unlock()
	liste = append(liste, f)
}

// Retirer removes f from the Fermeurs (a test bench that stops).
func Retirer(f Fermeur) {
	mu.Lock()
	defer mu.Unlock()
	liste = slices.DeleteFunc(liste, func(g Fermeur) bool { return g == f })
}

// fermeurs returns a copy of the registered Fermeurs.
func fermeurs() []Fermeur {
	mu.Lock()
	defer mu.Unlock()
	return append([]Fermeur(nil), liste...)
}

// Demarrer subscribes the package to d's event bus, until the end of ctx:
// each loss of access immediately closes what the user must no longer
// have open, one journal line per terminal or jump closed.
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

// traiter closes what an event takes away.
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

// deplace reviews, for the moved box, each account that no longer sees
// its site.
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

// revoir closes, at each Fermeur, what the account has open on boxes it
// no longer sees (rights reread from the database), box by box so as to
// log each closing. seul restricts the review to one box.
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
		// First pass without closing anything: the boxes to review.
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

// charger rereads the account and its sites; u is nil if it does not
// exist or is no longer active, nom is returned in both cases.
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

// journaliser writes one line per terminal or jump closed, in the name of
// the event's author: "Léa · boitier.deplace".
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
