package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/clirequests"
	"github.com/Ops-Lorva/relais/internal/store"
)

// commandBench is the bench of mcp_test.go where Léa's group may run
// commands (ssh.declare), SW-01 (192.168.10.2) is a Cisco declared on
// Relais-01 (online) with platform IOS and credential 7 set on the
// connection; the host key was never retained by a human. Léa has a
// second key.
func commandBench(t *testing.T) (*app.Deps, http.Handler) {
	t.Helper()
	d, h, _ := banc(t)
	for _, q := range []string{
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, 'ssh.declare', 1)`,
		`UPDATE site_equipements SET marque = 'Cisco', modele = 'C9200L' WHERE id = 21`,
		`UPDATE boitiers SET version_agent = '1.5.1' WHERE id = 1`,
		`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le, platform, credential_id) VALUES (1, 'ssh', '192.168.10.2', 22, 1, 'ios', 7)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (2, 'Desk', ?, 1)`, store.HashJeton(cleLea2)); err != nil {
		t.Fatal(err)
	}
	return d, h
}

const cleLea2 = "rls_seconde-cle-de-lea"

// commandWriteTools: the command tools that are not read-only.
var commandWriteTools = []string{"run_commands", "cancel_command_request"}

// TestRunCommandsWaits: an approval batch waits for a human in the hub;
// the result says so plainly, with the reason of each line, scrubbed
// lines, and where to approve it. The raw arguments are not journaled.
func TestRunCommandsWaits(t *testing.T) {
	d, h := commandBench(t)
	d.Cfg.URLPublique = "https://relais.example.com"
	m := donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21,
		"commands": []string{"show clock", "conf t", "username ops secret 0 Typed-Secret-77", "end"}, "purpose": "add an account"})
	id, _ := m["request_id"].(string)
	if !strings.HasPrefix(id, "c-") || m["status"] != "pending" || m["outcome"] != "waiting_for_approval" || m["mode"] != "approval" ||
		m["class"] != "approval" || m["approve_at"] != "https://relais.example.com/activity/requests/"+id {
		t.Fatalf("%v", m)
	}
	b, _ := json.Marshal(m)
	for _, want := range []string{`"reason":"config_mode"`, `"command":"username ops secret 0 ●●●●"`, "human", "hub"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("result without %s: %s", want, b)
		}
	}
	if strings.Contains(string(b), "Typed-Secret-77") {
		t.Fatal("typed secret returned")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, 'Typed-Secret-77') > 0 OR instr(detail, 'add an account') > 0`); n != 0 {
		t.Fatal("raw arguments journaled")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_called' AND detail LIKE '%run_commands%'`); n != 1 {
		t.Fatal("call not journaled")
	}

	// get_command_result: the same, for this key only.
	r := donnees(t, h, cleLea, "get_command_result", map[string]any{"request_id": id})
	if r["request_id"] != id || r["outcome"] != "waiting_for_approval" {
		t.Fatalf("%v", r)
	}
	for _, key := range []string{cleLea2, cleAda} {
		if text, isError := appeler(t, h, key, "get_command_result", map[string]any{"request_id": id}); !isError || text != "request not found" {
			t.Errorf("another key: %v %s", isError, text)
		}
		if text, isError := appeler(t, h, key, "cancel_command_request", map[string]any{"request_id": id}); !isError || text != "request not found" {
			t.Errorf("cancel by another key: %v %s", isError, text)
		}
	}
	l := donnees(t, h, cleLea, "list_command_requests", map[string]any{"status": "pending"})
	if b, _ := json.Marshal(l); !strings.Contains(string(b), id) {
		t.Fatalf("list: %s", b)
	}
	if b, _ := json.Marshal(donnees(t, h, cleLea2, "list_command_requests", nil)); strings.Contains(string(b), id) {
		t.Fatalf("list of another key: %s", b)
	}

	// Refused by a human: said plainly.
	ada, _, _ := auth.UtilisateurActif(context.Background(), d, 1)
	if err := clirequests.Refuse(context.Background(), d, ada, id); err != nil {
		t.Fatal(err)
	}
	r = donnees(t, h, cleLea, "get_command_result", map[string]any{"request_id": id})
	if r["outcome"] != "refused" || r["refused_by"] != "Ada" || !strings.Contains(r["message"].(string), "refused") {
		t.Fatalf("%v", r)
	}
	if text, isError := appeler(t, h, cleLea, "cancel_command_request", map[string]any{"request_id": id}); !isError || !strings.Contains(text, "no longer waiting") {
		t.Fatalf("cancel refused: %v %s", isError, text)
	}
}

