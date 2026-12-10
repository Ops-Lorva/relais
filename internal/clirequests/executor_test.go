package clirequests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/console"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/scrub"
)

// Secrets of the fake device's credential: never in a result, the
// journal, an error nor the stored output.
const (
	testPassword = "pass-Zq81x"
	testEnable   = "enable-Kv02w"
)

// fakeSession is a device's command line: replies[cmd] is its output;
// errs[cmd] ends the command with that error; block, if set, holds every
// command until it is closed.
type fakeSession struct {
	o      *fakeOpener
	closed bool
	id     int64
}

func (s *fakeSession) Run(cmd string, acceptPrompts bool, timeout time.Duration, maxBytes int) (aide.Output, error) {
	s.o.mu.Lock()
	s.o.ran = append(s.o.ran, cmd)
	s.o.timeouts = append(s.o.timeouts, timeout)
	s.o.accepts = append(s.o.accepts, acceptPrompts)
	block := s.o.block
	prompts := s.o.prompts[cmd]
	s.o.mu.Unlock()
	if block != nil {
		<-block
	}
	var out aide.Output
	// A prompt is answered only when prompts are accepted.
	if len(prompts) > 0 {
		if !acceptPrompts {
			return out, aide.ErrConfirmPrompt
		}
		out.Prompts = prompts
	}
	size := 0
	for _, l := range s.o.replies[cmd] {
		if size+len(l) > maxBytes {
			out.Truncated = true
			break
		}
		out.Lines = append(out.Lines, l)
		size += len(l) + 1
	}
	return out, s.o.errs[cmd]
}

func (s *fakeSession) Scrubber() *scrub.Scrubber { return scrub.New(testPassword, testEnable) }

func (s *fakeSession) Close(context.Context) error {
	s.o.mu.Lock()
	defer s.o.mu.Unlock()
	if !s.closed {
		s.closed = true
		s.o.closed++
		res, err := s.o.d.DB.Exec(`INSERT INTO sessions_terminal (boitier_id, port_id, type, debut) VALUES (?, ?, 'ssh', 1)`, s.o.targets[0].BoxID, s.o.targets[0].Connection)
		if err != nil {
			return err
		}
		s.id, _ = res.LastInsertId()
	}
	return nil
}

func (s *fakeSession) SessionID() int64 {
	s.o.mu.Lock()
	defer s.o.mu.Unlock()
	return s.id
}

// fakeOpener replaces console.OpenCLI: it records each opening.
// prompts[cmd]: the prompts cmd asks, answered only when accepted;
// accepts: the acceptPrompts of each command run.
type fakeOpener struct {
	d        *app.Deps
	mu       sync.Mutex
	replies  map[string][]string
	errs     map[string]error
	prompts  map[string][]aide.Prompt
	timeouts []time.Duration
	accepts  []bool
	openErr  error
	block    chan struct{}
	targets  []console.CLITarget
	users    []int64
	ran      []string
	closed   int
}

func (o *fakeOpener) open(_ context.Context, _ *app.Deps, u *app.Utilisateur, t console.CLITarget) (cliSession, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.targets = append(o.targets, t)
	o.users = append(o.users, u.ID)
	if o.openErr != nil {
		return nil, o.openErr
	}
	return &fakeSession{o: o}, nil
}

func (o *fakeOpener) opened() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.targets)
}

// bench: the fixture of store_test.go made runnable: Lea (technician of
// the site, with api.cles) owns the key; ssh:10.0.0.2 declared on the
// box, online; the device's credential is the site's.
type bench struct {
	*fixture
	t      *testing.T
	opener *fakeOpener
	group  int64
	events chan evenements.Evenement
}

func newBench(t *testing.T) *bench {
	t.Helper()
	b := &bench{fixture: newFixture(t), t: t, opener: &fakeOpener{replies: map[string][]string{}, errs: map[string]error{}, prompts: map[string][]aide.Prompt{}}}
	b.opener.d = b.d
	b.exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (2, 'api.cles', 1)`)
	b.exec(`UPDATE utilisateurs SET tous_sites = 0 WHERE id = ?`, b.user)
	b.group = apptest.AccorderGroupe(t, b.d.DB, b.user, "Nord", b.site)
	b.exec(`UPDATE boitiers SET version_agent = '1.5.1' WHERE id = ?`, b.box)
	b.exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, cle_hote, ajoutee_le, platform, credential_id) VALUES (?, 'ssh', '10.0.0.2', 22, 'ssh-ed25519 AAAA', 1, 'ios', ?)`, b.box, b.credential)
	b.exec(`UPDATE site_equipements SET identifiant_id = ? WHERE id = ?`, b.credential, b.equip)
	b.d.Agents.(*apptest.FauxAgents).Connecter(b.box)
	b.events = make(chan evenements.Evenement, 16)
	b.d.Evenements.Abonner(func(e evenements.Evenement) { b.events <- e })
	previous := openCLI
	openCLI = b.opener.open
	t.Cleanup(func() {
		waitIdle(b.d)
		openCLI = previous
	})
	return b
}

func (b *bench) exec(q string, args ...any) int64 {
	b.t.Helper()
	res, err := b.d.DB.Exec(q, args...)
	if err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// owner returns the key's owner as the MCP server loads it.
func (b *bench) owner() *app.Utilisateur {
	b.t.Helper()
	u, _, err := auth.UtilisateurActif(context.Background(), b.d, b.user)
	if err != nil || u == nil {
		b.t.Fatalf("owner: %v", err)
	}
	return u
}

func (b *bench) submit(cmds ...string) (*Request, error) {
	b.t.Helper()
	return Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip,
		Commands: cmds, Purpose: "check the uplink", Wait: 5 * time.Second})
}

