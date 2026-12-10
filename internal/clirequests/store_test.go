package clirequests

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/cliguard"
)

// fixture is a site with a box, a device, a credential, two accounts and
// an API key of the first one.
type fixture struct {
	d                                  *app.Deps
	user, other, key, site, box, equip int64
	credential                         int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := apptest.Deps(t)
	f := &fixture{d: d}
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := d.DB.Exec(q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	now := time.Now().Unix()
	f.user = exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('lea@example.test', 'Lea', 'technicien', 'x', ?)`, now)
	f.other = exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, cree_le) VALUES ('bruno@example.test', 'Bruno', 'admin', 'x', ?)`, now)
	f.key = exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Laptop', 'h1', ?)`, f.user, now)
	f.site = exec(`INSERT INTO sites (nom, cree_le) VALUES ('Clinique Nord', ?)`, now)
	f.box = exec(`INSERT INTO boitiers (nom, site_id, cree_le) VALUES ('Relais-04', ?, ?)`, f.site, now)
	f.credential = exec(`INSERT INTO identifiants (nom, portee, site_id, cree_le) VALUES ('switches', 'site', ?, ?)`, f.site, now)
	f.equip = exec(`INSERT INTO site_equipements (site_id, nom, type, marque, modele, adresse, cree_le, modifie_le) VALUES (?, 'sw-core', 'switch', 'Cisco', 'C9200L', '10.0.0.2', ?, ?)`, f.site, now, now)
	return f
}

func (f *fixture) request(cmds ...string) *Request {
	class, verdicts, err := cliguard.Classify(cliguard.IOS, cmds)
	if err != nil {
		panic(err)
	}
	return &Request{
		UserID: f.user, APIKeyID: f.key, SiteID: f.site, BoxID: f.box, EquipmentID: f.equip,
		Address: "10.0.0.2", Connection: "ssh:10.0.0.2", CredentialID: f.credential, Platform: string(cliguard.IOS),
		Commands: cmds, CommandsShown: cmds, Classification: verdicts, Class: class, Mode: ModeApproval,
		NeedsApproval: class != cliguard.ReadOnly, Purpose: "check the uplink",
	}
}

