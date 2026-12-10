package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// hostCommands must never run in lite: they change the host's network,
// firewall, services, time, name, sshd or Wi‑Fi.
var hostCommands = []string{"nmcli", "nft", "systemctl", "timedatectl", "hostnamectl", "sshd", "iw"}

// liteBench isolates serveLite: recording executor, fake WireGuard link,
// installation, sockets, and on PATH a fake of each host command that
// records its run (in case a component bypassed the executor). Returns
// the state folder, the executor, the link and the record of the fakes.
func liteBench(t *testing.T) (string, *executeurFaux, *lienFaux, string) {
	t.Helper()
	dir := t.TempDir()
	x := &executeurFaux{}
	remplacer(t, &executeur, systeme.Executeur(x))
	remplacer(t, &cheminInstallation, filepath.Join(dir, "installation.json"))
	remplacer(t, &liteSocketShell, filepath.Join(dir, "shell.sock"))
	remplacer(t, &liteSocketWeb, filepath.Join(dir, "web.sock"))
	remplacer(t, &periodeAppairage, 20*time.Millisecond)
	link := &lienFaux{}
	remplacerLien(t, link)
	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "host-commands")
	for _, c := range hostCommands {
		script := "#!/bin/sh\necho \"" + c + " $*\" >> " + record + "\n"
		if err := os.WriteFile(filepath.Join(bin, c), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.WriteFile(cheminInstallation, []byte(`{"mode":"lite"}`), 0o640)
	return dir, x, link, record
}

// listeningSockets returns the inodes of the process's listening TCP
// sockets and bound UDP sockets.
func listeningSockets(t *testing.T) map[string]bool {
	t.Helper()
	mine := map[string]bool{}
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, fd := range fds {
		l, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err == nil && strings.HasPrefix(l, "socket:[") {
			mine[strings.TrimSuffix(strings.TrimPrefix(l, "socket:["), "]")] = true
		}
	}
	found := map[string]bool{}
	for _, table := range []string{"tcp", "tcp6", "udp", "udp6"} {
		b, err := os.ReadFile("/proc/self/net/" + table)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			c := strings.Fields(line)
			if len(c) < 10 || !mine[c[9]] {
				continue
			}
			// TCP: LISTEN only; UDP: any socket of ours is bound.
			if strings.HasPrefix(table, "udp") || c[3] == "0A" {
				found[table+":"+c[1]+":"+c[9]] = true
			}
		}
	}
	return found
}

