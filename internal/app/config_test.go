package app

import (
	"encoding/base64"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/depotapt"
)

var cleB64 = base64.StdEncoding.EncodeToString([]byte("relais-cle-de-test-32-octets-ok!"))

// envDe returns an environment function read from m, which records the
// names read.
func envDe(m map[string]string, lus *[]string) func(string) string {
	return func(k string) string {
		if lus != nil {
			*lus = append(*lus, k)
		}
		return m[k]
	}
}

func TestConfigSansCle(t *testing.T) {
	_, err := ChargerConfig(envDe(map[string]string{}, nil))
	if err == nil || !strings.Contains(err.Error(), "RELAIS_MASTER_KEY") {
		t.Fatalf("erreur %v, attendu une erreur mentionnant RELAIS_MASTER_KEY", err)
	}
}

func TestConfigDeuxSources(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "cle")
	if err := os.WriteFile(chemin, []byte(cleB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ChargerConfig(envDe(map[string]string{
		"RELAIS_MASTER_KEY":      cleB64,
		"RELAIS_MASTER_KEY_FILE": chemin,
	}, nil))
	if err == nil {
		t.Fatal("deux sources de clé acceptées")
	}
}

func TestConfigCleFichier(t *testing.T) {
	chemin := filepath.Join(t.TempDir(), "cle")
	if err := os.WriteFile(chemin, []byte(cleB64+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY_FILE": chemin}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SourceCle != "fichier" || cfg.FichierCle != chemin {
		t.Fatalf("SourceCle = %q, FichierCle = %q", cfg.SourceCle, cfg.FichierCle)
	}
	if len(cfg.Cle) != 32 {
		t.Fatalf("clé de %d octets", len(cfg.Cle))
	}
}

func TestConfigDefauts(t *testing.T) {
	var lus []string
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64}, &lus))
	if err != nil {
		t.Fatal(err)
	}
	attendu := Config{
		Ecoute:         ":8470",
		EcouteAgents:   ":8444",
		Donnees:        "/data",
		URLAgent:       "http://relais-hub:8444/agent/v1",
		CookieSecure:   true,
		TailleMaxEnvoi: 4294967296,
		URLOUI:         "https://standards-oui.ieee.org/oui/oui.csv",
		WGPort:         51820,
		SSHListen:      ":2222",
		Sauvegardes:    "/backup",
		SourceCle:      "env",
		AuditStdout:    true,
	}
	cle := cfg.Cle
	cfg.Cle = nil
	if !reflect.DeepEqual(cfg, attendu) {
		t.Fatalf("config %+v\nattendu %+v", cfg, attendu)
	}
	if string(cle) != "relais-cle-de-test-32-octets-ok!" {
		t.Fatal("clé mal décodée")
	}
	for _, k := range lus {
		if k == "RELAIS_DEMO" {
			t.Fatal("RELAIS_DEMO est lu")
		}
	}
}

func TestConfigValeursInvalides(t *testing.T) {
	for k, v := range map[string]string{
		"RELAIS_COOKIE_SECURE":   "peut-être",
		"RELAIS_MAX_UPLOAD":      "4 Go",
		"RELAIS_TRUSTED_PROXIES": "10.0.0.0/8, traefik",
		"RELAIS_PUBLIC_URL":      "relais.example.test",
		"RELAIS_WG_ENDPOINT":     "hub.example.test:0",
		"RELAIS_WG_PORT":         "70000",
		"RELAIS_HOST_NETWORKS":   "x",
		"RELAIS_SSH_LISTEN":      "2222",
		"RELAIS_AUDIT_STDOUT":    "oui",
	} {
		_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, k: v}, nil))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q : erreur %v", k, v, err)
		}
	}
}

func TestConfigProxiesFiables(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_TRUSTED_PROXIES": " 203.0.113.0/24, 2001:db8::/32 198.51.100.4"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	attendu := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("198.51.100.4/32")}
	if !reflect.DeepEqual(cfg.ProxiesFiables, attendu) {
		t.Fatalf("proxies %v", cfg.ProxiesFiables)
	}
}

func TestConfigJ2Defauts(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_AGENT_URL": "https://relais.example.test/agent/v1"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URLPublique != "https://relais.example.test" || cfg.RPID != "relais.example.test" ||
		cfg.WGPort != 51820 || cfg.WGEndpoint != "" || cfg.ReseauxHote != nil {
		t.Fatalf("config %+v", cfg)
	}
}

func TestConfigURLPublique(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_AGENT_URL":  "https://agents.example.test/agent/v1",
		"RELAIS_PUBLIC_URL": "https://relais.example.test:8443/"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URLPublique != "https://relais.example.test:8443" || cfg.RPID != "relais.example.test" {
		t.Fatalf("config %+v", cfg)
	}
	cfg, err = ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_PUBLIC_URL": "https://relais.example.test", "RELAIS_WEBAUTHN_RP_ID": "example.test"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RPID != "example.test" {
		t.Fatalf("RPID %q", cfg.RPID)
	}
	// Agent URL over http: no public URL derived, passkeys disabled.
	cfg, err = ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.URLPublique != "" || cfg.RPID != "" {
		t.Fatalf("config %+v", cfg)
	}
}

