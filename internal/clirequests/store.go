// Package clirequests holds the command requests an API key makes on a
// site's device through a box (MCP server, step 3): their storage and
// state machine, and the Go mode of a key. Each transition is one
// conditional UPDATE, so of two concurrent actors only one wins; a
// pending request past its expiry is marked expired when read, without
// a goroutine. Nothing is deleted.
package clirequests

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/cliguard"
)

// Status is the state of a request.
type Status string

const (
	StatusPending   Status = "pending"
	StatusApproved  Status = "approved"
	StatusRefused   Status = "refused"
	StatusExpired   Status = "expired"
	StatusCancelled Status = "cancelled"
	StatusRunning   Status = "running"
	StatusDone      Status = "done"
	StatusFailed    Status = "failed"
)

// Mode of the API key when the request was made.
const (
	ModeApproval = "approval"
	ModeGo       = "go"
)

// PendingTTL: a request not decided in this delay expires.
const PendingTTL = 15 * time.Minute

// ErrorInterrupted: the error of a request a stopped hub left running or
// approved.
const ErrorInterrupted = "interrupted"

var (
	// ErrNotFound: no such request (or not the caller's).
	ErrNotFound = errors.New("clirequests: not found")
	// ErrState: the request is not in the state the transition needs.
	ErrState = errors.New("clirequests: wrong state")
)

// Request is a command request.
type Request struct {
	ID                         string // "c-<16 hex>"
	UserID, APIKeyID           int64
	SiteID, BoxID, EquipmentID int64
	Address, Connection        string // "10.0.0.2", "ssh:10.0.0.2"
	CredentialID               int64
	Platform                   string
	Commands                   []string // as typed by the AI: sealed in the database
	CommandsShown              []string // scrubbed, for the pages and the journal
	Classification             []cliguard.Verdict
	Class                      cliguard.Class
	Mode                       string
	Purpose, Include           string
	Timeout                    time.Duration // per command; 0: DefaultCommandTimeout
	AcceptPrompts              bool          // answer confirmations and defaults (approved or Go only)
	Status                     Status
	NeedsApproval              bool
	CreatedAt, ExpiresAt       int64 // ExpiresAt: 0 without approval
	DecidedBy, DecidedAt       int64
	StartedAt, FinishedAt      int64
	Output                     []byte // scrubbed, sealed in the database
	Truncated                  bool
	Error                      string
	SessionID                  int64
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "c-" + hex.EncodeToString(b), nil
}