// submitAccepting submits cmds with accept_prompts set.
func (b *bench) submitAccepting(cmds ...string) *Request {
	b.t.Helper()
	r, err := Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip,
		Commands: cmds, Purpose: "save", AcceptPrompts: true, Wait: 5 * time.Second})
	if err != nil {
		b.t.Fatalf("submit %q: %v", cmds, err)
	}
	return r
}

func (b *bench) mustSubmit(cmds ...string) *Request {
	b.t.Helper()
	r, err := b.submit(cmds...)
	if err != nil {
		b.t.Fatalf("submit %q: %v", cmds, err)
	}
	return r
}

// final waits until request id is no longer running nor approved.
func (b *bench) final(id string) *Request {
	b.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r, err := Get(context.Background(), b.d, id)
		if err != nil {
			b.t.Fatal(err)
		}
		if r.Status != StatusRunning && r.Status != StatusApproved {
			return r
		}
	}
	b.t.Fatalf("%s still running", id)
	return nil
}

func (b *bench) journal() string {
	b.t.Helper()
	var s strings.Builder
	rows, err := b.d.DB.Query(`SELECT action || ' | ' || IFNULL(acteur, '') || ' | ' || IFNULL(detail, '') FROM journal ORDER BY id`)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var l string
		rows.Scan(&l)
		s.WriteString(l + "\n")
	}
	return s.String()
}

func (b *bench) setNeighbours(v ...agentproto.Voisin) {
	b.t.Helper()
	j, _ := json.Marshal(agentproto.Reseau{Voisins: v})
	b.exec(`UPDATE boitiers SET reseau_json = ? WHERE id = ?`, string(j), b.box)
}

