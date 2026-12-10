package clirequests

// Submission of a command request by an API key: target resolution,
// classification, the box's own switch port, mode, and either an
// immediate run or a wait for a human's approval.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/scrub"
)

// Limits of a submission.
const (
	MaxIncludeLen         = 200
	MaxPurposeLen         = 500
	DefaultCommandTimeout = 30 * time.Second
	MaxCommandTimeout     = 120 * time.Second
	DefaultWait           = 20 * time.Second
	MaxWait               = 50 * time.Second
	MaxPendingPerUser     = 5
)

// Refusals of Submit; their text never quotes a command.
var (
	// ErrInvalid: a command line, include, purpose or timeout refused
	// (wraps cliguard.InvalidError for a command line).
	ErrInvalid = errors.New("clirequests: invalid request")
	// ErrKeyRevoked: the API key is revoked or not the account's.
	ErrKeyRevoked = errors.New("clirequests: API key revoked")
	// ErrForbidden: the account sees the site but may not run commands
	// there (PeutAgir, ssh.declare, api.cles).
	ErrForbidden = errors.New("clirequests: forbidden")
	// ErrNotDeclared: the device's address is not declared on a box of
	// the site (for the asked protocol or box): declare it from the hub.
	ErrNotDeclared = errors.New("clirequests: address not declared on a box of the site")
	// ErrAmbiguousBox: several boxes or connections reach the device;
	// box_id (and protocol) must be given.
	ErrAmbiguousBox = errors.New("clirequests: several boxes reach the device")
	// ErrNoCredential: no credential attached to the declared connection
	// by a person, or one outside the box's scope.
	ErrNoCredential = errors.New("clirequests: no usable credential")
	// ErrBoxOffline: the box is not connected.
	ErrBoxOffline = errors.New("clirequests: box offline")
	// ErrBusy: no execution slot free on the box or the connection; retry.
	ErrBusy = errors.New("clirequests: busy, retry")
	// ErrTooManyPending: the account already has MaxPendingPerUser
	// requests waiting for a decision.
	ErrTooManyPending = errors.New("clirequests: too many requests waiting for approval")
	// ErrRateLimited: the key made MaxSubmitsPerWindow requests in the
	// last SubmitWindow.
	ErrRateLimited = errors.New("clirequests: too many requests, slow down")
)

// Submission is a command request as the AI makes it.
type Submission struct {
	APIKeyID    int64
	SiteID      int64
	EquipmentID int64
	// BoxID: 0 for the only box of the site where the address is declared.
	BoxID int64
	// Protocol: "", "ssh" or "telnet"; "" prefers ssh.
	Protocol string
	Commands []string
	// Include: RE2 applied by the hub to the scrubbed output, line by line.
	Include string
	Purpose string // shown to the approver as the AI's text
	// AcceptPrompts: answer confirmations and defaults (aide.CLI.Run),
	// once a human approved the batch or in Go mode; never a credential
	// nor an unknown prompt, and it never spares a batch its approval.
	AcceptPrompts bool
	// Timeout per command (0: DefaultCommandTimeout); Wait: how long
	// Submit waits for a running request to end (0: none).
	Timeout, Wait time.Duration
}

// target is a request's resolved target.
type target struct {
	equipment  docsite.Equipement
	address    string
	box        int64
	connection string
	credential int64
	platform   cliguard.Platform
}

// Submit records the request of u through API key s.APIKeyID: a
// read-only batch, or an approval batch in Go mode, runs at once (Submit
// waits up to s.Wait for its end); any other waits for a human
// (cli.request_pending). The rights of u are checked (site seen, acting
// on it, ssh.declare, api.cles); nothing is created on a refusal.
func Submit(ctx context.Context, d *app.Deps, u *app.Utilisateur, s Submission) (*Request, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if err := validate(&s); err != nil {
		return nil, err
	}
	if err := keyOf(ctx, d, s.APIKeyID, u.ID); err != nil {
		return nil, err
	}
	if limited, err := rateLimited(ctx, d, s.APIKeyID); err != nil {
		return nil, err
	} else if limited {
		return nil, ErrRateLimited
	}
	site := s.SiteID
	if !auth.PeutVoirSite(u, &site) {
		return nil, ErrNotFound
	}
	if !mayRun(u, site) {
		return nil, ErrForbidden
	}
	t, err := resolve(ctx, d, s)
	if err != nil {
		return nil, err
	}
	class, verdicts, err := classifyFor(ctx, d, t.platform, s.Commands, t.box, t.address)
	if err != nil {
		return nil, err
	}
	goOn, _, err := GoActive(ctx, d, s.APIKeyID)
	if err != nil {
		return nil, err
	}
	mode := ModeApproval
	if goOn {
		mode = ModeGo
	}
	shown := make([]string, len(s.Commands))
	for i, c := range s.Commands {
		shown[i] = scrub.Command(c)
	}
	r := &Request{UserID: u.ID, APIKeyID: s.APIKeyID, SiteID: site, BoxID: t.box, EquipmentID: t.equipment.ID,
		Address: t.address, Connection: t.connection, CredentialID: t.credential, Platform: string(t.platform),
		Commands: s.Commands, CommandsShown: shown, Classification: verdicts, Class: class, Mode: mode,
		Purpose: scrub.New().Text(s.Purpose), Include: s.Include, Timeout: s.Timeout, AcceptPrompts: s.AcceptPrompts, NeedsApproval: needsApproval(class, goOn)}

	e := executorOf(d)
	if r.NeedsApproval {
		n, err := CountPending(ctx, d, u.ID)
		if err != nil {
			return nil, err
		}
		if n >= MaxPendingPerUser {
			return nil, ErrTooManyPending
		}
		if err := Create(ctx, d, r); err != nil {
			return nil, err
		}
		requested(d, u, r, t.equipment.Nom)
		notifyPending(d, u, r, t.equipment.Nom)
		return r, nil
	}
	release, ok := e.acquire(r.BoxID, r.Connection)
	if !ok {
		return nil, ErrBusy
	}
	if err := Create(ctx, d, r); err != nil {
		release()
		return nil, err
	}
	requested(d, u, r, t.equipment.Nom)
	done := e.start(func() {
		defer release()
		e.run(context.Background(), d, r.ID)
	})
	if s.Wait > 0 {
		wait := time.NewTimer(min(s.Wait, MaxWait))
		defer wait.Stop()
		select {
		case <-done:
		case <-wait.C:
		case <-ctx.Done():
		}
	}
	return Get(ctx, d, r.ID)
}