// Create records r: pending with its expiry if it needs approval,
// otherwise running at once. Sets ID, Status, CreatedAt, ExpiresAt,
// StartedAt.
func Create(ctx context.Context, d *app.Deps, r *Request) error {
	if r.Mode != ModeApproval && r.Mode != ModeGo {
		return fmt.Errorf("clirequests: mode %q", r.Mode)
	}
	if r.Timeout < 0 || r.Timeout > MaxCommandTimeout {
		return fmt.Errorf("%w: timeout out of range", ErrInvalid)
	}
	id, err := newID()
	if err != nil {
		return err
	}
	cmds, err := json.Marshal(r.Commands)
	if err != nil {
		return err
	}
	sealed, err := d.Cles.Sceller(cmds)
	if err != nil {
		return err
	}
	shown, err := json.Marshal(r.CommandsShown)
	if err != nil {
		return err
	}
	verdicts, err := json.Marshal(r.Classification)
	if err != nil {
		return err
	}
	class, err := r.Class.MarshalText()
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	status, expires, started := StatusRunning, sql.NullInt64{}, sql.NullInt64{Int64: now, Valid: true}
	if r.NeedsApproval {
		status, expires, started = StatusPending, sql.NullInt64{Int64: now + int64(PendingTTL/time.Second), Valid: true}, sql.NullInt64{}
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO cli_requests (id, user_id, api_key_id, site_id, box_id, equipment_id, address,
		connection, credential_id, platform, commands, commands_shown, classification, class, mode, purpose, include, timeout, accept_prompts,
		status, needs_approval, created_at, expires_at, started_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, r.UserID, r.APIKeyID, r.SiteID, r.BoxID, r.EquipmentID, r.Address, r.Connection, r.CredentialID, r.Platform,
		sealed, string(shown), string(verdicts), string(class), r.Mode, r.Purpose, r.Include, int64(r.Timeout/time.Second), r.AcceptPrompts, status, r.NeedsApproval,
		now, expires, started); err != nil {
		return err
	}
	r.ID, r.Status, r.CreatedAt, r.ExpiresAt, r.StartedAt = id, status, now, expires.Int64, started.Int64
	return nil
}

// expire marks expired the pending requests past their expiry.
func expire(ctx context.Context, d *app.Deps) error {
	_, err := d.DB.ExecContext(ctx, `UPDATE cli_requests SET status = 'expired' WHERE status = 'pending' AND expires_at < ?`, time.Now().Unix())
	return err
}

const columns = `id, user_id, api_key_id, site_id, box_id, equipment_id, address, connection, credential_id, platform,
	commands_shown, classification, class, mode, purpose, include, timeout, accept_prompts, status, needs_approval, created_at,
	COALESCE(expires_at, 0), COALESCE(decided_by, 0), COALESCE(decided_at, 0), COALESCE(started_at, 0),
	COALESCE(finished_at, 0), truncated, COALESCE(error, ''), COALESCE(session_id, 0)`

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Request, error) {
	var r Request
	var shown, verdicts, class string
	var timeout int64
	if err := row.Scan(&r.ID, &r.UserID, &r.APIKeyID, &r.SiteID, &r.BoxID, &r.EquipmentID, &r.Address, &r.Connection,
		&r.CredentialID, &r.Platform, &shown, &verdicts, &class, &r.Mode, &r.Purpose, &r.Include, &timeout, &r.AcceptPrompts, &r.Status,
		&r.NeedsApproval, &r.CreatedAt, &r.ExpiresAt, &r.DecidedBy, &r.DecidedAt, &r.StartedAt, &r.FinishedAt,
		&r.Truncated, &r.Error, &r.SessionID); err != nil {
		return nil, err
	}
	r.Timeout = time.Duration(timeout) * time.Second
	if err := json.Unmarshal([]byte(shown), &r.CommandsShown); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(verdicts), &r.Classification); err != nil {
		return nil, err
	}
	if err := r.Class.UnmarshalText([]byte(class)); err != nil {
		return nil, err
	}
	return &r, nil
}

// Get returns request id with its commands and output opened.
func Get(ctx context.Context, d *app.Deps, id string) (*Request, error) {
	if err := expire(ctx, d); err != nil {
		return nil, err
	}
	var cmds, out []byte
	r, err := scan(scannerFunc(func(dest ...any) error {
		return d.DB.QueryRowContext(ctx, `SELECT `+columns+`, commands, output FROM cli_requests WHERE id = ?`, id).
			Scan(append(dest, &cmds, &out)...)
	}))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := d.Cles.Ouvrir(cmds)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(plain, &r.Commands); err != nil {
		return nil, err
	}
	if out != nil {
		if r.Output, err = d.Cles.Ouvrir(out); err != nil {
			return nil, err
		}
	}
	return r, nil
}

type scannerFunc func(...any) error

func (f scannerFunc) Scan(dest ...any) error { return f(dest...) }

// Filter selects requests; zero fields select all.
type Filter struct {
	UserID, APIKeyID, SiteID int64
	Status                   Status
}