func results(t *testing.T, r *Request) []CommandResult {
	t.Helper()
	l, err := r.Results()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestReadOnlyRunsAtOnce: a read-only batch runs without approval, on the
// device's address through the box where it is declared, with the
// device's credential; its output is scrubbed, filtered by include in the
// hub, stored and journaled.
func TestReadOnlyRunsAtOnce(t *testing.T) {
	b := newBench(t)
	b.opener.replies["show version"] = []string{"Cisco IOS XE 17.9", "uptime is 3 weeks"}
	b.opener.replies["show running-config"] = []string{"hostname sw-core", "enable secret 9 $9$abcdefghijkl", "username admin password 0 " + testPassword,
		"snmp-server community s3cr3t RO", "x " + testEnable}
	r, err := Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip,
		Commands: []string{"show version", "show running-config"}, Include: "uptime|hostname|secret|password|community|x ", Wait: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != StatusDone || r.NeedsApproval || r.Class != cliguard.ReadOnly || r.Mode != ModeApproval || r.SessionID == 0 {
		t.Fatalf("request %+v", r)
	}
	if len(b.opener.targets) != 1 {
		t.Fatalf("opened %d", len(b.opener.targets))
	}
	want := console.CLITarget{BoxID: b.box, Connection: "ssh:10.0.0.2", CredentialID: b.credential, Platform: cliguard.IOS, Reason: "mcp " + r.ID}
	if got := b.opener.targets[0]; got != want || b.opener.users[0] != b.user {
		t.Fatalf("target %+v, user %d", got, b.opener.users[0])
	}
	l := results(t, r)
	if len(l) != 2 || l[0].Command != "show version" || !slices.Equal(l[0].Output, []string{"uptime is 3 weeks"}) {
		t.Fatalf("results %+v", l)
	}
	out := strings.Join(l[1].Output, "\n")
	for _, s := range []string{"$9$abcdefghijkl", testPassword, "s3cr3t", testEnable} {
		if strings.Contains(out, s) || strings.Contains(string(r.Output), s) {
			t.Errorf("%q in the output", s)
		}
	}
	if !strings.Contains(out, "hostname sw-core") || !strings.Contains(out, scrub.Mask) {
		t.Fatalf("output %q", out)
	}
	j := b.journal()
	for _, m := range []string{"journal.cli_requested | Lea | #", r.ID, "journal.cli_ran | Lea | " + r.ID + " · show version", "journal.cli_ran | Lea | " + r.ID + " · show running-config"} {
		if !strings.Contains(j, m) {
			t.Errorf("journal without %q:\n%s", m, j)
		}
	}
	if b.opener.closed != 1 {
		t.Fatalf("closed %d", b.opener.closed)
	}
}

// TestApprovalBatchWaits: a batch that is not read-only waits for a human,
// nothing is opened, the site is notified; the commands are shown scrubbed.
func TestApprovalBatchWaits(t *testing.T) {
	b := newBench(t)
	r := b.mustSubmit("conf t", "username x secret 0 hunter2-Lw", "end")
	if r.Status != StatusPending || !r.NeedsApproval || r.Class != cliguard.Approval || r.ExpiresAt == 0 {
		t.Fatalf("request %+v", r)
	}
	if b.opener.opened() != 0 {
		t.Fatal("opened before approval")
	}
	if slices.ContainsFunc(r.CommandsShown, func(c string) bool { return strings.Contains(c, "hunter2-Lw") }) ||
		strings.Contains(b.journal(), "hunter2-Lw") {
		t.Fatalf("typed secret shown: %q", r.CommandsShown)
	}
	select {
	case e := <-b.events:
		if e.Type != evenements.CLIRequestPending || e.Detail["request"] != r.ID || e.Detail["equipment"] != "sw-core" || *e.BoitierID != b.box {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
}

// TestGoModeRuns: in Go mode an approval batch runs at once, a hard one still
// waits for a human.
func TestGoModeRuns(t *testing.T) {
	b := newBench(t)
	if _, err := EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour); err != nil {
		t.Fatal(err)
	}
	r := b.mustSubmit("conf t", "hostname sw-core-2", "end")
	if r.Status != StatusDone || r.NeedsApproval || r.Mode != ModeGo || r.Class != cliguard.Approval {
		t.Fatalf("approval batch in Go mode: %+v", r)
	}
	r = b.mustSubmit("reload")
	if r.Status != StatusPending || !r.NeedsApproval || r.Mode != ModeGo || r.Class != cliguard.Hard {
		t.Fatalf("hard batch in Go mode: %+v", r)
	}
	if b.opener.opened() != 1 {
		t.Fatalf("opened %d", b.opener.opened())
	}
}

// TestBoxPort: the switch port the box is plugged into, named by its
// CDP/LLDP neighbour that is the device: a batch touching it is hard, Go
// mode or not; another port is not.
func TestBoxPort(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	b.setNeighbours(agentproto.Voisin{Nom: "other-switch", Port: "Gi0/1", Adresse: "10.0.0.9"},
		agentproto.Voisin{Nom: "sw-core.clinic.lan", Port: "GigabitEthernet1/0/5", Adresse: "10.0.0.2", Protocole: "cdp"})
	r := b.mustSubmit("conf t", "interface gi1/0/5", "shutdown")
	if r.Status != StatusPending || r.Class != cliguard.Hard {
		t.Fatalf("box port: %+v", r)
	}
	if v := r.Classification[1]; v.Class != cliguard.Hard || v.Reason != cliguard.ReasonBoxPort {
		t.Fatalf("verdicts %+v", r.Classification)
	}
	r = b.mustSubmit("conf t", "interface gi1/0/6", "shutdown")
	if r.Status != StatusDone || r.Class != cliguard.Approval {
		t.Fatalf("another port: %+v", r)
	}
	// A neighbour without an address is not trusted by its name: unknown,
	// any interface is hard.
	b.setNeighbours(agentproto.Voisin{Nom: "SW-CORE", Port: "Gi1/0/7"})
	if r = b.mustSubmit("conf t", "interface range gi1/0/9 - 10", "shutdown"); r.Class != cliguard.Hard {
		t.Fatalf("by name: %+v", r)
	}
	// Read-only stays read-only.
	if r = b.mustSubmit("show interfaces gi1/0/7"); r.Status != StatusDone {
		t.Fatalf("read-only: %+v", r)
	}
}

// TestBoxPortUnknown: when no neighbour of the box is the device, the hub
// cannot tell which port faces the box: any batch entering an interface
// is hard (fail closed); other configuration is not.
func TestBoxPortUnknown(t *testing.T) {
	for _, neighbours := range [][]agentproto.Voisin{nil, {{Nom: "other-switch", Port: "Gi0/1", Adresse: "10.0.0.9"}}} {
		b := newBench(t)
		EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
		b.setNeighbours(neighbours...)
		if r := b.mustSubmit("conf t", "interface gi1/0/40", "description printer"); r.Status != StatusPending || r.Class != cliguard.Hard {
			t.Fatalf("%v: interface: %+v", neighbours, r)
		}
		if r := b.mustSubmit("conf t", "ntp server 10.0.0.1", "end"); r.Status != StatusDone {
			t.Fatalf("%v: other: %+v", neighbours, r)
		}
		// The box's VLAN is not known: removing or shutting a VLAN is hard.
		if r := b.mustSubmit("conf t", "no vlan 10", "end"); r.Class != cliguard.Hard || r.Classification[1].Reason != cliguard.ReasonBoxPort {
			t.Fatalf("%v: no vlan: %+v", neighbours, r.Classification)
		}
		if r := b.mustSubmit("conf t", "vlan 10", "shutdown", "end"); r.Class != cliguard.Hard || r.Classification[2].Reason != cliguard.ReasonBoxPort {
			t.Fatalf("%v: vlan shutdown: %+v", neighbours, r.Classification)
		}
	}
}

// TestPlatformFromConnection: the platform and the credential are the
// declared connection's, set by a person; what an API key may edit (the
// equipment record's brand, model, type, credential) changes nothing. A
// connection without a platform: every line waits for a human.
func TestPlatformFromConnection(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	// Relabelled as a Linux server: still the connection's IOS.
	b.exec(`UPDATE site_equipements SET marque = 'Proxmox', modele = 'VE', type = 'serveur', identifiant_id = NULL WHERE id = ?`, b.equip)
	r := b.mustSubmit("uptime")
	if r.Platform != string(cliguard.IOS) || r.Class != cliguard.Approval || r.CredentialID != b.credential {
		t.Fatalf("relabelled record: %+v", r)
	}
	// No platform on the connection: unknown, hard, even in Go mode, even
	// if the record says Cisco.
	b.exec(`UPDATE site_equipements SET marque = 'Cisco', modele = 'C9200L', type = 'switch' WHERE id = ?`, b.equip)
	b.exec(`UPDATE connexions_declarees SET platform = ''`)
	r = b.mustSubmit("show clock")
	if r.Status != StatusPending || r.Class != cliguard.Hard || r.Classification[0].Reason != cliguard.ReasonUnknownPlatform || r.Platform != string(cliguard.Unknown) {
		t.Fatalf("no platform: %+v", r)
	}
	// Approved, it runs: the record changed in between, not the connection.
	b.exec(`UPDATE site_equipements SET marque = 'Aruba', modele = '2930F' WHERE id = ?`, b.equip)
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	if r = b.final(r.ID); r.Status != StatusDone {
		t.Fatalf("approved: %s %s", r.Status, r.Error)
	}
	if got := b.opener.targets[len(b.opener.targets)-1]; got.Platform != cliguard.Unknown || got.CredentialID != b.credential {
		t.Fatalf("opened %+v", got)
	}
}

// TestBoxPortWrongNeighbour: a neighbour matched only through what the
// equipment record says (an address of its interfaces, its name), which
// an AI may edit, does not name the box's port: the neighbour is then
// unknown and any interface change is hard. Only a neighbour announcing
// the declared connection's address does.
func TestBoxPortWrongNeighbour(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	b.exec(`UPDATE site_equipements SET interfaces = '[{"nom":"vlan9","adresse":"10.0.0.9"}]' WHERE id = ?`, b.equip)
	b.setNeighbours(agentproto.Voisin{Nom: "other-switch", Port: "Gi0/1", Adresse: "10.0.0.9"},
		agentproto.Voisin{Nom: "third-switch", Port: "Gi0/2", Adresse: "10.0.0.8"})
	if r := b.mustSubmit("conf t", "interface gi1/0/5", "shutdown"); r.Class != cliguard.Hard {
		t.Fatalf("matched by a record's address: %+v", r.Classification)
	}
	b.setNeighbours(agentproto.Voisin{Nom: "sw-core", Port: "Gi1/0/7"}, agentproto.Voisin{Nom: "x", Port: "Gi0/2", Adresse: "10.0.0.8"})
	if r := b.mustSubmit("conf t", "interface gi1/0/5", "shutdown"); r.Class != cliguard.Hard {
		t.Fatalf("matched by the record's name: %+v", r.Classification)
	}
	b.setNeighbours(agentproto.Voisin{Nom: "renamed", Port: "Gi1/0/7", Adresse: "10.0.0.2"}, agentproto.Voisin{Nom: "x", Port: "Gi0/2", Adresse: "10.0.0.8"})
	if r := b.mustSubmit("conf t", "interface gi1/0/5", "shutdown"); r.Class != cliguard.Approval {
		t.Fatalf("matched by the connection's address: %+v", r.Classification)
	}
}

// TestBoxPortScripted: an interface named in a quoted string of a
// script is a change of the box's port (unknown neighbour: any interface);
// a read-only line in a mixed batch never is, whatever it names.
func TestBoxPortScripted(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	b.setNeighbours(agentproto.Voisin{Nom: "sw-core", Port: "Gi1/0/5", Adresse: "10.0.0.2"})
	r := b.mustSubmit("conf t", "x \"interface gi1/0/5\"", "end")
	if r.Class != cliguard.Hard || r.Classification[1].Reason != cliguard.ReasonBoxPort {
		t.Fatalf("quoted box port: %+v", r.Classification)
	}
	b.setNeighbours()
	r = b.mustSubmit("show ip interface brief", "conf t", "ntp server 10.0.0.1", "end")
	if r.Status != StatusDone || r.Classification[0].Class != cliguard.ReadOnly {
		t.Fatalf("read-only line in a mixed batch: %s %+v", r.Status, r.Classification)
	}
}

// TestApproveRuns: the key's owner approves their own request; it runs
// once, the approver journaled.
func TestApproveRuns(t *testing.T) {
	b := newBench(t)
	r := b.mustSubmit("conf t", "hostname sw-core-2", "end")
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	r = b.final(r.ID)
	if r.Status != StatusDone || r.DecidedBy != b.user {
		t.Fatalf("%+v", r)
	}
	if !slices.Equal(b.opener.ran, []string{"conf t", "hostname sw-core-2", "end"}) {
		t.Fatalf("ran %q", b.opener.ran)
	}
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); !errors.Is(err, ErrState) {
		t.Fatalf("twice: %v", err)
	}
	if !strings.Contains(b.journal(), "journal.cli_approved | Lea | "+r.ID) {
		t.Fatal(b.journal())
	}
}

// TestApprovedTimeout: an approved request runs with the per-command
// timeout given at submission, not the default.
func TestApprovedTimeout(t *testing.T) {
	b := newBench(t)
	r, err := Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip,
		Commands: []string{"conf t", "end"}, Timeout: 90 * time.Second})
	if err != nil || r.Timeout != 90*time.Second {
		t.Fatalf("%v %+v", err, r)
	}
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	b.final(r.ID)
	if len(b.opener.timeouts) != 2 || b.opener.timeouts[0] != 90*time.Second {
		t.Fatalf("timeouts %v", b.opener.timeouts)
	}
}

