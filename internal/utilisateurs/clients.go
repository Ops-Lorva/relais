package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/notifications"
)

// Client accounts (migration 999_users_client_sites) read the
// documentation of the sites granted to them. They are managed from each
// site's Accès tab: invited by e-mail alone, they choose their name and
// password through the usual invitation, then register a second factor.

// Client input errors; ClientMessage gives their text.
var (
	// ErrNotClient: the e-mail belongs to a technician or an admin, which
	// is never turned into a client nor given a site this way.
	ErrNotClient = errors.New("compte non client")
	// ErrClientNotFound: no client account granted this site.
	ErrClientNotFound = errors.New("client introuvable sur ce site")
)

// Client is a client account in a site's Clients section.
type Client struct {
	ID          int64
	Nom, Email  string
	Actif       bool
	Invitation  string // "" | "attente" | "expiree": invitation not accepted
	DeuxFA      bool   // a second factor is registered
	DerniereCon sql.NullInt64
}

// SiteClients returns the client accounts currently granted site siteID.
func SiteClients(ctx context.Context, d *app.Deps, siteID int64) ([]Client, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT u.id, u.nom, u.email, u.actif, u.mdp_hash = ?,
			(SELECT MAX(i.expire_le) FROM invitations i WHERE i.utilisateur_id = u.id AND i.utilise_le IS NULL AND i.annulee_le IS NULL),
			EXISTS (SELECT 1 FROM totp t WHERE t.utilisateur_id = u.id AND t.confirme_le IS NOT NULL AND t.retire_le IS NULL)
				OR EXISTS (SELECT 1 FROM passkeys p WHERE p.utilisateur_id = u.id AND p.retiree_le IS NULL),
			u.derniere_connexion
		FROM client_sites_current c JOIN utilisateurs u ON u.id = c.user_id AND u.client = 1
		WHERE c.site_id = ? ORDER BY u.actif DESC, u.email, u.id`, mdpInvitation, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	maintenant := time.Now().Unix()
	var l []Client
	for rows.Next() {
		var c Client
		var enAttente bool
		var invitation sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Nom, &c.Email, &c.Actif, &enAttente, &invitation, &c.DeuxFA, &c.DerniereCon); err != nil {
			return nil, err
		}
		switch {
		case !enAttente:
		case invitation.Valid && invitation.Int64 > maintenant:
			c.Invitation = "attente"
		default:
			c.Invitation = "expiree"
		}
		l = append(l, c)
	}
	return l, rows.Err()
}

// ClientInvited is the outcome of InviteClient: Lien, the invitation link
// to show once when no mail went out; Nouveau, a new account; Invite, an
// invitation went out (new account, or one not yet accepted).
type ClientInvited struct {
	Email, Lien     string
	Nouveau, Invite bool
}

// InviteClient grants site siteID to the client account of email, on
// behalf of u: the account is created in language langue (u's if it is
// not offered) and invited if it does not exist; an existing client gets
// the site (and a new invitation if it never accepted the previous one,
// otherwise a mail telling it), its language unchanged. ErrNotClient for
// a technician's or an admin's e-mail; errEmail, ErrSiteInconnu for an
// invalid input.
func InviteClient(r *http.Request, d *app.Deps, siteID int64, email, langue string, u *app.Utilisateur) (ClientInvited, error) {
	ctx := r.Context()
	email = strings.ToLower(strings.TrimSpace(email))
	if !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n") {
		return ClientInvited{}, errEmail
	}
	if !slices.Contains(i18n.Langues, langue) {
		langue = i18n.LangueDe(ctx)
	}
	res := ClientInvited{Email: email}
	var id int64
	var site string
	var enAttente, accorde, actifAccepte bool
	err := func() error {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := tx.QueryRowContext(ctx, `SELECT nom FROM sites WHERE id = ?`, siteID).Scan(&site); errors.Is(err, sql.ErrNoRows) {
			return ErrSiteInconnu
		} else if err != nil {
			return err
		}
		var client, actif bool
		var hash string
		err = tx.QueryRowContext(ctx, `SELECT id, client, actif, mdp_hash FROM utilisateurs WHERE email = ?`, email).Scan(&id, &client, &actif, &hash)
		maintenant := time.Now().Unix()
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// The name is the address until the invitee chooses one.
			x, err := tx.ExecContext(ctx, `INSERT INTO utilisateurs (email, nom, role, tous_sites, mdp_hash, langue, actif, cree_le, client)
				VALUES (?, ?, 'technicien', 0, ?, ?, 1, ?, 1)`, email, email, mdpInvitation, langue, maintenant)
			if err != nil {
				return err
			}
			if id, err = x.LastInsertId(); err != nil {
				return err
			}
			res.Nouveau, enAttente = true, true
		case err != nil:
			return err
		case !client:
			return ErrNotClient
		default:
			enAttente = actif && hash == mdpInvitation
			actifAccepte = actif && hash != mdpInvitation
		}
		x, err := tx.ExecContext(ctx, `INSERT INTO client_sites (user_id, site_id, granted_by, granted_at)
			SELECT ?1, ?2, ?3, ?4 WHERE NOT EXISTS (SELECT 1 FROM client_sites_current WHERE user_id = ?1 AND site_id = ?2)`,
			id, siteID, u.ID, maintenant)
		if err != nil {
			return err
		}
		n, err := x.RowsAffected()
		if err != nil {
			return err
		}
		accorde = n == 1
		return tx.Commit()
	}()
	if err != nil {
		return ClientInvited{}, err
	}
	if res.Nouveau {
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.user_created", email+" ("+app.RoleClient+") · "+email); err != nil {
			return ClientInvited{}, err
		}
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.client_site_granted", email+" · "+site); err != nil {
		return ClientInvited{}, err
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"nom": email}})
	switch {
	case enAttente:
		c, err := inviterPour(r, d, id, u, site)
		if err != nil {
			return ClientInvited{}, err
		}
		res.Invite, res.Lien = true, c.Lien
	case actifAccepte && accorde:
		// The login link on the public URL only, never on the request's Host.
		connexion := ""
		if base := strings.TrimSuffix(d.Cfg.URLPublique, "/"); base != "" {
			connexion = base + "/login"
		}
		if _, err := notifications.SendClientSiteGranted(ctx, d, id, connexion, u.Nom, site); err != nil {
			log.Printf("utilisateurs: mise en file de l'accès du compte %d : %v", id, err)
		}
	}
	return res, nil
}

// clientDuSite returns the e-mail of client account id if it is currently
// granted site siteID; ErrClientNotFound otherwise.
func clientDuSite(ctx context.Context, d *app.Deps, siteID, id int64) (email, site string, err error) {
	err = d.DB.QueryRowContext(ctx, `SELECT u.email, s.nom FROM client_sites_current c JOIN utilisateurs u ON u.id = c.user_id AND u.client = 1
		JOIN sites s ON s.id = c.site_id WHERE c.site_id = ? AND c.user_id = ?`, siteID, id).Scan(&email, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrClientNotFound
	}
	return email, site, err
}

// RevokeClientSite removes site siteID from client account id, on behalf
// of u; its other sites stay. The row stays, dated. A client left without
// any site is removed: see removeClientWithoutSite.
func RevokeClientSite(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID, id int64) error {
	email, site, err := clientDuSite(ctx, d, siteID, id)
	if err != nil {
		return err
	}
	var removed bool
	err = func() error {
		tx, err := d.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		maintenant := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE client_sites SET revoked_at = ? WHERE user_id = ? AND site_id = ? AND revoked_at IS NULL`,
			maintenant, id, siteID); err != nil {
			return err
		}
		if removed, err = removeClientWithoutSite(ctx, tx, id, maintenant); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		return err
	}
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.client_site_revoked", email+" · "+site); err != nil {
		return err
	}
	if removed {
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.client_removed", email); err != nil {
			return err
		}
	}
	d.Evenements.Publier(evenements.Evenement{Type: evenements.UtilisateurDroits, Quand: time.Now(), SujetID: &id, ActeurID: &u.ID,
		Acteur: u.Nom, Detail: map[string]string{"nom": email}})
	return nil
}