// List returns the requests matching f, the most recent first, without
// their commands nor output (CommandsShown only).
func List(ctx context.Context, d *app.Deps, f Filter) ([]Request, error) {
	if err := expire(ctx, d); err != nil {
		return nil, err
	}
	var where []string
	var args []any
	if f.UserID != 0 {
		where, args = append(where, "user_id = ?"), append(args, f.UserID)
	}
	if f.APIKeyID != 0 {
		where, args = append(where, "api_key_id = ?"), append(args, f.APIKeyID)
	}
	if f.SiteID != 0 {
		where, args = append(where, "site_id = ?"), append(args, f.SiteID)
	}
	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, f.Status)
	}
	q := `SELECT ` + columns + ` FROM cli_requests`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := d.DB.QueryContext(ctx, q+` ORDER BY created_at DESC, rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []Request
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		l = append(l, *r)
	}
	return l, rows.Err()
}

// CountPending returns the user's requests waiting for a decision.
func CountPending(ctx context.Context, d *app.Deps, userID int64) (int, error) {
	if err := expire(ctx, d); err != nil {
		return 0, err
	}
	var n int
	err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cli_requests WHERE user_id = ? AND status = 'pending'`, userID).Scan(&n)
	return n, err
}

// transition runs an UPDATE that moves one request; no row: ErrNotFound
// if the request does not exist (for the given owner), ErrState
// otherwise.
func transition(ctx context.Context, d *app.Deps, id string, ownerID int64, query string, args ...any) error {
	if err := expire(ctx, d); err != nil {
		return err
	}
	res, err := d.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	q, a := `SELECT COUNT(*) FROM cli_requests WHERE id = ?`, []any{id}
	if ownerID != 0 {
		q, a = q+` AND user_id = ?`, append(a, ownerID)
	}
	var n int
	if err := d.DB.QueryRowContext(ctx, q, a...).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return ErrState
}

// Decide approves or refuses pending request id, on behalf of
// approverID. The rights and the elevation are the caller's to check.
func Decide(ctx context.Context, d *app.Deps, id string, approverID int64, approve bool) error {
	status := StatusRefused
	if approve {
		status = StatusApproved
	}
	return transition(ctx, d, id, 0, `UPDATE cli_requests SET status = ?, decided_by = ?, decided_at = ? WHERE id = ? AND status = 'pending'`,
		status, approverID, time.Now().Unix(), id)
}

// Cancel cancels pending request id of userID.
func Cancel(ctx context.Context, d *app.Deps, id string, userID int64) error {
	return transition(ctx, d, id, userID, `UPDATE cli_requests SET status = 'cancelled' WHERE id = ? AND user_id = ? AND status = 'pending'`, id, userID)
}

// Start moves approved request id to running.
func Start(ctx context.Context, d *app.Deps, id string) error {
	return transition(ctx, d, id, 0, `UPDATE cli_requests SET status = 'running', started_at = ? WHERE id = ? AND status = 'approved'`,
		time.Now().Unix(), id)
}

// Finish ends running request id: done if errText is empty, failed
// otherwise. output, already scrubbed, is sealed; sessionID 0: none.
func Finish(ctx context.Context, d *app.Deps, id string, output []byte, truncated bool, errText string, sessionID int64) error {
	var sealed []byte
	if output != nil {
		var err error
		if sealed, err = d.Cles.Sceller(output); err != nil {
			return err
		}
	}
	status, errValue := StatusDone, sql.NullString{}
	if errText != "" {
		status, errValue = StatusFailed, sql.NullString{String: errText, Valid: true}
	}
	session := sql.NullInt64{Int64: sessionID, Valid: sessionID != 0}
	return transition(ctx, d, id, 0, `UPDATE cli_requests SET status = ?, finished_at = ?, output = ?, truncated = ?, error = ?, session_id = ?
		WHERE id = ? AND status = 'running'`, status, time.Now().Unix(), sealed, truncated, errValue, session, id)
}

// Interrupt fails, at the hub's start, the requests a stopped hub left
// running or approved; returns their number.
func Interrupt(ctx context.Context, d *app.Deps) (int64, error) {
	res, err := d.DB.ExecContext(ctx, `UPDATE cli_requests SET status = 'failed', error = ?, finished_at = ? WHERE status IN ('running', 'approved')`,
		ErrorInterrupted, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