// fakeHub accepts one agent connection, welcomes it, sends msgs, and
// passes on what the agent sends.
func fakeHub(t *testing.T, msgs []agentproto.Message) (*httptest.Server, chan agentproto.Bonjour, chan agentproto.Message) {
	t.Helper()
	hello := make(chan agentproto.Bonjour, 1)
	replies := make(chan agentproto.Message, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		_, b, err := c.Read(ctx)
		var m agentproto.Message
		var bj agentproto.Bonjour
		if err != nil || json.Unmarshal(b, &m) != nil || m.Lire(&bj) != nil {
			return
		}
		hello <- bj
		send := func(m agentproto.Message) {
			b, _ := json.Marshal(m)
			c.Write(ctx, websocket.MessageText, b)
		}
		w0, _ := agentproto.Nouveau(agentproto.TBienvenue, agentproto.Bienvenue{BoitierID: 9, Nom: "unifi"})
		send(w0)
		for _, m := range msgs {
			send(m)
		}
		for {
			typ, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m agentproto.Message
			if typ != websocket.MessageText || json.Unmarshal(b, &m) != nil {
				continue
			}
			select {
			case replies <- m:
			default:
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, hello, replies
}

func message(t *testing.T, typ string, v any) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestServeLiteChangesNothingOnTheHost is the lite criterion: whatever the
// hub sends, the lite service runs none of the host commands, writes no
// system request, configures no tunnel and opens no TCP or UDP listener;
// it acknowledges tunnel without configuring anything, answers reglages
// and every host-changing order with an error, refuses console and the
// SSH jump, and still runs the tools.
func TestServeLiteChangesNothingOnTheHost(t *testing.T) {
	dir, x, link, record := liteBench(t)
	refused := []agentproto.Message{
		message(t, agentproto.TProfils, agentproto.Profils{Version: 2, Prevu: "site", Liste: []agentproto.Profil{{Nom: "site"}}}),
		message(t, agentproto.TProfilActiver, agentproto.ProfilActiver{Nom: "site", Confirmation: "hub", Demande: 1}),
		message(t, agentproto.TProfilConfirmer, agentproto.ProfilConfirmer{Nom: "site", Demande: 1}),
		message(t, agentproto.TTechniciens, agentproto.Techniciens{Version: 1}),
		message(t, agentproto.TClesSSH, agentproto.ClesSSH{Version: 1}),
		message(t, agentproto.TFichierPreparer, agentproto.FichierPreparer{ID: 1, Nom: "ios.bin", Taille: 1, Jusqua: 1}),
		message(t, agentproto.TScripts, agentproto.Scripts{Version: 1}),
		message(t, agentproto.TExecutionLancer, map[string]any{"id": "e1"}),
		message(t, agentproto.TExecutionAnnuler, map[string]any{"id": "e1"}),
		message(t, agentproto.TClePublication, map[string]any{"version": 1}),
		message(t, agentproto.TMajAgent, map[string]any{"version": "9.9.9"}),
		message(t, agentproto.TListerValeurs, map[string]any{"id": "l1"}),
		message(t, agentproto.TOperation, agentproto.Operation{ID: 1}),
		message(t, agentproto.TOperationAnnuler, agentproto.OperationAnnuler{ID: 1}),
	}
	msgs := append([]agentproto.Message{
		message(t, agentproto.TReglages, agentproto.Reglages{Version: 7, Fuseau: "Asia/Tokyo", NTP: "192.0.2.123", SSHMotDePasse: true,
			WifiNom: "Relais-09", WifiMotDePasse: "motdepasse-09", WebReseauClient: "technicien"}),
		message(t, agentproto.TTunnel, agentproto.Tunnel{Version: 3, IP: "10.77.0.9", Reseau: "10.77.0.0/24",
			WireGuard: agentproto.ConfigWG{ClePublique: "Y2xl", PointAcces: "hub.example.test", Port: 51820},
			URLAgent:  "http://10.77.0.1:8444/agent/v1", URLSecours: "https://relais.example.com/agent/v1"}),
		message(t, agentproto.TFluxOuvrir, agentproto.OuvrirFlux{Canal: 1, Type: agentproto.TypeConsole, Port: "console1"}),
		message(t, agentproto.TFluxOuvrir, agentproto.OuvrirFlux{Canal: 2, Type: agentproto.TypeTCP, Cible: agentproto.CibleSSH}),
		message(t, agentproto.TOutilLancer, agentproto.OutilLancer{ID: "o1", Type: agentproto.OutilPing,
			Params: map[string]string{"cible": "192.168.1.1", "nombre": "1"}}),
	}, refused...)
	srv, hello, replies := fakeHub(t, msgs)
	if err := agentclient.EcrireEtat(cheminEtat(dir), agentclient.EtatLocal{BoitierID: 9, Nom: "unifi", Jeton: "j",
		URLAgent: "ws" + strings.TrimPrefix(srv.URL, "http") + "/agent/v1", HTTPAutorise: true}); err != nil {
		t.Fatal(err)
	}
	listening := listeningSockets(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveLite(ctx, dir) }()

	var bj agentproto.Bonjour
	select {
	case bj = <-hello:
	case <-time.After(10 * time.Second):
		t.Fatal("no connection to the hub")
	}
	if bj.Mode != agentproto.ModeLite || !slices.Contains(bj.Capabilities, agentproto.CapShell) || !slices.Contains(bj.Capabilities, agentproto.CapTCP) ||
		slices.Contains(bj.Capabilities, agentproto.CapWeb) || len(bj.Etat.Ports) != 0 || bj.Etat.Profil != nil || bj.Etat.Wifi != nil ||
		bj.Etat.Reglages != nil || bj.Etat.Tunnel != nil {
		t.Fatalf("bonjour %+v", bj)
	}

	errorsByRef := map[string]string{}
	closed := map[uint32]string{}
	var tunnelOK *agentproto.TunnelOK
	toolDone, reglagesOK := false, false
	complete := func() bool {
		return tunnelOK != nil && toolDone && len(closed) == 2 && len(errorsByRef) == len(refused)+1
	}
	deadline := time.After(10 * time.Second)
	for !complete() {
		select {
		case m := <-replies:
			switch m.Type {
			case agentproto.TErreur:
				var e agentproto.Erreur
				m.Lire(&e)
				errorsByRef[e.Ref] = e.Message
			case agentproto.TTunnelOK:
				tunnelOK = &agentproto.TunnelOK{}
				m.Lire(tunnelOK)
			case agentproto.TFluxFerme:
				var f agentproto.FluxFerme
				m.Lire(&f)
				closed[f.Canal] = f.Raison
			case agentproto.TOutilFin:
				toolDone = true
			case agentproto.TReglagesOK:
				reglagesOK = true
			}
		case <-deadline:
			t.Fatalf("incomplete: errors %v closed %v tunnel %v tool %v", errorsByRef, closed, tunnelOK, toolDone)
		}
	}
	after := listeningSockets(t)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serveLite does not stop")
	}

	if reglagesOK || errorsByRef[agentproto.TReglages] == "" {
		t.Errorf("reglages: ok=%v error %q", reglagesOK, errorsByRef[agentproto.TReglages])
	}
	for _, m := range refused {
		if errorsByRef[m.Type] != agentproto.ErrLiteRefused.Error() {
			t.Errorf("%s: %q", m.Type, errorsByRef[m.Type])
		}
	}
	if tunnelOK.Version != 3 || tunnelOK.IP != "10.77.0.9" {
		t.Errorf("tunnel.ok %+v", tunnelOK)
	}
	for _, canal := range []uint32{1, 2} {
		if closed[canal] != agentproto.ErrLiteRefused.Error() {
			t.Errorf("stream %d: %q", canal, closed[canal])
		}
	}
	if len(link.configs) != 0 {
		t.Errorf("tunnel configured: %+v", link.configs)
	}
	x.mu.Lock()
	calls := slices.Clone(x.appels)
	x.mu.Unlock()
	for _, call := range calls {
		if slices.Contains(hostCommands, strings.Fields(call)[0]) {
			t.Errorf("host command through the executor: %s", call)
		}
	}
	if !slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "ping ") }) {
		t.Errorf("tools not wired: %v", calls)
	}
	if b, err := os.ReadFile(record); err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("host commands run: %s %v", b, err)
	}
	for _, f := range []string{systeme.FichierDemande, "reglages.json", "profils.json", "techniciens.json", "cles_ssh.json"} {
		if _, err := os.Lstat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Errorf("%s written: %v", f, err)
		}
	}
	for s := range after {
		if !listening[s] {
			t.Errorf("listener opened: %s", s)
		}
	}
}