func TestCreateAndGet(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.request("show clock", "conf t", "username x secret 0 hunter2", "end")
	r.CommandsShown = []string{"show clock", "conf t", "username x secret 0 ●●●●", "end"}
	r.Timeout = 75 * time.Second
	if err := Create(ctx, f.d, r); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(r.ID, "c-") || len(r.ID) != 18 || r.Status != StatusPending || r.ExpiresAt != r.CreatedAt+int64(PendingTTL/time.Second) {
		t.Fatalf("created %+v", r)
	}
	// The commands typed by the AI are sealed; the column never holds them
	// in clear.
	var raw []byte
	if err := f.d.DB.QueryRow(`SELECT commands FROM cli_requests WHERE id = ?`, r.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("hunter2")) || bytes.Contains(raw, []byte("show clock")) {
		t.Fatal("commands stored in clear")
	}
	g, err := Get(ctx, f.d, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.Commands, r.Commands) || !slices.Equal(g.CommandsShown, r.CommandsShown) || g.Class != cliguard.Approval ||
		g.Mode != ModeApproval || len(g.Classification) != 4 || g.Classification[1].Reason != cliguard.ReasonConfigMode ||
		g.Purpose != "check the uplink" || g.Status != StatusPending || !g.NeedsApproval || g.APIKeyID != f.key ||
		g.Timeout != 75*time.Second {
		t.Fatalf("read back %+v", g)
	}
	if _, err := Get(ctx, f.d, "c-0000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

// TestReadOnlyStartsRunning: a request without approval is created
// running, without expiry.
func TestReadOnlyStartsRunning(t *testing.T) {
	f := newFixture(t)
	r := f.request("show clock")
	if err := Create(context.Background(), f.d, r); err != nil {
		t.Fatal(err)
	}
	if r.Status != StatusRunning || r.ExpiresAt != 0 || r.StartedAt == 0 {
		t.Fatalf("%+v", r)
	}
}

func TestLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.request("reload")
	r.Mode = ModeGo
	if err := Create(ctx, f.d, r); err != nil {
		t.Fatal(err)
	}
	if err := Start(ctx, f.d, r.ID); !errors.Is(err, ErrState) {
		t.Fatalf("start before approval: %v", err)
	}
	if err := Decide(ctx, f.d, r.ID, f.other, true); err != nil {
		t.Fatal(err)
	}
	if err := Decide(ctx, f.d, r.ID, f.other, false); !errors.Is(err, ErrState) {
		t.Fatalf("second decision: %v", err)
	}
	if err := Start(ctx, f.d, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := Start(ctx, f.d, r.ID); !errors.Is(err, ErrState) {
		t.Fatalf("second start: %v", err)
	}
	out := []byte("Proceed with reload? [confirm]\nsecret-looking output")
	if err := Finish(ctx, f.d, r.ID, out, true, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := Finish(ctx, f.d, r.ID, nil, false, "x", 0); !errors.Is(err, ErrState) {
		t.Fatalf("second finish: %v", err)
	}
	var raw []byte
	f.d.DB.QueryRow(`SELECT output FROM cli_requests WHERE id = ?`, r.ID).Scan(&raw)
	if bytes.Contains(raw, []byte("secret-looking")) {
		t.Fatal("output stored in clear")
	}
	g, err := Get(ctx, f.d, r.ID)
	if err != nil || g.Status != StatusDone || g.DecidedBy != f.other || g.DecidedAt == 0 || g.StartedAt == 0 ||
		g.FinishedAt == 0 || !bytes.Equal(g.Output, out) || !g.Truncated || g.Mode != ModeGo || g.Class != cliguard.Hard {
		t.Fatalf("%+v %v", g, err)
	}

	// Refused, then cancelled: only a pending request moves.
	r2 := f.request("conf t")
	Create(ctx, f.d, r2)
	if err := Decide(ctx, f.d, r2.ID, f.user, false); err != nil {
		t.Fatal(err)
	}
	if g, _ := Get(ctx, f.d, r2.ID); g.Status != StatusRefused || g.DecidedBy != f.user {
		t.Fatalf("refused %+v", g)
	}
	r3 := f.request("conf t")
	Create(ctx, f.d, r3)
	if err := Cancel(ctx, f.d, r3.ID, f.other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel by another account: %v", err)
	}
	if err := Cancel(ctx, f.d, r3.ID, f.user); err != nil {
		t.Fatal(err)
	}
	if err := Cancel(ctx, f.d, r3.ID, f.user); !errors.Is(err, ErrState) {
		t.Fatalf("second cancel: %v", err)
	}

	// A failure keeps its error.
	r4 := f.request("show clock")
	Create(ctx, f.d, r4)
	if err := Finish(ctx, f.d, r4.ID, nil, false, "target_changed", 0); err != nil {
		t.Fatal(err)
	}
	if g, _ := Get(ctx, f.d, r4.ID); g.Status != StatusFailed || g.Error != "target_changed" || g.Output != nil {
		t.Fatalf("failed %+v", g)
	}
}

// TestDecideOnce: of concurrent decisions, exactly one wins.
func TestDecideOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.request("conf t")
	Create(ctx, f.d, r)
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if Decide(ctx, f.d, r.ID, f.other, i%2 == 0) == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d decisions won", wins)
	}
}

// TestExpiryOnRead: a pending request past its expiry reads as expired
// and can no longer be decided.
func TestExpiryOnRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := f.request("conf t")
	Create(ctx, f.d, r)
	if _, err := f.d.DB.Exec(`UPDATE cli_requests SET expires_at = ? WHERE id = ?`, time.Now().Unix()-1, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := Decide(ctx, f.d, r.ID, f.other, true); !errors.Is(err, ErrState) {
		t.Fatalf("decision after expiry: %v", err)
	}
	if g, _ := Get(ctx, f.d, r.ID); g.Status != StatusExpired {
		t.Fatalf("status %s", g.Status)
	}
	if n, err := CountPending(ctx, f.d, f.user); err != nil || n != 0 {
		t.Fatalf("pending %d %v", n, err)
	}
}

// TestInterrupt: at start-up, what a stopped hub left running or approved
// fails as interrupted; nothing else moves.
func TestInterrupt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	running := f.request("show clock")
	approved := f.request("conf t")
	pending := f.request("conf t")
	for _, r := range []*Request{running, approved, pending} {
		Create(ctx, f.d, r)
	}
	Decide(ctx, f.d, approved.ID, f.other, true)
	n, err := Interrupt(ctx, f.d)
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	for _, c := range []struct {
		r      *Request
		status Status
		err    string
	}{{running, StatusFailed, ErrorInterrupted}, {approved, StatusFailed, ErrorInterrupted}, {pending, StatusPending, ""}} {
		if g, _ := Get(ctx, f.d, c.r.ID); g.Status != c.status || g.Error != c.err || (c.status == StatusFailed && g.FinishedAt == 0) {
			t.Fatalf("%+v", g)
		}
	}
}

func TestList(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.request("conf t")
	b := f.request("show clock")
	Create(ctx, f.d, a)
	Create(ctx, f.d, b)
	if n, _ := CountPending(ctx, f.d, f.user); n != 1 {
		t.Fatalf("pending %d", n)
	}
	l, err := List(ctx, f.d, Filter{UserID: f.user})
	if err != nil || len(l) != 2 || l[0].ID != b.ID || l[0].Commands != nil {
		t.Fatalf("%+v %v", l, err)
	}
	l, _ = List(ctx, f.d, Filter{SiteID: f.site, Status: StatusPending})
	if len(l) != 1 || l[0].ID != a.ID || !slices.Equal(l[0].CommandsShown, []string{"conf t"}) {
		t.Fatalf("%+v", l)
	}
	if l, _ = List(ctx, f.d, Filter{UserID: f.other}); len(l) != 0 {
		t.Fatalf("other account sees %d", len(l))
	}
}

// TestMigrationOrder: the Go mode migration sorts after the API keys one
// it alters.
func TestMigrationOrder(t *testing.T) {
	if !(goModeMigration > "995_cles_api.sql" && goModeMigration < "996_cli_requests.sql") {
		t.Fatal(goModeMigration)
	}
	f := newFixture(t)
	var n int
	f.d.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version IN (?, '996_cli_requests.sql')`, goModeMigration).Scan(&n)
	if n != 2 {
		t.Fatalf("%d migrations applied", n)
	}
}