// TestNoLineIsAnAnswer: in a batch a human approved, a line after a
// command that asks a question is run as a command, never sent as its
// answer; without accept_prompts the question fails the request.
func TestNoLineIsAnAnswer(t *testing.T) {
	b := newBench(t)
	b.opener.prompts["copy running-config startup-config"] = []aide.Prompt{{Text: "Destination filename [startup-config]?"}}
	r := b.mustSubmit("show clock", "copy running-config startup-config", "y", "show version")
	if r.AcceptPrompts {
		t.Fatal("accept_prompts set by default")
	}
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	r = b.final(r.ID)
	if r.Status != StatusFailed || r.Error != ErrorConfirmPrompt || b.opener.closed != 1 ||
		!slices.Equal(b.opener.ran, []string{"show clock", "copy running-config startup-config"}) || slices.Contains(b.opener.accepts, true) {
		t.Fatalf("%s %q ran %q accepts %v closed %d", r.Status, r.Error, b.opener.ran, b.opener.accepts, b.opener.closed)
	}
	if strings.Contains(b.journal(), "cli_prompt_answered") {
		t.Fatal(b.journal())
	}
}

// TestAcceptPrompts: with accept_prompts, a batch a human approved, or
// one run in Go mode, has its prompts answered by the driver; each
// answered prompt is reported, scrubbed, in its command's result and
// journaled. A read-only batch nobody approved outside Go mode does not
// answer them; a hard batch still waits for a human in Go mode.
func TestAcceptPrompts(t *testing.T) {
	b := newBench(t)
	b.opener.prompts["copy running-config startup-config"] = []aide.Prompt{{Text: "Destination filename [" + testPassword + "]?"}}
	b.opener.prompts["show clock"] = []aide.Prompt{{Text: "Save? [yes/no]:", Answer: "yes"}}
	r := b.submitAccepting("copy running-config startup-config", "show clock")
	if r.Status != StatusPending || !r.AcceptPrompts {
		t.Fatalf("%s accept %v", r.Status, r.AcceptPrompts)
	}
	if got, _ := Get(context.Background(), b.d, r.ID); !got.AcceptPrompts {
		t.Fatal("accept_prompts not stored")
	}
	if !strings.Contains(b.journal(), "accept_prompts") {
		t.Fatal(b.journal())
	}
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	r = b.final(r.ID)
	if r.Status != StatusDone || !slices.Equal(b.opener.accepts, []bool{true, true}) {
		t.Fatalf("%s %q accepts %v", r.Status, r.Error, b.opener.accepts)
	}
	l := results(t, r)
	if len(l) != 2 || !slices.Equal(l[0].Prompts, []AnsweredPrompt{{Prompt: "Destination filename [" + scrub.Mask + "]?", Answered: "Enter"}}) ||
		!slices.Equal(l[1].Prompts, []AnsweredPrompt{{Prompt: "Save? [yes/no]:", Answered: "yes"}}) {
		t.Fatalf("results %+v", l)
	}
	j := b.journal()
	if !strings.Contains(j, "journal.cli_prompt_answered | Lea | "+r.ID+" · Destination filename ["+scrub.Mask+"]? → Enter") ||
		!strings.Contains(j, "journal.cli_prompt_answered | Lea | "+r.ID+" · Save? [yes/no]: → yes") || strings.Contains(j, testPassword) ||
		strings.Contains(string(r.Output), testPassword) {
		t.Fatal(j)
	}

	// Read-only, approval mode, nobody approved: prompts not answered.
	b = newBench(t)
	b.submitAccepting("show clock")
	if !slices.Equal(b.opener.accepts, []bool{false}) {
		t.Fatalf("read-only accepts %v", b.opener.accepts)
	}

	// Go mode: answered without a human; a hard batch still waits.
	b = newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	b.opener.prompts["copy running-config startup-config"] = []aide.Prompt{{Text: "Destination filename [startup-config]?"}}
	r = b.submitAccepting("copy running-config startup-config")
	if r.Status != StatusDone || !slices.Equal(b.opener.accepts, []bool{true}) {
		t.Fatalf("Go mode: %s %q accepts %v", r.Status, r.Error, b.opener.accepts)
	}
	if r = b.submitAccepting("reload"); r.Status != StatusPending || b.opener.opened() != 1 {
		t.Fatalf("hard in Go mode: %s, opened %d", r.Status, b.opener.opened())
	}
}