// removeClientWithoutSite removes client account id once it has no site
// left: disabled, its sessions closed, its pending invitations cancelled
// and its address suffixed, so the address is free again (a team account,
// or a new client invitation that starts from scratch). The row stays for
// the audit log, as everywhere in the hub. It reports whether the account
// was removed.
func removeClientWithoutSite(ctx context.Context, tx *sql.Tx, id, maintenant int64) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE utilisateurs SET email = email || '#removed-' || id, actif = 0,
		desactive_le = IFNULL(desactive_le, ?1) WHERE id = ?2 AND client = 1 AND email NOT LIKE '%#removed-%'
		AND NOT EXISTS (SELECT 1 FROM client_sites_current c WHERE c.user_id = ?2)`, maintenant, id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions_web SET expire_le = ? WHERE utilisateur_id = ? AND expire_le > ?`, maintenant, id, maintenant); err != nil {
		return false, err
	}
	return true, annulerInvitations(ctx, tx, id, maintenant)
}

// SetClientActive disables or reactivates client account id, granted
// site siteID, on behalf of u, as the Users screen does for the others.
func SetClientActive(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID, id int64, actif bool) error {
	if _, _, err := clientDuSite(ctx, d, siteID, id); err != nil {
		return err
	}
	return appliquerEtat(ctx, d, u, id, actif)
}

// ReinviteClient sends client account id, granted site siteID, a new
// invitation; the old one is cancelled. ErrDejaAcceptee if it has its
// password.
func ReinviteClient(r *http.Request, d *app.Deps, u *app.Utilisateur, siteID, id int64) (ClientInvited, error) {
	email, site, err := clientDuSite(r.Context(), d, siteID, id)
	if err != nil {
		return ClientInvited{}, err
	}
	c, err := inviterPour(r, d, id, u, site)
	if err != nil {
		return ClientInvited{}, err
	}
	return ClientInvited{Email: email, Lien: c.Lien, Invite: true}, nil
}

// CheckSiteClient returns ErrClientNotFound unless id is a client account
// granted site siteID.
func CheckSiteClient(ctx context.Context, d *app.Deps, siteID, id int64) error {
	_, _, err := clientDuSite(ctx, d, siteID, id)
	return err
}

// ClientMessage returns the displayed text of a client input error, and
// its HTTP code; ok false for an internal error.
func ClientMessage(ctx context.Context, err error) (message string, code int, ok bool) {
	switch {
	case errors.Is(err, ErrNotClient):
		return i18n.TC(ctx, "clients.error.not_client"), http.StatusConflict, true
	case errors.Is(err, errEmail):
		return messageErreur(ctx, err), http.StatusBadRequest, true
	case errors.Is(err, ErrDejaAcceptee):
		return messageErreur(ctx, err), http.StatusConflict, true
	}
	return "", 0, false
}
