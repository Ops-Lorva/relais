package docsite

// The documentation written from outside its pages (the MCP server): the
// same functions, validation and journal entries as the forms. The caller
// checks that the account sees the site and has the right to document
// it (droits.SiteDocumenter).

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Ops-Lorva/relais/internal/app"
)

// siteByID returns site id; ErrIntrouvable if it does not exist.
func siteByID(ctx context.Context, d *app.Deps, id int64) (site, error) {
	s := site{ID: id}
	err := d.DB.QueryRowContext(ctx, `SELECT nom FROM sites WHERE id = ?`, id).Scan(&s.Nom)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrIntrouvable
	}
	return s, err
}

// SaveNetwork creates (zero ID) or modifies network r of the site, as the
// network window does; returns its id.
func SaveNetwork(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, r Reseau) (int64, error) {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	r.SiteID = siteID
	return ecrireReseau(ctx, d, u, s, r)
}

// SaveEquipment creates (zero ID) or modifies device e of the site, as
// the sheet's form does (catalog model included); portCountGiven false
// keeps the current number of ports. Returns its id.
func SaveEquipment(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, e Equipement, portCountGiven bool) (int64, error) {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return 0, err
	}
	e.SiteID = siteID
	return saveEquipment(ctx, d, u, s, &e, portCountGiven)
}

// SavePorts saves the "Ports et interfaces" list of device e of the site,
// as the ports form does.
func SavePorts(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, e Equipement, x SaisiePorts) error {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return err
	}
	return ecrirePorts(ctx, d, u, s, e, x)
}

// PlaceInRack puts device equipmentID into rack rackID of the site, from
// unit position (the bottom one) over height units, as the rack view
// does; ErrIntrouvable if the rack is not one of the site's.
func PlaceInRack(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID, rackID, equipmentID int64, position, height int) error {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return err
	}
	b, err := lireBaie(ctx, d, siteID, rackID)
	if err != nil {
		return err
	}
	return placer(ctx, d, u, s, b, equipmentID, position, height)
}

// TakeOutOfRack takes device e of the site out of its rack, as the rack
// view does; nothing to do outside any rack.
func TakeOutOfRack(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, e Equipement) error {
	if e.BaieID == 0 {
		return nil
	}
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return err
	}
	b, err := lireBaie(ctx, d, siteID, e.BaieID)
	if err != nil {
		return err
	}
	return sortir(ctx, d, u, s, b, e.ID)
}

// SaveSurveySchedule sets the automatic survey of network r of the site,
// as the network page's window does; CheckSurveySchedule only checks it.
func SaveSurveySchedule(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, r Reseau, sched SurveySchedule) error {
	s, err := siteByID(ctx, d, siteID)
	if err != nil {
		return err
	}
	return saveSurveySchedule(ctx, d, u, s, r, sched)
}

// CheckSurveySchedule checks the automatic survey of network r of the
// site (the limits of the survey button).
func CheckSurveySchedule(ctx context.Context, d *app.Deps, siteID int64, r Reseau, sched SurveySchedule) error {
	_, err := checkSurveySchedule(ctx, d, siteID, r, sched)
	return err
}
