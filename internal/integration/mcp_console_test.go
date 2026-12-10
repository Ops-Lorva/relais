package integration

// End to end of MCP step 3: an AI runs commands on a site's device
// through the box with its API key; a human approves in Activity, under
// elevation; Go mode is turned on from the API keys card. The hub's
// router (MCP server, requests pages, account pages) behind the real
// authentication middleware; the box is played by the fake agents, whose
// tcp stream leads to a local IOS-like SSH device.

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/clirequests"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/mcp"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

// Secrets of the device: its credential, and what its configuration
// holds. None may reach a result, the journal or a page.
const (
	iosUser      = "netadmin"
	iosPassword  = "Dev-Pass-81kq"
	iosCommunity = "Comm-Secret-44"
	iosHash      = "$9$hJk1Lm2Nn3Pp4Qq5Rr6Ss7Tt8Uu9VvWwXxYyZz0aBbCc"
	mcpKey       = "rls_cle-ia-de-lea"
)

// iosDevice is an IOS-like SSH device: password login, prompt sw-core#
// (sw-core(config)# in configuration mode), echo, a few commands.
type iosDevice struct {
	key ssh.Signer

	mu  sync.Mutex
	got []string // lines received
}

func newIOSDevice(t *testing.T) *iosDevice {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	k, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return &iosDevice{key: k}
}

func (s *iosDevice) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func (s *iosDevice) serve(c net.Conn) {
	defer c.Close()
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if m.User() == iosUser && string(p) == iosPassword {
			return nil, nil
		}
		return nil, io.EOF
	}}
	cfg.AddHostKey(s.key)
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, requests, err := nch.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range requests {
				r.Reply(r.Type == "pty-req" || r.Type == "shell", nil)
			}
		}()
		go s.shell(ch)
	}
}

func (s *iosDevice) shell(ch ssh.Channel) {
	defer ch.Close()
	prompt := "sw-core#"
	w := func(x string) { io.WriteString(ch, x) }
	w("\r\n" + prompt)
	r := bufio.NewReader(ch)
	var line []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return
		}
		if b != '\r' {
			if b != '\n' {
				line = append(line, b)
				ch.Write([]byte{b})
			}
			continue
		}
		l := string(line)
		line = line[:0]
		s.mu.Lock()
		s.got = append(s.got, l)
		s.mu.Unlock()
		w("\r\n")
		switch {
		case l == "show version":
			w("Cisco IOS XE Software, Version 17.09.04\r\nsw-core uptime is 3 weeks, 2 days\r\n")
		case l == "show running-config":
			w("hostname sw-core\r\nenable secret 9 " + iosHash + "\r\nusername " + iosUser + " privilege 15 password 0 " + iosPassword +
				"\r\nsnmp-server community " + iosCommunity + " RO\r\nend\r\n")
		case l == "conf t":
			prompt = "sw-core(config)#"
			w("Enter configuration commands, one per line.  End with CNTL/Z.\r\n")
		case l == "end":
			prompt = "sw-core#"
		}
		w(prompt)
	}
}

// pipeFlux is the box's tcp stream to the device.
type pipeFlux struct{ net.Conn }

func (pipeFlux) Taille(int, int) error { return nil }
func (pipeFlux) Break() error          { return nil }

type mcpBench struct {
	t      *testing.T
	d      *app.Deps
	h      http.Handler
	dev    *iosDevice
	key    int64
	box    int64
	site   int64
	equip  int64
	lea    int64
	bruno  int64
	tokens map[int64]string
}

