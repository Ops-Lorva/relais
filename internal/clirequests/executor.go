package clirequests

// Execution of command requests: approval and refusal by a human,
// concurrency limits, the checks made again when a request runs, the
// session through the box (console.OpenCLI), scrubbing, the hub-side
// include filter and the journal.

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"log"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/console"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/scrub"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Limits of an execution.
const (
	MaxOutputPerCommand = 64 << 10
	MaxOutputPerRequest = 256 << 10
	MaxRunDuration      = 5 * time.Minute
	// MaxPerBox: executions at once through one box; one per connection.
	MaxPerBox = 2
	// ApprovedSlotWait: how long an approved request waits for a free slot.
	ApprovedSlotWait = 2 * time.Minute
	// maxJournalCommand bounds a command in the journal.
	maxJournalCommand = 200
)

// Errors of a failed request (Request.Error, CommandResult.Error). Never
// a device's text nor a secret.
const (
	ErrorKeyRevoked     = "key_revoked"
	ErrorRights         = "rights"
	ErrorTargetChanged  = "target_changed"
	ErrorClassChanged   = "class_changed"
	ErrorBoxOffline     = "box_offline"
	ErrorBusy           = "busy"
	ErrorHostKey        = "host_key"
	ErrorCredential     = "credential"
	ErrorAuth           = "auth_refused"
	ErrorUnsupported    = "unsupported"
	ErrorUnreachable    = "unreachable"
	ErrorPasswordPrompt = "password_prompt"
	ErrorConfirmPrompt  = "confirm_prompt"
	ErrorUnknownPrompt  = "unknown_prompt"
	ErrorTimeout        = "timeout"
	ErrorConnectionLost = "connection_lost"
	ErrorInternal       = "internal"
)

// CommandResult is the result of one command of a request: its line as
// shown (scrubbed), the device's output (scrubbed, then filtered by
// include), the prompts answered (accept_prompts), whether it was cut,
// its error.
type CommandResult struct {
	Command    string           `json:"command"`
	Output     []string         `json:"device_output"`
	Prompts    []AnsweredPrompt `json:"prompts_answered,omitempty"`
	Truncated  bool             `json:"truncated,omitempty"`
	Error      string           `json:"error,omitempty"`
	DurationMS int64            `json:"duration_ms"`
}

// AnsweredPrompt is a prompt the driver answered: its text, scrubbed, and
// what was sent ("y", "yes", or "Enter").
type AnsweredPrompt struct {
	Prompt   string `json:"prompt"`
	Answered string `json:"answered"`
}

// Results decodes the output of a request that ran; nil before.
func (r *Request) Results() ([]CommandResult, error) {
	if len(r.Output) == 0 {
		return nil, nil
	}
	var l []CommandResult
	err := json.Unmarshal(r.Output, &l)
	return l, err
}

// cliSession is what the executor needs of an open command line
// (console.CLISession).
type cliSession interface {
	Run(cmd string, acceptPrompts bool, timeout time.Duration, maxBytes int) (aide.Output, error)
	Scrubber() *scrub.Scrubber
	Close(ctx context.Context) error
	SessionID() int64
}

// openCLI opens the session; a variable for the tests.
var openCLI = func(ctx context.Context, d *app.Deps, u *app.Utilisateur, t console.CLITarget) (cliSession, error) {
	s, err := console.OpenCLI(ctx, d, u, t)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// executor holds the execution slots of a hub.
type executor struct {
	mu    sync.Mutex
	boxes map[int64]int
	conns map[string]bool
	wg    sync.WaitGroup
}

var executors sync.Map // *app.Deps → *executor

func executorOf(d *app.Deps) *executor {
	e, _ := executors.LoadOrStore(d, &executor{boxes: map[int64]int{}, conns: map[string]bool{}})
	return e.(*executor)
}

// waitIdle waits for the executions in progress (tests).
func waitIdle(d *app.Deps) { executorOf(d).wg.Wait() }

// acquire takes a slot on box and connection if one is free.
func (e *executor) acquire(box int64, connection string) (func(), bool) {
	key := strconv.FormatInt(box, 10) + "/" + connection
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.boxes[box] >= MaxPerBox || e.conns[key] {
		return nil, false
	}
	e.boxes[box]++
	e.conns[key] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.boxes[box]--
			delete(e.conns, key)
		})
	}, true
}