func TestConfigWGEndpoint(t *testing.T) {
	_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_WG_ENDPOINT": "hub.example.test"}, nil))
	if err == nil || !strings.Contains(err.Error(), "RELAIS_WG_ENDPOINT") {
		t.Fatalf("sans port : erreur %v", err)
	}
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_WG_ENDPOINT": "hub.example.test:51820", "RELAIS_WG_PORT": "51821"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WGEndpoint != "hub.example.test:51820" || cfg.WGPort != 51821 {
		t.Fatalf("config %+v", cfg)
	}
}

func TestConfigReseauxHote(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_HOST_NETWORKS": "198.51.100.0/24, 203.0.113.0/24"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	attendu := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24")}
	if !reflect.DeepEqual(cfg.ReseauxHote, attendu) {
		t.Fatalf("réseaux %v", cfg.ReseauxHote)
	}
	_, err = ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_HOST_NETWORKS": "198.51.100.1/24"}, nil))
	if err == nil || !strings.Contains(err.Error(), "RELAIS_HOST_NETWORKS") {
		t.Fatalf("adresse d'hôte acceptée : %v", err)
	}
}

func TestConfigSauvegardes(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_BACKUP_DIR": "/srv/relais-backup"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sauvegardes != "/srv/relais-backup" || cfg.FichierCle != "" {
		t.Fatalf("config %+v", cfg)
	}
}

// TestConfigSSHListen: the SSH jump host listens on :2222 by default, on
// the given address otherwise; "off" disables it (SSHListen empty).
func TestConfigSSHListen(t *testing.T) {
	for v, attendu := range map[string]string{"": ":2222", "0.0.0.0:2022": "0.0.0.0:2022", ":22": ":22", "off": ""} {
		cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_SSH_LISTEN": v}, nil))
		if err != nil {
			t.Fatalf("%q : %v", v, err)
		}
		if cfg.SSHListen != attendu {
			t.Errorf("%q : SSHListen %q, attendu %q", v, cfg.SSHListen, attendu)
		}
	}
	for _, v := range []string{"hub.example.test", ":0", ":70000", "hub.example.test:ssh"} {
		_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_SSH_LISTEN": v}, nil))
		if err == nil || !strings.Contains(err.Error(), "RELAIS_SSH_LISTEN") {
			t.Errorf("%q : erreur %v", v, err)
		}
	}
}

// TestConfigSSHHost: RELAIS_SSH_HOST gives the public name of the jump
// host, with an optional public port; when empty, the host of the public
// URL and the listening port are used.
func TestConfigSSHHost(t *testing.T) {
	for v, attendu := range map[string][2]string{
		"":                            {"", ""},
		"ssh.relais.example.com":      {"ssh.relais.example.com", ""},
		"ssh.relais.example.com:2522": {"ssh.relais.example.com", "2522"},
		"203.0.113.7:22":              {"203.0.113.7", "22"},
		"2001:db8::7":                 {"2001:db8::7", ""},
		"[2001:db8::7]:2522":          {"2001:db8::7", "2522"},
	} {
		cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_SSH_HOST": v}, nil))
		if err != nil {
			t.Fatalf("%q : %v", v, err)
		}
		if cfg.SSHHote != attendu[0] || cfg.SSHPort != attendu[1] {
			t.Errorf("%q : SSHHote %q, SSHPort %q, attendu %q", v, cfg.SSHHote, cfg.SSHPort, attendu)
		}
	}
	for _, v := range []string{"ssh://relais.example.com", "relais.example.com:0", "relais.example.com:ssh", ":2522", "relais example.com", "relais.example.com/x"} {
		_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_SSH_HOST": v}, nil))
		if err == nil || !strings.Contains(err.Error(), "RELAIS_SSH_HOST") {
			t.Errorf("%q : erreur %v", v, err)
		}
	}
}

// TestConfigDepotAgent: RELAIS_AGENT_APT_URL (https) and
// RELAIS_AGENT_APT_KEY_FILE (readable armored key) replace the official
// APT repository that authenticates the agent packages; empty by default.
func TestConfigDepotAgent(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64}, nil))
	if err != nil || cfg.DepotAgent != "" || cfg.ClesDepotAgent != nil {
		t.Fatalf("défaut : %q %d, %v", cfg.DepotAgent, len(cfg.ClesDepotAgent), err)
	}
	cle := depotapt.NouveauFaux(t).Cle()
	chemin := filepath.Join(t.TempDir(), "depot.asc")
	if err := os.WriteFile(chemin, cle, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64,
		"RELAIS_AGENT_APT_URL": "https://apt.example.test/relais/", "RELAIS_AGENT_APT_KEY_FILE": chemin}, nil))
	if err != nil || cfg.DepotAgent != "https://apt.example.test/relais" || string(cfg.ClesDepotAgent) != string(cle) {
		t.Fatalf("dépôt : %q, %v", cfg.DepotAgent, err)
	}
	illisible := filepath.Join(t.TempDir(), "x.asc")
	os.WriteFile(illisible, []byte("pas une clé"), 0o644)
	for k, v := range map[string]string{
		"RELAIS_AGENT_APT_URL":      "http://apt.example.test",
		"RELAIS_AGENT_APT_KEY_FILE": illisible,
	} {
		_, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, k: v}, nil))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q : erreur %v", k, v, err)
		}
	}
}