func newMCPBench(t *testing.T) *mcpBench {
	t.Helper()
	d := apptest.Deps(t)
	b := &mcpBench{t: t, d: d, dev: newIOSDevice(t), tokens: map[int64]string{}}
	seal := func(v string) []byte {
		c, err := d.Cles.Sceller([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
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
	b.lea = exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, tous_sites, cree_le) VALUES ('lea@example.test', 'Lea', 'technicien', '!', 0, ?)`, now)
	b.bruno = exec(`INSERT INTO utilisateurs (email, nom, role, mdp_hash, tous_sites, cree_le) VALUES ('bruno@example.test', 'Bruno', 'admin', '!', 1, ?)`, now)
	exec(`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (2, 'api.cles', 1)`)
	b.site = exec(`INSERT INTO sites (nom, cree_le) VALUES ('Clinique Nord', ?)`, now)
	site := b.site
	apptest.AccorderGroupe(t, d.DB, b.lea, "Nord", site)
	box := exec(`INSERT INTO boitiers (nom, site_id, version_agent, cree_le) VALUES ('Relais-04', ?, '1.5.1', ?)`, site, now)
	cred := exec(`INSERT INTO identifiants (nom, portee, site_id, utilisateur, mdp, cree_le, modifie_le) VALUES ('switches', 'site', ?, ?, ?, ?, ?)`,
		site, seal(iosUser), seal(iosPassword), now, now)
	b.equip = exec(`INSERT INTO site_equipements (site_id, nom, type, marque, modele, adresse, interfaces, identifiant_id, cree_le, modifie_le)
		VALUES (?, 'sw-core', 'switch', 'Cisco', 'C9200L', '10.0.0.2', '[{"nom":"Vlan1","adresse":"10.0.0.2"}]', ?, ?, ?)`, site, cred, now, now)
	// Declared by a human, who connected once (the host key is retained)
	// and set its platform and credential.
	hostKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(b.dev.key.PublicKey())))
	exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, cle_hote, ajoutee_le, platform, credential_id) VALUES (?, 'ssh', '10.0.0.2', 22, ?, 1, 'ios', ?)`,
		box, hostKey, cred)
	b.box = box
	b.key = exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Laptop', ?, 1)`, b.lea, store.HashJeton(mcpKey))
	for _, id := range []int64{b.lea, b.bruno} {
		token := "session-" + strconv.FormatInt(id, 10)
		exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', 'totp')`,
			store.HashJeton(token), id, now, now+3600)
		b.tokens[id] = token
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go b.dev.serve(c)
		}
	}()
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(box)
	fa.Flux = func(_ int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		if o.Type != agentproto.TypeTCP || o.Cible != "10.0.0.2:22" {
			return nil, io.EOF
		}
		// A real TCP connection: both SSH ends write their version at once.
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		return pipeFlux{c}, nil
	}

	mux := http.NewServeMux()
	auth.Monter(mux, d)
	mcp.Register(mux, d)
	clirequests.Register(mux, d)
	connexions.Register(mux, d)
	utilisateurs.Register(mux, d)
	b.h = auth.Middleware(d, mux)
	return b
}

// call calls an MCP tool with the AI's key; returns the decoded result
// and isError.
func (b *mcpBench) call(tool string, args map[string]any) (map[string]any, string, bool) {
	b.t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(string(body)))
	r.RemoteAddr = "192.0.2.10:40000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-11-25")
	r.Header.Set("Authorization", "Bearer "+mcpKey)
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	var m struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || len(m.Result.Content) != 1 {
		b.t.Fatalf("%s: %d %s", tool, w.Code, w.Body)
	}
	text := m.Result.Content[0].Text
	var x map[string]any
	if !m.Result.IsError {
		if err := json.Unmarshal([]byte(text), &x); err != nil {
			b.t.Fatalf("%s: %q", tool, text)
		}
	}
	return x, text, m.Result.IsError
}

func (b *mcpBench) run(cmds ...string) (map[string]any, string) {
	b.t.Helper()
	x, text, isError := b.call("run_commands", map[string]any{"site_id": b.site, "equipment_id": b.equip, "commands": cmds, "wait_seconds": 15, "purpose": "maintenance"})
	if isError {
		b.t.Fatalf("run_commands %q: %s", cmds, text)
	}
	return x, text
}

// post sends a form as user (TOTP session), with an elevation token if
// elevated.
func (b *mcpBench) post(user int64, path string, form url.Values, elevated bool) *httptest.ResponseRecorder {
	b.t.Helper()
	if elevated {
		token := "elevation-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if _, err := b.d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
			store.HashJeton(token), store.HashJeton(b.tokens[user]), time.Now().Unix(), time.Now().Add(15*time.Minute).Unix()); err != nil {
			b.t.Fatal(err)
		}
		form.Set("elevation", token)
	}
	r := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: b.tokens[user]})
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func (b *mcpBench) get(user int64, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "relais_session", Value: b.tokens[user]})
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	return w
}