// needsApproval: anything not read-only needs a human, except an
// approval batch in Go mode; a hard batch always does.
func needsApproval(class cliguard.Class, goOn bool) bool {
	return class != cliguard.ReadOnly && !(goOn && class == cliguard.Approval)
}

// mayRun says whether u may run commands on site's devices through an
// API key.
func mayRun(u *app.Utilisateur, site int64) bool {
	return auth.PeutAgir(u, &site) && u.Peut(droits.SSHDeclare) && u.Peut(droits.APICles)
}

func validate(s *Submission) error {
	if _, _, err := cliguard.Classify(cliguard.Unknown, s.Commands); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(s.Include) > MaxIncludeLen {
		return fmt.Errorf("%w: include longer than %d characters", ErrInvalid, MaxIncludeLen)
	}
	if s.Include != "" {
		if _, err := regexp.Compile(s.Include); err != nil {
			return fmt.Errorf("%w: include is not a valid regular expression", ErrInvalid)
		}
	}
	if utf8.RuneCountInString(s.Purpose) > MaxPurposeLen || !utf8.ValidString(s.Purpose) ||
		strings.IndexFunc(s.Purpose, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) >= 0 {
		return fmt.Errorf("%w: purpose refused", ErrInvalid)
	}
	if s.Timeout < 0 || s.Timeout > MaxCommandTimeout || s.Timeout%time.Second != 0 {
		return fmt.Errorf("%w: timeout out of range", ErrInvalid)
	}
	if s.Protocol != "" && s.Protocol != "ssh" && s.Protocol != "telnet" {
		return fmt.Errorf("%w: protocol", ErrInvalid)
	}
	return nil
}