// TestRunCommandsCancel: the key's owner cancels a waiting request.
func TestRunCommandsCancel(t *testing.T) {
	_, h := commandBench(t)
	m := donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"reload"}})
	if m["class"] != "hard" || m["outcome"] != "waiting_for_approval" {
		t.Fatalf("%v", m)
	}
	r := donnees(t, h, cleLea, "cancel_command_request", map[string]any{"request_id": m["request_id"]})
	if r["status"] != "cancelled" || r["outcome"] != "cancelled" {
		t.Fatalf("%v", r)
	}
}

// TestRunCommandsFails: a read-only batch runs at once; here the host key
// was never retained by a human, so it fails with its error code, said
// plainly.
func TestRunCommandsFails(t *testing.T) {
	_, h := commandBench(t)
	m := donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show version"}, "wait_seconds": 5})
	if m["status"] != "failed" || m["outcome"] != "failed" || m["error"] != "host_key" || !strings.Contains(m["message"].(string), "host key") {
		t.Fatalf("%v", m)
	}
}

// TestRunCommandsRefusals: rights and arguments; never a quoted command.
func TestRunCommandsRefusals(t *testing.T) {
	d, h := commandBench(t)
	for _, c := range []struct {
		key  string
		args map[string]any
		want string
	}{
		{cleLea, map[string]any{"site_id": 2, "equipment_id": 23, "commands": []string{"show clock"}}, "site not found"},
		{cleLea, map[string]any{"site_id": 999, "equipment_id": 23, "commands": []string{"show clock"}}, "site not found"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 23, "commands": []string{"show clock"}}, "equipment not found"},
		{cleNoe, map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"}}, "not allowed"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 20, "commands": []string{"show clock"}}, "not declared"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock\rreload"}}, "invalid"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{}}, "invalid"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"}, "timeout_seconds": 121}, "invalid"},
		{cleLea, map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"}, "wait_seconds": 51}, "invalid"},
	} {
		text, isError := appeler(t, h, c.key, "run_commands", c.args)
		if !isError || !strings.Contains(text, c.want) || strings.Contains(text, "reload") {
			t.Errorf("%v: %v %q", c.args, isError, text)
		}
	}
	d.Agents.(*apptest.FauxAgents).Deconnecter(1)
	if text, isError := appeler(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"}}); !isError || !strings.Contains(text, "offline") {
		t.Errorf("offline: %v %q", isError, text)
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM cli_requests`); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

// TestCommandTargetsAndMode: the reachable devices of a site; the key's
// mode, which the AI reads but cannot change.
func TestCommandTargetsAndMode(t *testing.T) {
	d, h := commandBench(t)
	m := donnees(t, h, cleLea, "list_command_targets", map[string]any{"site_id": 1})
	b, _ := json.Marshal(m)
	for _, want := range []string{`"equipment_id":21`, `"name":"SW-01"`, `"connection":"ssh:192.168.10.2"`, `"box_id":1`, `"box_online":true`, `"platform":"ios"`, `"credential_id":7`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("targets without %s: %s", want, b)
		}
	}
	if text, isError := appeler(t, h, cleLea, "list_command_targets", map[string]any{"site_id": 2}); !isError || text != "site not found" {
		t.Errorf("site 2: %v %s", isError, text)
	}
	if m := donnees(t, h, cleLea, "get_command_mode", nil); m["mode"] != "approval" || m["go_until"] != nil {
		t.Fatalf("%v", m)
	}
	key := entier(t, d, `SELECT id FROM cles_api WHERE hash = ?`, store.HashJeton(cleLea))
	until, err := clirequests.EnableGo(context.Background(), d, key, 2, 2, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	m = donnees(t, h, cleLea, "get_command_mode", nil)
	if m["mode"] != "go" || m["go_until"] != time.Unix(until, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("%v", m)
	}
	// Go mode is the key's: Léa's other key stays in approval mode.
	if m := donnees(t, h, cleLea2, "get_command_mode", nil); m["mode"] != "approval" {
		t.Fatalf("other key: %v", m)
	}
	for _, o := range catalogue {
		if strings.Contains(o.Name, "go") && o.Name != "get_command_mode" || strings.Contains(o.Description, "turn Go mode on") {
			t.Errorf("a tool may turn Go mode on: %s", o.Name)
		}
	}
}

// TestCommandToolAnnotations: running commands reaches the outside world
// and may be destructive.
func TestCommandToolAnnotations(t *testing.T) {
	a := outilsParNom["run_commands"].Annotations
	if a["readOnlyHint"] != false || a["destructiveHint"] != true || a["idempotentHint"] != false || a["openWorldHint"] != true {
		t.Fatalf("%v", a)
	}
	for _, n := range []string{"get_command_result", "list_command_requests", "list_command_targets", "get_command_mode"} {
		if outilsParNom[n].Annotations["readOnlyHint"] != true {
			t.Errorf("%s not read-only", n)
		}
	}
	for _, n := range commandTools {
		if !slices.Contains(nomsOutils, n) {
			t.Errorf("%s not in the catalogue", n)
		}
	}
	for _, s := range []string{"Read-only", "human", "Go mode", "ask", "scrubbed", "never", "accept_prompts"} {
		if !strings.Contains(instructionsServeur, s) {
			t.Errorf("instructions without %q", s)
		}
	}
	if d := outilsParNom["run_commands"].Description; !strings.Contains(d, "accept_prompts") || strings.Contains(d, "lines after") {
		t.Errorf("run_commands description: %s", d)
	}
}

// TestRunCommandsAcceptPrompts: accept_prompts is a boolean, false by
// default, stored with the request and returned; it does not spare a
// batch its approval.
func TestRunCommandsAcceptPrompts(t *testing.T) {
	d, h := commandBench(t)
	if p, _ := outilsParNom["run_commands"].InputSchema["properties"].(map[string]any)["accept_prompts"].(map[string]any); p["type"] != "boolean" {
		t.Fatalf("schema: %v", p)
	}
	m := donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"conf t", "end"}})
	if m["accept_prompts"] != false {
		t.Fatalf("default: %v", m)
	}
	m = donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"reload"}, "accept_prompts": true})
	if m["accept_prompts"] != true || m["outcome"] != "waiting_for_approval" || m["class"] != "hard" {
		t.Fatalf("%v", m)
	}
	r, err := clirequests.Get(context.Background(), d, m["request_id"].(string))
	if err != nil || !r.AcceptPrompts {
		t.Fatalf("stored: %+v %v", r, err)
	}
	if text, isError := appeler(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"end"}, "accept_prompts": "yes"}); !isError {
		t.Fatalf("string accepted: %s", text)
	}
}

// TestRunCommandsRateLimited: over the key's rate, the model is told
// plainly to slow down.
func TestRunCommandsRateLimited(t *testing.T) {
	err := submitError(clirequests.ErrRateLimited)
	if err == nil || !strings.Contains(err.Error(), "too many command requests") || !strings.Contains(err.Error(), "10 minutes") {
		t.Fatalf("%v", err)
	}
}

// TestCommandAccessIsTheConnections: the platform and the credential come
// from the connection a human set; the AI can neither choose a credential
// nor change the class by editing the equipment.
func TestCommandAccessIsTheConnections(t *testing.T) {
	d, h := commandBench(t)
	if text, isError := appeler(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"},
		"credential_id": 7}); !isError || !strings.Contains(text, "invalid") {
		t.Fatalf("credential_id accepted: %v %s", isError, text)
	}
	// Léa's key may also document the site: edit the equipment (whose
	// address is that of an interface, as the hub records it).
	for _, q := range []string{`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, 'site.documenter', 1)`,
		`UPDATE site_equipements SET interfaces = '[{"nom":"Vlan10","adresse":"192.168.10.2"}]' WHERE id = 21`} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if text, isError := appeler(t, h, cleLea, "update_equipment", map[string]any{"site_id": 1, "equipment_id": 21, "brand": "Proxmox", "model": "VE"}); isError {
		t.Fatalf("update_equipment: %s", text)
	}
	m := donnees(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"uptime"}, "wait_seconds": 0})
	if m["class"] != "approval" || m["outcome"] != "waiting_for_approval" {
		t.Fatalf("relabelled equipment: %v", m)
	}
	if _, err := d.DB.Exec(`UPDATE connexions_declarees SET platform = '', credential_id = NULL`); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(donnees(t, h, cleLea, "list_command_targets", map[string]any{"site_id": 1}))
	for _, want := range []string{`"platform":"unknown"`, "every command waits for a human", "no credential is attached"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("targets without %s: %s", want, b)
		}
	}
	if strings.Contains(string(b), `"credential_id"`) {
		t.Errorf("credential of the equipment reported: %s", b)
	}
	if text, isError := appeler(t, h, cleLea, "run_commands", map[string]any{"site_id": 1, "equipment_id": 21, "commands": []string{"show clock"}}); !isError ||
		!strings.Contains(text, "no credential is attached to this connection") {
		t.Fatalf("without a credential: %v %s", isError, text)
	}
}