// TestApproveRights: an approver must see the site, act on it and have
// ssh.declare; refusing needs the same; nothing is decided otherwise.
func TestApproveRights(t *testing.T) {
	b := newBench(t)
	r := b.mustSubmit("conf t", "end")
	noSSH := b.owner()
	delete(noSSH.Droits, "ssh.declare")
	if err := Approve(context.Background(), b.d, noSSH, r.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("without ssh.declare: %v", err)
	}
	elsewhere := b.owner()
	elsewhere.Sites = []int64{b.site + 100}
	if err := Approve(context.Background(), b.d, elsewhere, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("site not seen: %v", err)
	}
	if err := Refuse(context.Background(), b.d, elsewhere, r.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refuse, site not seen: %v", err)
	}
	if err := Approve(context.Background(), b.d, nil, r.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("nobody: %v", err)
	}
	if got, _ := Get(context.Background(), b.d, r.ID); got.Status != StatusPending {
		t.Fatalf("status %s", got.Status)
	}
	if err := Refuse(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(context.Background(), b.d, r.ID); got.Status != StatusRefused || got.DecidedBy != b.user {
		t.Fatalf("%+v", got)
	}
	if b.opener.opened() != 0 || !strings.Contains(b.journal(), "journal.cli_refused | Lea | "+r.ID) {
		t.Fatalf("opened %d\n%s", b.opener.opened(), b.journal())
	}
}

// TestExecutionTimeChecks: everything is checked again when an approved
// request runs; a state that changed since the submission fails it
// before anything is opened.
func TestExecutionTimeChecks(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(b *bench)
		want   string
	}{
		{"key revoked", func(b *bench) { b.exec(`UPDATE cles_api SET revoque_le = 1 WHERE id = ?`, b.key) }, ErrorKeyRevoked},
		{"owner disabled", func(b *bench) { b.exec(`UPDATE utilisateurs SET actif = 0 WHERE id = ?`, b.user) }, ErrorRights},
		{"owner lost ssh.declare", func(b *bench) {
			b.exec(`UPDATE groupe_droits SET retire_le = 1 WHERE groupe_id = 2 AND droit = 'ssh.declare'`)
		}, ErrorRights},
		{"owner lost api.cles", func(b *bench) {
			b.exec(`UPDATE groupe_droits SET retire_le = 1 WHERE groupe_id = 2 AND droit = 'api.cles'`)
		}, ErrorRights},
		{"owner lost the site", func(b *bench) { apptest.ArchiverGroupe(b.t, b.d.DB, b.group) }, ErrorRights},
		{"box offline", func(b *bench) { b.d.Agents.(*apptest.FauxAgents).Deconnecter(b.box) }, ErrorBoxOffline},
		{"box revoked", func(b *bench) { b.exec(`UPDATE boitiers SET revoque_le = 1 WHERE id = ?`, b.box) }, ErrorTargetChanged},
		{"box moved", func(b *bench) {
			s := b.exec(`INSERT INTO sites (nom, cree_le) VALUES ('Ailleurs', 1)`)
			b.exec(`UPDATE boitiers SET site_id = ? WHERE id = ?`, s, b.box)
		}, ErrorTargetChanged},
		{"connection removed", func(b *bench) { b.exec(`UPDATE connexions_declarees SET retiree_le = 1`) }, ErrorTargetChanged},
		{"address changed", func(b *bench) { b.exec(`UPDATE site_equipements SET adresse = '10.0.0.3' WHERE id = ?`, b.equip) }, ErrorTargetChanged},
		{"device removed", func(b *bench) { b.exec(`UPDATE site_equipements SET retire_le = 1 WHERE id = ?`, b.equip) }, ErrorTargetChanged},
		{"platform changed on the connection", func(b *bench) {
			b.exec(`UPDATE connexions_declarees SET platform = 'aos-cx'`)
		}, ErrorTargetChanged},
		{"credential changed on the connection", func(b *bench) {
			c := b.exec(`INSERT INTO identifiants (nom, portee, site_id, cree_le) VALUES ('other', 'site', ?, 1)`, b.site)
			b.exec(`UPDATE connexions_declarees SET credential_id = ?`, c)
		}, ErrorTargetChanged},
		{"credential detached", func(b *bench) { b.exec(`UPDATE connexions_declarees SET credential_id = NULL`) }, ErrorTargetChanged},
		{"credential archived", func(b *bench) { b.exec(`UPDATE identifiants SET archive_le = 1 WHERE id = ?`, b.credential) }, ErrorTargetChanged},
		{"class changed", func(b *bench) {
			b.setNeighbours(agentproto.Voisin{Nom: "sw-core", Port: "Gi1/0/5", Adresse: "10.0.0.2"})
		}, ErrorClassChanged},
		{"host key", func(b *bench) { b.opener.openErr = fmt.Errorf("x: %w", console.ErrCLIHostKey) }, ErrorHostKey},
		{"device refuses", func(b *bench) { b.opener.openErr = console.ErrCLIAuth }, ErrorAuth},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t)
			b.setNeighbours(agentproto.Voisin{Nom: "sw-core", Port: "Gi1/0/1", Adresse: "10.0.0.2"})
			r := b.mustSubmit("conf t", "interface gi1/0/5", "description uplink")
			if r.Class != cliguard.Approval {
				t.Fatalf("class %s", r.Class)
			}
			approver := b.owner()
			c.change(b)
			if err := Approve(context.Background(), b.d, approver, r.ID); err != nil {
				t.Fatal(err)
			}
			r = b.final(r.ID)
			if r.Status != StatusFailed || r.Error != c.want {
				t.Fatalf("%s %q, want failed %q", r.Status, r.Error, c.want)
			}
			if len(b.opener.ran) != 0 {
				t.Fatalf("ran %q", b.opener.ran)
			}
			if b.opener.openErr == nil && b.opener.opened() != 0 {
				t.Fatalf("opened %d", b.opener.opened())
			}
		})
	}
}