// TestConfigScreen: RELAIS_SCREEN_SOCKET turns the hub's web screen on;
// RELAIS_SCREEN_PROXY defaults to proxy.sock next to it on the shared
// volume. Without the socket, nothing is set.
func TestConfigScreen(t *testing.T) {
	env := map[string]string{"RELAIS_MASTER_KEY": cleB64}
	cfg, err := ChargerConfig(envDe(env, nil))
	if err != nil || cfg.ScreenSocket != "" || cfg.ScreenProxy != "" {
		t.Fatalf("without socket: %q %q %v", cfg.ScreenSocket, cfg.ScreenProxy, err)
	}
	env["RELAIS_SCREEN_SOCKET"] = "/run/relais-screen/screen.sock"
	cfg, err = ChargerConfig(envDe(env, nil))
	if err != nil || cfg.ScreenSocket != "/run/relais-screen/screen.sock" || cfg.ScreenProxy != "/run/relais-screen/proxy.sock" {
		t.Fatalf("socket only: %q %q %v", cfg.ScreenSocket, cfg.ScreenProxy, err)
	}
	env["RELAIS_SCREEN_PROXY"] = "/s/proxy.sock"
	cfg, err = ChargerConfig(envDe(env, nil))
	if err != nil || cfg.ScreenProxy != "/s/proxy.sock" {
		t.Fatalf("both: %q %v", cfg.ScreenProxy, err)
	}
	for _, v := range []string{"screen.sock", "../screen.sock"} {
		env["RELAIS_SCREEN_SOCKET"] = v
		if _, err := ChargerConfig(envDe(env, nil)); err == nil {
			t.Errorf("RELAIS_SCREEN_SOCKET=%q accepted", v)
		}
	}
}

// RELAIS_PUBLIC_URL alone gives the fallback link and the tunnel endpoint;
// each stays settable, and off disables the tunnel.
func TestConfigDerivedFromPublicURL(t *testing.T) {
	charge := func(env map[string]string) Config {
		t.Helper()
		env["RELAIS_MASTER_KEY"] = cleB64
		cfg, err := ChargerConfig(envDe(env, nil))
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := charge(map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test:8443"})
	if cfg.URLAgent != "https://relais.example.test:8443/agent/v1" || cfg.WGEndpoint != "relais.example.test:51820" {
		t.Errorf("derived: agent %q, tunnel %q", cfg.URLAgent, cfg.WGEndpoint)
	}
	cfg = charge(map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test", "RELAIS_WG_PORT": "51821"})
	if cfg.WGEndpoint != "relais.example.test:51821" {
		t.Errorf("tunnel port: %q", cfg.WGEndpoint)
	}
	cfg = charge(map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test",
		"RELAIS_AGENT_URL": "https://agents.example.test/agent/v1", "RELAIS_WG_ENDPOINT": "wg.example.test:4000"})
	if cfg.URLAgent != "https://agents.example.test/agent/v1" || cfg.WGEndpoint != "wg.example.test:4000" {
		t.Errorf("explicit: agent %q, tunnel %q", cfg.URLAgent, cfg.WGEndpoint)
	}
	cfg = charge(map[string]string{"RELAIS_PUBLIC_URL": "https://relais.example.test", "RELAIS_WG_ENDPOINT": "off"})
	if cfg.WGEndpoint != "" {
		t.Errorf("off: tunnel %q", cfg.WGEndpoint)
	}
	// Over http the agents keep their own port.
	cfg = charge(map[string]string{"RELAIS_PUBLIC_URL": "http://192.0.2.10:8470"})
	if cfg.URLAgent != "http://relais-hub:8444/agent/v1" || cfg.WGEndpoint != "192.0.2.10:51820" {
		t.Errorf("http: agent %q, tunnel %q", cfg.URLAgent, cfg.WGEndpoint)
	}
	// A public URL taken from the agent URL derives nothing.
	cfg = charge(map[string]string{"RELAIS_AGENT_URL": "https://relais.example.test/agent/v1"})
	if cfg.WGEndpoint != "" {
		t.Errorf("no public URL: tunnel %q", cfg.WGEndpoint)
	}
}

// TestConfigAuditStdout: the audit log is copied to the standard output
// unless RELAIS_AUDIT_STDOUT turns it off.
func TestConfigAuditStdout(t *testing.T) {
	cfg, err := ChargerConfig(envDe(map[string]string{"RELAIS_MASTER_KEY": cleB64, "RELAIS_AUDIT_STDOUT": "false"}, nil))
	if err != nil || cfg.AuditStdout {
		t.Fatalf("%v %v", cfg.AuditStdout, err)
	}
}