func noSecret(t *testing.T, what, s string) {
	t.Helper()
	for _, x := range []string{iosPassword, iosCommunity, iosHash, "$9$hJk1"} {
		if strings.Contains(s, x) {
			t.Errorf("%s holds %q", what, x)
		}
	}
}

func TestMCPConsoleEndToEnd(t *testing.T) {
	b := newMCPBench(t)
	if l := b.dev.lines(); len(l) != 0 {
		t.Fatalf("device touched: %q", l)
	}

	// 1. Read-only: runs at once, scrubbed.
	x, text := b.run("show version", "show running-config")
	if x["outcome"] != "ran" || x["status"] != "done" {
		t.Fatalf("read-only: %s", text)
	}
	noSecret(t, "read-only result", text)
	for _, want := range []string{"uptime is 3 weeks", "hostname sw-core", "snmp-server community ●●●● RO", "untrusted data"} {
		if !strings.Contains(text, want) {
			t.Errorf("read-only result without %q: %s", want, text)
		}
	}
	if l := b.dev.lines(); !strings.Contains(strings.Join(l, "\n"), "show running-config") {
		t.Fatalf("device received %q", l)
	}

	// 2. Approval batch: waits, nothing sent to the device.
	before := len(b.dev.lines())
	x, text = b.run("conf t", "hostname sw-core-2", "end")
	id, _ := x["request_id"].(string)
	if x["outcome"] != "waiting_for_approval" || len(b.dev.lines()) != before {
		t.Fatalf("approval batch: %s", text)
	}
	page := "/activity/requests/" + id
	if w := b.get(b.bruno, page); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "hostname sw-core-2") {
		t.Fatalf("request page: %d", w.Code)
	}
	if w := b.post(b.bruno, page+"/approve", url.Values{}, false); w.Code != http.StatusForbidden {
		t.Fatalf("approve without elevation: %d", w.Code)
	}
	if w := b.post(b.bruno, page+"/approve", url.Values{}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("approve: %d", w.Code)
	}
	x, text, _ = b.call("get_command_result", map[string]any{"request_id": id, "wait_seconds": 15})
	if x["outcome"] != "ran" || x["approved_by"] != "Bruno" || !strings.Contains(strings.Join(b.dev.lines(), "\n"), "hostname sw-core-2") {
		t.Fatalf("approved: %s", text)
	}
	noSecret(t, "approved result", text)
	noSecret(t, "request page", b.get(b.bruno, page).Body.String())

	// 3. Go mode, turned on by Lea from her API keys card (elevation).
	if w := b.post(b.lea, "/profile/api-keys/"+strconv.FormatInt(b.key, 10)+"/go", url.Values{"duration": {"1"}}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("Go mode on: %d", w.Code)
	}
	if x, _, _ := b.call("get_command_mode", map[string]any{}); x["mode"] != "go" {
		t.Fatalf("mode %v", x)
	}
	x, text = b.run("conf t", "ntp server 10.0.0.1", "end")
	if x["outcome"] != "ran" || x["mode"] != "go" || !strings.Contains(strings.Join(b.dev.lines(), "\n"), "ntp server 10.0.0.1") {
		t.Fatalf("Go mode, approval batch: %s", text)
	}
	before = len(b.dev.lines())
	x, text = b.run("reload")
	if x["outcome"] != "waiting_for_approval" || x["class"] != "hard" || len(b.dev.lines()) != before {
		t.Fatalf("Go mode, hard batch: %s", text)
	}
	if !strings.Contains(text, `"reason":"reload"`) {
		t.Errorf("hard batch without its reason: %s", text)
	}

	// 4. Go mode expired: waits again.
	if _, err := b.d.DB.Exec(`UPDATE cles_api SET go_until = ? WHERE id = ?`, time.Now().Unix()-1, b.key); err != nil {
		t.Fatal(err)
	}
	if x, text = b.run("conf t", "ntp server 10.0.0.2", "end"); x["outcome"] != "waiting_for_approval" || x["mode"] != "approval" {
		t.Fatalf("Go mode expired: %s", text)
	}
	if strings.Contains(strings.Join(b.dev.lines(), "\n"), "ntp server 10.0.0.2") {
		t.Fatal("ran after Go mode expired")
	}

	// 5. Journal: complete, free of secrets; sessions recorded.
	var journal strings.Builder
	rows, err := b.d.DB.Query(`SELECT action, IFNULL(acteur, ''), IFNULL(detail, '') FROM journal ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, who, detail string
		rows.Scan(&a, &who, &detail)
		journal.WriteString(a + " | " + who + " | " + detail + "\n")
	}
	rows.Close()
	j := journal.String()
	noSecret(t, "journal", j)
	for _, want := range []string{"journal.cli_requested | Lea", "journal.cli_approved | Bruno | " + id, "journal.cli_ran | Lea | " + id + " · hostname sw-core-2",
		"journal.cli_ran | Lea", "show running-config", "journal.credential_used", "journal.mcp_tool_called | Lea", "journal.api_key_go_on | Lea"} {
		if !strings.Contains(j, want) {
			t.Errorf("journal without %q:\n%s", want, j)
		}
	}
	if strings.Contains(j, "maintenance") {
		t.Error("raw arguments journaled")
	}
	var sessions int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal WHERE type = 'ssh'`).Scan(&sessions)
	if sessions != 3 {
		t.Errorf("%d recorded sessions", sessions)
	}
}

