package clirequests

// Pages of the command requests, in Activity: the list and the page of a
// request, where a human approves (under elevation) or refuses it. Who
// may decide a request sees it: its site seen and acted on, with
// ssh.declare; anyone else gets "not found". The commands are shown
// scrubbed, each line holding a masked value marked; as the AI typed
// them only under elevation.

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// listRows bounds the list.
const listRows = 200

// mayDecide says whether u may see and decide the requests of site.
func mayDecide(u *app.Utilisateur, site int64) bool {
	return u != nil && auth.PeutVoirSite(u, &site) && auth.PeutAgir(u, &site) && u.Peut(droits.SSHDeclare)
}

// listRow is a request in the list.
type listRow struct {
	ID              string
	CreatedAt       int64
	Status          Status
	Class           cliguard.Class
	Mode            string
	Site, Equipment string
	Owner, Key      string
	Lines           int
}

type listView struct {
	Rows    []listRow
	Pending bool // ?status=pending
}

// pageList lists the requests the user may decide, the most recent first;
// ?status=pending keeps the waiting ones.
func pageList(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	if !u.Peut(droits.SSHDeclare) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	v := listView{Pending: r.URL.Query().Get("status") == string(StatusPending)}
	err := func() error {
		if err := expire(ctx, d); err != nil {
			return err
		}
		filter, args := auth.FiltreBoitiers(u, "r")
		q := `SELECT r.id, r.created_at, r.status, r.class, r.mode, r.site_id, IFNULL(s.nom, ''), IFNULL(e.nom, ''),
			IFNULL(u.nom, ''), IFNULL(k.nom, ''), json_array_length(r.commands_shown)
			FROM cli_requests r LEFT JOIN sites s ON s.id = r.site_id LEFT JOIN site_equipements e ON e.id = r.equipment_id
			LEFT JOIN utilisateurs u ON u.id = r.user_id LEFT JOIN cles_api k ON k.id = r.api_key_id
			WHERE ` + filter
		if v.Pending {
			q += ` AND r.status = 'pending'`
		}
		rows, err := d.DB.QueryContext(ctx, q+` ORDER BY r.created_at DESC, r.rowid DESC`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() && len(v.Rows) < listRows {
			var x listRow
			var class string
			var site int64
			if err := rows.Scan(&x.ID, &x.CreatedAt, &x.Status, &class, &x.Mode, &site, &x.Site, &x.Equipment, &x.Owner, &x.Key, &x.Lines); err != nil {
				return err
			}
			if err := x.Class.UnmarshalText([]byte(class)); err != nil {
				return err
			}
			if mayDecide(u, site) {
				v.Rows = append(v.Rows, x)
			}
		}
		return rows.Err()
	}()
	if err != nil {
		internalError(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Titre: i18n.TC(ctx, "clirequests.list.title"), Nav: "requests", Donnees: v})
}

// line is a command of the request page.
type line struct {
	N       int
	Command string // scrubbed, or exact under elevation (requestView.Exact)
	Class   cliguard.Class
	Reason  cliguard.Reason
	// Masked: the scrubbed line differs from the typed one; it may hide
	// what the line does (alias exec key reload).
	Masked bool
}

type requestView struct {
	R                                 *Request
	Site, Box                         string
	Equipment, Kind, Brand, Model     string
	Owner, Key, Credential, DecidedBy string
	Lines                             []line
	Results                           []CommandResult
	Pending                           bool
	// Exact: the lines as the AI typed them (under elevation).
	Exact bool
	// Secrets: a line prints secrets (secret_show): its output, returned
	// to the AI once approved, may contain some the scrubbing misses.
	Secrets bool
}

// visible returns request id if u may decide it; ok false otherwise,
// without telling the absent from the invisible.
func visible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id string) (*Request, bool, error) {
	req, err := Get(ctx, d, id)
	if errors.Is(err, ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return req, mayDecide(u, req.SiteID), nil
}

// pageRequest shows a request: target, key and owner, the scrubbed
// commands with the class and reason of each line (marked when a value is
// masked), the AI's purpose (scrubbed when submitted), the decision, the
// scrubbed output.
func pageRequest(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	req, ok, err := visible(ctx, d, app.UtilisateurDe(ctx), r.PathValue("id"))
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "clirequests.error.not_found"))
		return
	}
	showRequest(w, r, d, req, false)
}