// acquireWait waits up to wait for a slot.
func (e *executor) acquireWait(ctx context.Context, box int64, connection string, wait time.Duration) (func(), bool) {
	end := time.Now().Add(wait)
	for {
		if release, ok := e.acquire(box, connection); ok {
			return release, true
		}
		if time.Now().After(end) {
			return nil, false
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// start runs f in the background; the channel is closed when it returns.
func (e *executor) start(f func()) <-chan struct{} {
	done := make(chan struct{})
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer close(done)
		f()
	}()
	return done
}

// Mount prepares the executor at the hub's start: the requests a stopped
// hub left running or approved are failed (interrupted).
func Mount(d *app.Deps) {
	executorOf(d)
	if n, err := Interrupt(context.Background(), d); err != nil {
		log.Printf("clirequests: interrupted requests: %v", err)
	} else if n > 0 {
		log.Printf("clirequests: %d interrupted requests failed", n)
	}
}

// decidable returns pending request id if approver may decide it: site
// seen (ErrNotFound otherwise), acting on it with ssh.declare
// (ErrForbidden). The elevation is the caller's (page).
func decidable(ctx context.Context, d *app.Deps, approver *app.Utilisateur, id string) (*Request, error) {
	if approver == nil {
		return nil, ErrForbidden
	}
	r, err := Get(ctx, d, id)
	if err != nil {
		return nil, err
	}
	site := r.SiteID
	if !auth.PeutVoirSite(approver, &site) {
		return nil, ErrNotFound
	}
	if !auth.PeutAgir(approver, &site) || !approver.Peut(droits.SSHDeclare) {
		return nil, ErrForbidden
	}
	if r.Status != StatusPending {
		return nil, ErrState
	}
	return r, nil
}

// Approve approves pending request id on behalf of approver, who may be
// the key's owner, and starts it; everything is checked again when it
// runs. Rights: see decidable; the elevation is the page's.
func Approve(ctx context.Context, d *app.Deps, approver *app.Utilisateur, id string) error {
	r, err := decidable(ctx, d, approver, id)
	if err != nil {
		return err
	}
	if err := Decide(ctx, d, id, approver.ID, true); err != nil {
		return err
	}
	writeJournal(d, approver.ID, approver.Nom, r.BoxID, "journal.cli_approved", id+" · "+r.Connection)
	e := executorOf(d)
	e.start(func() {
		ctx := context.Background()
		release, ok := e.acquireWait(ctx, r.BoxID, r.Connection, ApprovedSlotWait)
		if err := Start(ctx, d, id); err != nil {
			if ok {
				release()
			}
			log.Printf("clirequests: %s: start: %v", id, err)
			return
		}
		if !ok {
			finish(ctx, d, id, nil, false, ErrorBusy, 0)
			return
		}
		defer release()
		e.run(ctx, d, id)
	})
	return nil
}

// Refuse refuses pending request id on behalf of approver (rights: see
// decidable; no elevation needed).
func Refuse(ctx context.Context, d *app.Deps, approver *app.Utilisateur, id string) error {
	r, err := decidable(ctx, d, approver, id)
	if err != nil {
		return err
	}
	if err := Decide(ctx, d, id, approver.ID, false); err != nil {
		return err
	}
	writeJournal(d, approver.ID, approver.Nom, r.BoxID, "journal.cli_refused", id+" · "+r.Connection)
	return nil
}

// Result returns request id of u made through key keyID (0: any of u's
// keys); another account's or key's: ErrNotFound. It waits up to wait
// (MaxWait at most) for the request to reach a final state.
func Result(ctx context.Context, d *app.Deps, u *app.Utilisateur, keyID int64, id string, wait time.Duration) (*Request, error) {
	if u == nil {
		return nil, ErrNotFound
	}
	end := time.Now().Add(min(wait, MaxWait))
	for {
		r, err := Get(ctx, d, id)
		if err != nil {
			return nil, err
		}
		if r.UserID != u.ID || (keyID != 0 && r.APIKeyID != keyID) {
			return nil, ErrNotFound
		}
		if Final(r.Status) || !time.Now().Before(end) {
			return r, nil
		}
		select {
		case <-ctx.Done():
			return r, nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Final says whether a request in status s will no longer change.
func Final(s Status) bool {
	switch s {
	case StatusDone, StatusFailed, StatusRefused, StatusExpired, StatusCancelled:
		return true
	}
	return false
}

func finish(ctx context.Context, d *app.Deps, id string, out []byte, truncated bool, code string, session int64) {
	if err := Finish(ctx, d, id, out, truncated, code, session); err != nil {
		log.Printf("clirequests: %s: finish: %v", id, err)
	}
}

// requeue sends running request id, never approved by a human, back to
// waiting for one.
func requeue(ctx context.Context, d *app.Deps, id string) error {
	return transition(ctx, d, id, 0, `UPDATE cli_requests SET status = 'pending', needs_approval = 1, started_at = NULL, expires_at = ?
		WHERE id = ? AND status = 'running' AND decided_by IS NULL`, time.Now().Add(PendingTTL).Unix(), id)
}

// errRequeue: the request may no longer run without a human.
var errRequeue = errors.New("clirequests: needs approval again")

// check verifies again, for running request r, everything Submit
// verified; returns the key's owner, or the error code that fails r
// (errRequeue: back to approval).
func check(ctx context.Context, d *app.Deps, r *Request) (*app.Utilisateur, docsite.Equipement, string, error) {
	var none docsite.Equipement
	if err := keyOf(ctx, d, r.APIKeyID, r.UserID); errors.Is(err, ErrKeyRevoked) {
		return nil, none, ErrorKeyRevoked, nil
	} else if err != nil {
		return nil, none, "", err
	}
	u, _, err := auth.UtilisateurActif(ctx, d, r.UserID)
	if err != nil {
		return nil, none, "", err
	}
	site := r.SiteID
	if u == nil || !auth.PeutVoirSite(u, &site) || !mayRun(u, site) {
		return nil, none, ErrorRights, nil
	}
	var boxSite sql.NullInt64
	err = d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, r.BoxID).Scan(&boxSite)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!boxSite.Valid || boxSite.Int64 != r.SiteID) {
		return nil, none, ErrorTargetChanged, nil
	}
	if err != nil {
		return nil, none, "", err
	}
	e, err := docsite.LireEquipement(ctx, d, r.SiteID, r.EquipmentID)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return nil, none, ErrorTargetChanged, nil
	}
	if err != nil {
		return nil, none, "", err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(e.Adresse))
	kind, _, _ := strings.Cut(r.Connection, ":")
	if err != nil || a.String() != r.Address || r.Connection != kind+":"+r.Address {
		return nil, none, ErrorTargetChanged, nil
	}
	// The platform and the credential are the connection's, as a person
	// set them; the equipment record's brand or model decide nothing.
	declared, err := connexions.DeclaredAccess(ctx, d, r.BoxID)
	if err != nil {
		return nil, none, "", err
	}
	i := slices.IndexFunc(declared, func(c connexions.DeclaredConnection) bool { return c.Value == r.Connection })
	if i < 0 || declared[i].CredentialID != r.CredentialID || string(connectionPlatform(declared[i])) != r.Platform {
		return nil, none, ErrorTargetChanged, nil
	}
	platform := connectionPlatform(declared[i])
	if _, err := identifiants.ApercuPour(ctx, d, r.BoxID, "", r.CredentialID); errors.Is(err, identifiants.ErrRefuse) {
		return nil, none, ErrorTargetChanged, nil
	} else if err != nil {
		return nil, none, "", err
	}
	class, _, err := classifyFor(ctx, d, platform, r.Commands, r.BoxID, r.Address)
	if errors.Is(err, ErrInvalid) || err == nil && class != r.Class {
		return nil, none, ErrorClassChanged, nil
	}
	if err != nil {
		return nil, none, "", err
	}
	if class != cliguard.ReadOnly && r.DecidedBy == 0 {
		goOn, _, err := GoActive(ctx, d, r.APIKeyID)
		if err != nil {
			return nil, none, "", err
		}
		if needsApproval(class, goOn) {
			return u, e, "", errRequeue
		}
	}
	if !d.Agents.EnLigne(r.BoxID) {
		return nil, none, ErrorBoxOffline, nil
	}
	return u, e, "", nil
}

// openError returns the error code of a refused opening.
func openError(err error) string {
	switch {
	case errors.Is(err, console.ErrCLIHostKey):
		return ErrorHostKey
	case errors.Is(err, console.ErrCLICredential):
		return ErrorCredential
	case errors.Is(err, console.ErrCLIAuth):
		return ErrorAuth
	case errors.Is(err, console.ErrCLIOffline):
		return ErrorBoxOffline
	case errors.Is(err, console.ErrCLIUnsupported), errors.Is(err, console.ErrCLIAgentOutdated):
		return ErrorUnsupported
	case errors.Is(err, console.ErrCLINotFound), errors.Is(err, console.ErrCLIForbidden):
		return ErrorRights
	case errors.Is(err, console.ErrCLINotDeclared):
		return ErrorTargetChanged
	}
	return ErrorUnreachable
}

// runError returns the error code of a command that did not end on the
// prompt; the session is then out of step.
func runError(err error) string {
	switch {
	case errors.Is(err, aide.ErrPasswordPrompt):
		return ErrorPasswordPrompt
	case errors.Is(err, aide.ErrConfirmPrompt):
		return ErrorConfirmPrompt
	case errors.Is(err, aide.ErrUnknownPrompt):
		return ErrorUnknownPrompt
	case errors.Is(err, aide.ErrTimeout):
		return ErrorTimeout
	}
	return ErrorConnectionLost
}

// run executes running request id, whose slot the caller holds: checks,
// session, commands one by one (stopping at the first error), scrubbed
// and filtered output, journal. No line is ever sent as an answer: with
// accept_prompts, in a batch a human approved or in Go mode, the driver
// answers confirmations and defaults itself (each reported and
// journaled); otherwise any prompt stops the batch.
func (e *executor) run(ctx context.Context, d *app.Deps, id string) {
	ctx, cancel := context.WithTimeout(ctx, MaxRunDuration)
	defer cancel()
	deadline, _ := ctx.Deadline()
	r, err := Get(ctx, d, id)
	if err != nil {
		log.Printf("clirequests: %s: %v", id, err)
		return
	}
	if r.Status != StatusRunning {
		return
	}
	u, equipment, code, err := check(ctx, d, r)
	switch {
	case errors.Is(err, errRequeue):
		if err := requeue(ctx, d, id); err != nil {
			log.Printf("clirequests: %s: requeue: %v", id, err)
			return
		}
		notifyPending(d, u, r, equipment.Nom)
		return
	case err != nil:
		log.Printf("clirequests: %s: check: %v", id, err)
		finish(ctx, d, id, nil, false, ErrorInternal, 0)
		return
	case code != "":
		finish(ctx, d, id, nil, false, code, 0)
		return
	}
	var include *regexp.Regexp
	if r.Include != "" {
		if include, err = regexp.Compile(r.Include); err != nil {
			finish(ctx, d, id, nil, false, ErrorInternal, 0)
			return
		}
	}
	s, err := openCLI(ctx, d, u, console.CLITarget{BoxID: r.BoxID, Connection: r.Connection, CredentialID: r.CredentialID,
		Platform: cliguard.Platform(r.Platform), Reason: "mcp " + id})
	if err != nil {
		log.Printf("clirequests: %s: open: %v", id, err)
		finish(ctx, d, id, nil, false, openError(err), 0)
		return
	}
	timeout := r.Timeout
	if timeout <= 0 || timeout > MaxCommandTimeout {
		timeout = DefaultCommandTimeout
	}
	accept := r.AcceptPrompts && (r.DecidedBy != 0 || r.Mode == ModeGo)
	var results []CommandResult
	total, truncated, failure := 0, false, ""
	for i, cmd := range r.Commands {
		shown := r.CommandsShown[i]
		writeJournal(d, u.ID, u.Nom, r.BoxID, "journal.cli_ran", id+" · "+cut(shown, maxJournalCommand))
		res := CommandResult{Command: shown, Output: []string{}}
		left := time.Until(deadline)
		if left <= 0 {
			res.Error, failure = ErrorTimeout, ErrorTimeout
			results = append(results, res)
			break
		}
		budget := max(0, min(MaxOutputPerCommand, MaxOutputPerRequest-total))
		start := time.Now()
		out, err := s.Run(cmd, accept, min(timeout, left), budget)
		res.DurationMS = time.Since(start).Milliseconds()
		sc := s.Scrubber()
		for _, p := range out.Prompts {
			a := AnsweredPrompt{Prompt: sc.Line(p.Text), Answered: p.Answer}
			if a.Answered == "" {
				a.Answered = "Enter"
			}
			res.Prompts = append(res.Prompts, a)
			writeJournal(d, u.ID, u.Nom, r.BoxID, "journal.cli_prompt_answered", id+" · "+cut(a.Prompt, maxJournalCommand)+" → "+a.Answered)
		}
		size := 0
		// A fresh scrubber for the output, told which command printed it
		// (an SNMP community listing has its first column masked).
		oc := s.Scrubber().ForCommand(cmd)
		for _, l := range out.Lines {
			l = oc.Line(l)
			if include != nil && !include.MatchString(l) {
				continue
			}
			if size+len(l)+1 > budget {
				out.Truncated = true
				break
			}
			res.Output = append(res.Output, l)
			size += len(l) + 1
		}
		total += size
		res.Truncated = out.Truncated
		truncated = truncated || out.Truncated
		if err != nil {
			res.Error, failure = runError(err), runError(err)
		}
		results = append(results, res)
		if failure != "" {
			break
		}
	}
	if err := s.Close(context.Background()); err != nil {
		log.Printf("clirequests: %s: recording: %v", id, err)
	}
	b, err := json.Marshal(results)
	if err != nil {
		finish(ctx, d, id, nil, false, ErrorInternal, s.SessionID())
		return
	}
	finish(context.Background(), d, id, b, truncated, failure, s.SessionID())
}

// cut bounds s to n bytes, on a character boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