// TestGoExpiredBeforeRunning: a Go-mode request that has not run yet when
// Go mode is off again goes back to waiting for a human; it is not run.
func TestGoExpiredBeforeRunning(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	ctx := context.Background()
	u := b.owner()
	e := executorOf(b.d)
	// Prepared as Submit does, then Go mode turned off before it runs.
	r := b.fixture.request("conf t", "hostname x", "end")
	r.Mode, r.NeedsApproval, r.UserID = ModeGo, false, u.ID
	if err := Create(ctx, b.d, r); err != nil {
		t.Fatal(err)
	}
	if err := DisableGo(ctx, b.d, b.key, b.user); err != nil {
		t.Fatal(err)
	}
	e.run(ctx, b.d, r.ID)
	got, _ := Get(ctx, b.d, r.ID)
	if got.Status != StatusPending || !got.NeedsApproval || got.ExpiresAt == 0 || b.opener.opened() != 0 {
		t.Fatalf("%+v, opened %d", got, b.opener.opened())
	}
}

// TestStopsOnPrompts: a credential, confirmation or unknown prompt, a timeout: the
// session is closed, the request failed, the rest of the batch not run.
func TestStopsOnPrompts(t *testing.T) {
	for err, want := range map[error]string{aide.ErrPasswordPrompt: ErrorPasswordPrompt, aide.ErrConfirmPrompt: ErrorConfirmPrompt,
		aide.ErrUnknownPrompt: ErrorUnknownPrompt, aide.ErrTimeout: ErrorTimeout, errors.New("eof " + testPassword): ErrorConnectionLost} {
		b := newBench(t)
		b.opener.errs["show interfaces"] = err
		r := b.mustSubmit("show version", "show interfaces", "show clock")
		if r.Status != StatusFailed || r.Error != want || !slices.Equal(b.opener.ran, []string{"show version", "show interfaces"}) || b.opener.closed != 1 {
			t.Fatalf("%v: %s %q ran %q closed %d", err, r.Status, r.Error, b.opener.ran, b.opener.closed)
		}
		if l := results(t, r); len(l) != 2 || l[1].Error != want {
			t.Fatalf("%v: results %+v", err, l)
		}
		if strings.Contains(string(r.Output), testPassword) || strings.Contains(b.journal(), testPassword) {
			t.Fatalf("%v: secret leaked", err)
		}
	}
}