// exactCommands shows the request's page with the commands exactly as
// the AI typed them: visible first (404), then under elevation, as for
// approving. Journaled, without the commands.
func exactCommands(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	req, ok, err := visible(r.Context(), d, u, r.PathValue("id"))
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "clirequests.error.not_found"))
		return
	}
	auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) {
		writeJournal(d, u.ID, u.Nom, req.BoxID, "journal.cli_commands_shown", req.ID+" · "+req.Connection)
		showRequest(w, r, d, req, true)
	})(w, r)
}

// showRequest renders the page of req; exact: its commands as typed.
func showRequest(w http.ResponseWriter, r *http.Request, d *app.Deps, req *Request, exact bool) {
	ctx := r.Context()
	typed := req.Commands
	// The commands as the AI typed them are only shown under elevation.
	req.Commands = nil
	v := requestView{R: req, Pending: req.Status == StatusPending, Exact: exact}
	err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(s.nom, ''), IFNULL(b.nom, ''), IFNULL(e.nom, ''), IFNULL(e.type, ''), IFNULL(e.marque, ''),
		IFNULL(e.modele, ''), IFNULL(u.nom, ''), IFNULL(k.nom, ''), IFNULL(i.nom, ''), IFNULL(a.nom, '')
		FROM cli_requests r LEFT JOIN sites s ON s.id = r.site_id LEFT JOIN boitiers b ON b.id = r.box_id
		LEFT JOIN site_equipements e ON e.id = r.equipment_id LEFT JOIN utilisateurs u ON u.id = r.user_id
		LEFT JOIN cles_api k ON k.id = r.api_key_id LEFT JOIN identifiants i ON i.id = r.credential_id
		LEFT JOIN utilisateurs a ON a.id = r.decided_by WHERE r.id = ?`, req.ID).
		Scan(&v.Site, &v.Box, &v.Equipment, &v.Kind, &v.Brand, &v.Model, &v.Owner, &v.Key, &v.Credential, &v.DecidedBy)
	if err != nil {
		internalError(w, r, err)
		return
	}
	for i, c := range req.CommandsShown {
		l := line{N: i + 1, Command: c}
		if i < len(typed) {
			l.Masked = typed[i] != c
			if exact {
				l.Command = typed[i]
			}
		}
		if i < len(req.Classification) {
			l.Class, l.Reason = req.Classification[i].Class, req.Classification[i].Reason
			v.Secrets = v.Secrets || l.Reason == cliguard.ReasonSecretShow
		}
		v.Lines = append(v.Lines, l)
	}
	if v.Results, err = req.Results(); err != nil {
		internalError(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "demande", ui.Page{Titre: v.Equipment + " · " + i18n.TC(ctx, "clirequests.page.title"), Nav: "requests", Donnees: v})
}

// approve approves a request: visible first (404), then under elevation.
func approve(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	u := app.UtilisateurDe(r.Context())
	id := r.PathValue("id")
	if _, ok, err := visible(r.Context(), d, u, id); err != nil {
		internalError(w, r, err)
		return
	} else if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "clirequests.error.not_found"))
		return
	}
	auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) {
		decided(w, r, id, Approve(r.Context(), d, u, id))
	})(w, r)
}

// refuse refuses a request; no elevation needed.
func refuse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id := r.PathValue("id")
	decided(w, r, id, Refuse(r.Context(), d, app.UtilisateurDe(r.Context()), id))
}

// decided answers a decision: back to the request's page, 404 for a
// request the user may not decide, 409 for one already decided.
func decided(w http.ResponseWriter, r *http.Request, id string, err error) {
	switch {
	case err == nil:
		http.Redirect(w, r, "/activity/requests/"+id, http.StatusSeeOther)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "clirequests.error.not_found"))
	case errors.Is(err, ErrState):
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(r.Context(), "clirequests.error.decided"))
	default:
		internalError(w, r, err)
	}
}

func internalError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("clirequests: %s %s: %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