// TestServeLiteUnpaired: without agent.json, the lite service waits for
// a pairing and stops cleanly, opening nothing.
func TestServeLiteUnpaired(t *testing.T) {
	dir, x, _, _ := liteBench(t)
	before := listeningSockets(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := serveLite(ctx, dir); err != nil {
		t.Fatal(err)
	}
	for s := range listeningSockets(t) {
		if !before[s] {
			t.Errorf("listener opened: %s", s)
		}
	}
	if len(x.appels) != 0 {
		t.Errorf("commands: %v", x.appels)
	}
}

// TestServeRefusesLiteInstallation: the full service refuses to start on
// a host whose installation says lite, before touching anything.
func TestServeRefusesLiteInstallation(t *testing.T) {
	dir := bancService(t)
	os.WriteFile(cheminInstallation, []byte(`{"mode":"lite"}`), 0o640)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := servir(ctx, dir)
	if err == nil || !strings.Contains(err.Error(), "lite") {
		t.Fatalf("%v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 { // installation.json only
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("written: %v", names)
	}
}

// TestLiteCommand: "relais-agent lite" is a known command.
func TestLiteCommand(t *testing.T) {
	err := lancer([]string{"danser"}, &bytes.Buffer{}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "lite") {
		t.Fatalf("lite missing from the help: %v", err)
	}
}

// TestPairLite: on a lite installation, pairing sends no WireGuard key and
// the lite mode, and keeps neither key nor tunnel even if the hub offers
// one.
func TestPairLite(t *testing.T) {
	_, _, link, _ := liteBench(t)
	var got agentproto.DemandeAppairage
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		json.NewDecoder(r.Body).Decode(&got)
		mu.Unlock()
		json.NewEncoder(w).Encode(agentproto.ReponseAppairage{
			BoitierID: 9, Nom: "unifi", JetonAgent: "neuf", IPTunnel: "10.77.0.9", ReseauTunnel: "10.77.0.0/24",
			URLAgent: "http://10.77.0.1:8444/agent/v1", URLSecours: "https://relais.example.com/agent/v1",
			WireGuard: &agentproto.ConfigWG{ClePublique: "Y2xl", PointAcces: "hub.example.test", Port: 51820},
		})
	}))
	defer srv.Close()
	state := t.TempDir()
	var out bytes.Buffer
	if err := lancer([]string{"appairer", "--insecure-http", "--hub", srv.URL, "--code", "K7Q4-9MZT", "--nom-hote", "unifi"}, &out, state); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.CleWGPublique != "" || got.Mode != agentproto.ModeLite || got.NomHote != "unifi" || got.Arch == "" {
		t.Fatalf("request %+v", got)
	}
	e, ok, err := agentclient.LireEtat(cheminEtat(state))
	if err != nil || !ok || e.Jeton != "neuf" || e.CleWGPrivee != "" || e.Tunnel != nil || e.URLSecours != "https://relais.example.com/agent/v1" {
		t.Fatalf("%+v %v %v", e, ok, err)
	}
	if len(link.configs) != 0 {
		t.Fatalf("tunnel configured: %+v", link.configs)
	}
	if strings.Contains(out.String(), "Tunnel") {
		t.Fatalf("%q", out.String())
	}
}