// TestOutputBounds: 64 KiB per command, 256 KiB per request.
func TestOutputBounds(t *testing.T) {
	b := newBench(t)
	line := strings.Repeat("x", 1000)
	big := make([]string, 100)
	for i := range big {
		big[i] = line
	}
	cmds := []string{"show version", "show clock", "show interfaces", "show ip route", "show vlan"}
	for _, c := range cmds {
		b.opener.replies[c] = big
	}
	r := b.mustSubmit(cmds...)
	total := 0
	for _, x := range results(t, r) {
		n := 0
		for _, l := range x.Output {
			n += len(l) + 1
		}
		if n > MaxOutputPerCommand || !x.Truncated {
			t.Fatalf("%s: %d bytes, truncated %v", x.Command, n, x.Truncated)
		}
		total += n
	}
	if total > MaxOutputPerRequest || !r.Truncated {
		t.Fatalf("total %d, truncated %v", total, r.Truncated)
	}
}

// TestConcurrency: one execution per connection, two per box; a third is
// refused at once ("busy, retry"), without a request.
func TestConcurrency(t *testing.T) {
	b := newBench(t)
	now := time.Now().Unix()
	var equips []int64
	for i, a := range []string{"10.0.0.3", "10.0.0.4"} {
		equips = append(equips, b.exec(`INSERT INTO site_equipements (site_id, nom, type, marque, modele, adresse, identifiant_id, cree_le, modifie_le)
			VALUES (?, ?, 'switch', 'Cisco', 'C9200L', ?, ?, ?, ?)`, b.site, fmt.Sprintf("sw-%d", i), a, b.credential, now, now))
		b.exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, cle_hote, ajoutee_le, platform, credential_id) VALUES (?, 'ssh', ?, 22, 'k', 1, 'ios', ?)`, b.box, a, b.credential)
	}
	b.opener.block = make(chan struct{})
	submit := func(equip int64) (*Request, error) {
		return Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: equip,
			Commands: []string{"show clock"}, Wait: time.Millisecond})
	}
	if r, err := submit(b.equip); err != nil || r.Status != StatusRunning {
		t.Fatalf("first: %v %+v", err, r)
	}
	if _, err := submit(b.equip); !errors.Is(err, ErrBusy) {
		t.Fatalf("same connection: %v", err)
	}
	if _, err := submit(equips[0]); err != nil {
		t.Fatalf("second connection: %v", err)
	}
	if _, err := submit(equips[1]); !errors.Is(err, ErrBusy) {
		t.Fatalf("third on the box: %v", err)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM cli_requests`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d requests", n)
	}
	close(b.opener.block)
	waitIdle(b.d)
	if _, err := submit(equips[1]); err != nil {
		t.Fatalf("after: %v", err)
	}
}

// TestPendingLimit: five requests waiting per account at most.
func TestPendingLimit(t *testing.T) {
	b := newBench(t)
	for i := 0; i < MaxPendingPerUser; i++ {
		b.mustSubmit("conf t", "end")
	}
	if _, err := b.submit("conf t", "end"); !errors.Is(err, ErrTooManyPending) {
		t.Fatalf("%v", err)
	}
	if _, err := b.submit("show clock"); err != nil {
		t.Fatalf("read-only still runs: %v", err)
	}
}

// TestSubmitRefusals: what the hub refuses before creating a request.
func TestSubmitRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*bench, *Submission, *app.Utilisateur)
		want   error
	}{
		{"no command", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Commands = nil }, ErrInvalid},
		{"control character", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Commands = []string{"show clock\rreload"} }, ErrInvalid},
		{"bad include", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Include = "(" }, ErrInvalid},
		{"long include", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Include = strings.Repeat("a", MaxIncludeLen+1) }, ErrInvalid},
		{"long purpose", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Purpose = strings.Repeat("a", MaxPurposeLen+1) }, ErrInvalid},
		{"timeout", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Timeout = MaxCommandTimeout + time.Second }, ErrInvalid},
		{"revoked key", func(b *bench, _ *Submission, _ *app.Utilisateur) { b.exec(`UPDATE cles_api SET revoque_le = 1`) }, ErrKeyRevoked},
		{"another's key", func(b *bench, s *Submission, _ *app.Utilisateur) {
			s.APIKeyID = b.exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'x', 'h2', 1)`, b.other)
		}, ErrKeyRevoked},
		{"site not seen", func(b *bench, _ *Submission, u *app.Utilisateur) { u.Sites = nil }, ErrNotFound},
		{"without ssh.declare", func(_ *bench, _ *Submission, u *app.Utilisateur) { delete(u.Droits, "ssh.declare") }, ErrForbidden},
		{"without api.cles", func(_ *bench, _ *Submission, u *app.Utilisateur) { delete(u.Droits, "api.cles") }, ErrForbidden},
		{"device of another site", func(b *bench, s *Submission, _ *app.Utilisateur) {
			o := b.exec(`INSERT INTO sites (nom, cree_le) VALUES ('Sud', 1)`)
			s.EquipmentID = b.exec(`INSERT INTO site_equipements (site_id, nom, type, cree_le, modifie_le) VALUES (?, 'x', 'switch', 1, 1)`, o)
		}, ErrNotFound},
		{"no address", func(b *bench, _ *Submission, _ *app.Utilisateur) { b.exec(`UPDATE site_equipements SET adresse = ''`) }, ErrNotDeclared},
		{"not declared", func(b *bench, _ *Submission, _ *app.Utilisateur) {
			b.exec(`UPDATE connexions_declarees SET retiree_le = 1`)
		}, ErrNotDeclared},
		{"protocol not declared", func(_ *bench, s *Submission, _ *app.Utilisateur) { s.Protocol = "telnet" }, ErrNotDeclared},
		{"box not holding it", func(b *bench, s *Submission, _ *app.Utilisateur) {
			s.BoxID = b.exec(`INSERT INTO boitiers (nom, site_id, cree_le) VALUES ('Relais-05', ?, 1)`, b.site)
		}, ErrNotDeclared},
		{"two boxes", func(b *bench, _ *Submission, _ *app.Utilisateur) {
			x := b.exec(`INSERT INTO boitiers (nom, site_id, cree_le) VALUES ('Relais-05', ?, 1)`, b.site)
			b.exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (?, 'ssh', '10.0.0.2', 22, 1)`, x)
		}, ErrAmbiguousBox},
		{"no credential on the connection", func(b *bench, _ *Submission, _ *app.Utilisateur) {
			b.exec(`UPDATE connexions_declarees SET credential_id = NULL`)
		}, ErrNoCredential},
		{"credential out of scope", func(b *bench, _ *Submission, _ *app.Utilisateur) {
			o := b.exec(`INSERT INTO sites (nom, cree_le) VALUES ('Sud', 1)`)
			c := b.exec(`INSERT INTO identifiants (nom, portee, site_id, cree_le) VALUES ('x', 'site', ?, 1)`, o)
			b.exec(`UPDATE connexions_declarees SET credential_id = ?`, c)
		}, ErrNoCredential},
		{"offline", func(b *bench, _ *Submission, _ *app.Utilisateur) { b.d.Agents.(*apptest.FauxAgents).Deconnecter(b.box) }, ErrBoxOffline},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t)
			s := Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip, Commands: []string{"show clock"}, Wait: time.Second}
			u := b.owner()
			c.change(b, &s, u)
			if _, err := Submit(context.Background(), b.d, u, s); !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			var n int
			b.d.DB.QueryRow(`SELECT COUNT(*) FROM cli_requests`).Scan(&n)
			if n != 0 || b.opener.opened() != 0 {
				t.Fatalf("%d requests, %d opened", n, b.opener.opened())
			}
		})
	}
}