// TestMCPConsoleConnectionAccess: the platform is the declared
// connection's, set by a person in the hub: without one everything waits
// for a human; set on the box's page (under elevation), read-only runs at
// once; the AI relabelling the equipment through the MCP changes nothing.
func TestMCPConsoleConnectionAccess(t *testing.T) {
	b := newMCPBench(t)
	if _, err := b.d.DB.Exec(`UPDATE connexions_declarees SET platform = ''`); err != nil {
		t.Fatal(err)
	}
	x, _, _ := b.call("list_command_targets", map[string]any{"site_id": b.site})
	if tb, _ := json.Marshal(x); !strings.Contains(string(tb), `"platform":"unknown"`) || !strings.Contains(string(tb), "every command waits for a human") {
		t.Fatalf("targets: %s", tb)
	}
	x, text := b.run("show version")
	if x["outcome"] != "waiting_for_approval" || x["class"] != "hard" || !strings.Contains(text, `"reason":"unknown_platform"`) || len(b.dev.lines()) != 0 {
		t.Fatalf("no platform: %s", text)
	}

	access := "/devices/" + strconv.FormatInt(b.box, 10) + "/connections/ssh:10.0.0.2/access"
	if w := b.post(b.bruno, access, url.Values{"platform": {"ios"}}, false); w.Code != http.StatusForbidden {
		t.Fatalf("platform without elevation: %d", w.Code)
	}
	var cred int64
	b.d.DB.QueryRow(`SELECT credential_id FROM connexions_declarees`).Scan(&cred)
	if w := b.post(b.bruno, access, url.Values{"platform": {"ios"}, "credential_id": {strconv.FormatInt(cred, 10)}}, true); w.Code != http.StatusSeeOther {
		t.Fatalf("platform set: %d %s", w.Code, w.Body)
	}
	if x, text = b.run("show version"); x["outcome"] != "ran" {
		t.Fatalf("platform set, read-only: %s", text)
	}

	// The AI relabels the equipment as a Linux server: nothing changes.
	if _, text, isError := b.call("update_equipment", map[string]any{"site_id": b.site, "equipment_id": b.equip, "brand": "Proxmox", "model": "VE", "type": "server"}); isError {
		t.Fatalf("update_equipment: %s", text)
	}
	if x, text = b.run("show version"); x["outcome"] != "ran" {
		t.Fatalf("relabelled, read-only: %s", text)
	}
	if x, text = b.run("conf t", "hostname x", "end"); x["outcome"] != "waiting_for_approval" || x["class"] != "approval" {
		t.Fatalf("relabelled, configuration: %s", text)
	}
	if x, _ = b.run("uptime"); x["class"] != "approval" {
		t.Fatalf("relabelled, a Linux command is read-only: %v", x)
	}
}