// keyOf checks that API key id is in service and belongs to user.
func keyOf(ctx context.Context, d *app.Deps, id, user int64) error {
	var n int
	if err := d.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM cles_api WHERE id = ? AND utilisateur_id = ? AND revoque_le IS NULL`, id, user).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrKeyRevoked
	}
	return nil
}

// resolve finds the device, the box and the declared connection that
// reach its address, and the platform and credential a person set on
// that connection. The equipment record, which an API key may edit, only
// designates the connection by its address: its brand, model, type and
// credential decide nothing.
func resolve(ctx context.Context, d *app.Deps, s Submission) (target, error) {
	e, err := docsite.LireEquipement(ctx, d, s.SiteID, s.EquipmentID)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return target{}, ErrNotFound
	}
	if err != nil {
		return target{}, err
	}
	t := target{equipment: e}
	a, err := netip.ParseAddr(strings.TrimSpace(e.Adresse))
	if err != nil || a.Zone() != "" {
		return target{}, ErrNotDeclared
	}
	t.address = a.String()
	rows, err := d.DB.QueryContext(ctx, `SELECT id FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY id`, s.SiteID)
	if err != nil {
		return target{}, err
	}
	var boxes []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return target{}, err
		}
		boxes = append(boxes, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return target{}, err
	}
	type candidate struct {
		box        int64
		connection connexions.DeclaredConnection
	}
	var found []candidate
	for _, box := range boxes {
		if s.BoxID != 0 && box != s.BoxID {
			continue
		}
		declared, err := connexions.DeclaredAccess(ctx, d, box)
		if err != nil {
			return target{}, err
		}
		for _, kind := range []string{"ssh", "telnet"} {
			i := slices.IndexFunc(declared, func(c connexions.DeclaredConnection) bool { return c.Value == kind+":"+t.address })
			if (s.Protocol == "" || s.Protocol == kind) && i >= 0 {
				found = append(found, candidate{box, declared[i]})
				break // ssh first when no protocol is asked
			}
		}
	}
	switch len(found) {
	case 0:
		return target{}, ErrNotDeclared
	case 1:
	default:
		return target{}, ErrAmbiguousBox
	}
	t.box, t.connection = found[0].box, found[0].connection.Value
	t.platform, t.credential = connectionPlatform(found[0].connection), found[0].connection.CredentialID
	if t.credential <= 0 {
		return target{}, ErrNoCredential
	}
	if _, err := identifiants.ApercuPour(ctx, d, t.box, "", t.credential); errors.Is(err, identifiants.ErrRefuse) {
		return target{}, ErrNoCredential
	} else if err != nil {
		return target{}, err
	}
	if !d.Agents.EnLigne(t.box) {
		return target{}, ErrBoxOffline
	}
	return t, nil
}

// connectionPlatform is the platform a person set on connection c,
// Unknown (nothing read-only) when none is.
func connectionPlatform(c connexions.DeclaredConnection) cliguard.Platform {
	if c.Platform == "" {
		return cliguard.Unknown
	}
	return cliguard.Platform(c.Platform)
}

// classifyFor classifies cmds for platform p on the device at address
// (its declared connection's) reached through box: a line that is not
// read-only and may change the switch port the box is plugged into is
// hard. That port is named by the box's CDP/LLDP neighbour announcing
// address; when none does, the hub cannot tell, and any such line
// entering an interface is hard.
func classifyFor(ctx context.Context, d *app.Deps, p cliguard.Platform, cmds []string, box int64, address string) (cliguard.Class, []cliguard.Verdict, error) {
	class, verdicts, err := cliguard.Classify(p, cmds)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if class == cliguard.ReadOnly {
		return class, verdicts, nil
	}
	ports, known, err := boxPorts(ctx, d, box, address)
	if err != nil {
		return 0, nil, err
	}
	touches := func(line string) bool {
		if !known {
			return cliguard.EntersInterface([]string{line})
		}
		return slices.ContainsFunc(ports, func(port string) bool { return cliguard.TouchesInterface([]string{line}, port) })
	}
	for i, c := range cmds {
		// A read-only line changes no port, whatever it names.
		if verdicts[i].Class == cliguard.Approval && touches(c) {
			verdicts[i].Class, verdicts[i].Reason = cliguard.Hard, cliguard.ReasonBoxPort
			class = cliguard.Hard
		}
	}
	return class, verdicts, nil
}

// boxPorts returns the ports of the device at address (the declared
// connection's) that face box, as the box's CDP/LLDP neighbours announcing
// that management address name them (last state the box reported);
// known: at least one neighbour does. The equipment record (its other
// addresses, its name) is not used: an API key may edit it, and the hub
// cannot tell who last did, so a neighbour it designates could be any.
func boxPorts(ctx context.Context, d *app.Deps, box int64, address string) ([]string, bool, error) {
	var raw sql.NullString
	if err := d.DB.QueryRowContext(ctx, `SELECT reseau_json FROM boitiers WHERE id = ?`, box).Scan(&raw); err != nil {
		return nil, false, err
	}
	var r agentproto.Reseau
	if raw.String != "" {
		if err := json.Unmarshal([]byte(raw.String), &r); err != nil {
			log.Printf("clirequests: box %d: unreadable network state: %v", box, err)
			return nil, false, nil
		}
	}
	neighbours := slices.Clone(r.Voisins)
	if r.Voisin != nil {
		neighbours = append(neighbours, *r.Voisin)
	}
	var ports []string
	known := false
	for _, v := range neighbours {
		if v.Adresse != "" && sameAddress(address, v.Adresse) {
			known = true
			ports = append(ports, v.Port)
		}
	}
	return ports, known, nil
}

func sameAddress(a, b string) bool {
	x, err1 := netip.ParseAddr(strings.TrimSpace(a))
	y, err2 := netip.ParseAddr(strings.TrimSpace(b))
	return err1 == nil && err2 == nil && x.Unmap() == y.Unmap()
}

// requested journals the request (actor: the key's owner), with the
// commands' number only, and accept_prompts when set.
func requested(d *app.Deps, u *app.Utilisateur, r *Request, equipment string) {
	how := "direct"
	if r.NeedsApproval {
		how = "approval"
	}
	if r.AcceptPrompts {
		how += " · accept_prompts"
	}
	writeJournal(d, u.ID, u.Nom, r.BoxID, "journal.cli_requested",
		fmt.Sprintf("#%d %s · %s · %s · %d · %s · %s", r.APIKeyID, r.ID, equipment, r.Connection, len(r.Commands), r.Class, how))
}

func writeJournal(d *app.Deps, actorID int64, actor string, box int64, action, detail string) {
	if err := journal.Ecrire(context.Background(), d.DB, &actorID, actor, &box, action, detail); err != nil {
		log.Printf("clirequests: journal: %v", err)
	}
}