// TestChosenBoxAndProtocol: box_id picks one of two boxes; telnet when
// asked; the credential attached to that connection.
func TestChosenBoxAndProtocol(t *testing.T) {
	b := newBench(t)
	x := b.exec(`INSERT INTO boitiers (nom, site_id, version_agent, cree_le) VALUES ('Relais-05', ?, '1.5.1', 1)`, b.site)
	cred := b.exec(`INSERT INTO identifiants (nom, portee, boitier_id, cree_le) VALUES ('box', 'boitier', ?, 1)`, x)
	b.exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le, platform, credential_id) VALUES (?, 'telnet', '10.0.0.2', 23, 1, 'ios', ?)`, x, cred)
	b.d.Agents.(*apptest.FauxAgents).Connecter(x)
	r, err := Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip, BoxID: x,
		Protocol: "telnet", Commands: []string{"show clock"}, Wait: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if r.BoxID != x || r.Connection != "telnet:10.0.0.2" || r.CredentialID != cred || b.opener.targets[0].Connection != "telnet:10.0.0.2" {
		t.Fatalf("%+v", r)
	}
}

// TestResult: only the key and the account that made a request read it;
// it waits for the end within the given delay.
func TestResult(t *testing.T) {
	b := newBench(t)
	b.opener.block = make(chan struct{})
	r, err := Submit(context.Background(), b.d, b.owner(), Submission{APIKeyID: b.key, SiteID: b.site, EquipmentID: b.equip,
		Commands: []string{"show clock"}, Wait: time.Millisecond})
	if err != nil || r.Status != StatusRunning {
		t.Fatalf("%v %+v", err, r)
	}
	ctx := context.Background()
	if got, err := Result(ctx, b.d, b.owner(), b.key, r.ID, 20*time.Millisecond); err != nil || got.Status != StatusRunning {
		t.Fatalf("running: %v %+v", err, got)
	}
	go func() { time.Sleep(50 * time.Millisecond); close(b.opener.block) }()
	if got, err := Result(ctx, b.d, b.owner(), b.key, r.ID, 5*time.Second); err != nil || got.Status != StatusDone {
		t.Fatalf("done: %v %+v", err, got)
	}
	other, _, _ := auth.UtilisateurActif(ctx, b.d, b.other)
	if _, err := Result(ctx, b.d, other, b.key, r.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other account: %v", err)
	}
	if _, err := Result(ctx, b.d, b.owner(), b.key+1, r.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other key: %v", err)
	}
}

// TestMountInterrupts: at the hub's start, what a stopped hub left
// running is failed.
func TestMountInterrupts(t *testing.T) {
	b := newBench(t)
	r := b.fixture.request("show clock")
	if err := Create(context.Background(), b.d, r); err != nil {
		t.Fatal(err)
	}
	Mount(b.d)
	if got, _ := Get(context.Background(), b.d, r.ID); got.Status != StatusFailed || got.Error != ErrorInterrupted {
		t.Fatalf("%+v", got)
	}
}

// TestSecretShowHeld: an output that prints secrets waits for a person,
// Go mode or not; approved, an SNMP community listing comes back with the
// first column of every row masked.
func TestSecretShowHeld(t *testing.T) {
	b := newBench(t)
	EnableGo(context.Background(), b.d, b.key, b.user, b.user, time.Hour)
	b.opener.replies["show snmp community"] = []string{"Community            Group / Access", "QXcomm               network-operator"}
	r := b.mustSubmit("show snmp community")
	if r.Status != StatusPending || r.Class != cliguard.Hard || r.Classification[0].Reason != cliguard.ReasonSecretShow {
		t.Fatalf("secret_show in Go mode: %+v", r)
	}
	if err := Approve(context.Background(), b.d, b.owner(), r.ID); err != nil {
		t.Fatal(err)
	}
	r = b.final(r.ID)
	res, err := r.Results()
	if err != nil || r.Status != StatusDone || len(res) != 1 {
		t.Fatalf("approved: %s %v %+v", r.Status, err, res)
	}
	for _, l := range res[0].Output {
		if strings.Contains(l, "QX") {
			t.Fatalf("community in the output: %q", res[0].Output)
		}
	}
}
