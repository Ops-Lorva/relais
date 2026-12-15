package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// composeService is what the tests read of a service of docker-compose.yml.
type composeService struct {
	Image       string            `yaml:"image"`
	Init        bool              `yaml:"init"`
	NetworkMode string            `yaml:"network_mode"`
	ReadOnly    bool              `yaml:"read_only"`
	Privileged  bool              `yaml:"privileged"`
	Tmpfs       []string          `yaml:"tmpfs"`
	CapDrop     []string          `yaml:"cap_drop"`
	CapAdd      []string          `yaml:"cap_add"`
	SecurityOpt []string          `yaml:"security_opt"`
	PidsLimit   int               `yaml:"pids_limit"`
	MemLimit    string            `yaml:"mem_limit"`
	Environment map[string]string `yaml:"environment"`
	Volumes     []string          `yaml:"volumes"`
	Ports       []string          `yaml:"ports"`
	Networks    []string          `yaml:"networks"`
}

func readCompose(t *testing.T) map[string]composeService {
	t.Helper()
	b, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Services map[string]composeService `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c.Services
}

// TestComposeScreenIsolated: relais-screen has no network, a read-only
// root, no capability beyond those it needs to start each session under
// its own uid, and Chromium keeps its sandbox.
func TestComposeScreenIsolated(t *testing.T) {
	s, ok := readCompose(t)["relais-screen"]
	if !ok {
		t.Fatal("no relais-screen service")
	}
	if s.NetworkMode != "none" || len(s.Ports) != 0 || len(s.Networks) != 0 {
		t.Errorf("network: %q %v %v", s.NetworkMode, s.Ports, s.Networks)
	}
	if !s.ReadOnly || s.Privileged || !s.Init {
		t.Errorf("read_only %v, privileged %v, init %v", s.ReadOnly, s.Privileged, s.Init)
	}
	if !slices.Equal(s.CapDrop, []string{"ALL"}) {
		t.Errorf("cap_drop %v", s.CapDrop)
	}
	// SETUID, SETGID: each session under its own uid; KILL: end them;
	// CHOWN: give the session its directory, the sockets their group;
	// DAC_OVERRIDE: reach the session's RFB socket, the hub's proxy.sock,
	// and throw the session's directory away.
	allowed := []string{"SETUID", "SETGID", "KILL", "CHOWN", "DAC_OVERRIDE"}
	for _, c := range s.CapAdd {
		if !slices.Contains(allowed, c) {
			t.Errorf("cap_add %s", c)
		}
	}
	if !slices.Contains(s.SecurityOpt, "seccomp=./deploy/hub/screen-seccomp.json") {
		t.Errorf("security_opt %v", s.SecurityOpt)
	}
	for _, o := range s.SecurityOpt {
		if strings.Contains(o, "unconfined") && strings.HasPrefix(o, "seccomp") {
			t.Errorf("security_opt %s", o)
		}
	}
	if s.PidsLimit <= 0 || s.MemLimit != "2560m" {
		t.Errorf("pids_limit %d, mem_limit %q", s.PidsLimit, s.MemLimit)
	}
	if !slices.ContainsFunc(s.Tmpfs, func(v string) bool { return strings.HasPrefix(v, "/tmp:") }) {
		t.Errorf("tmpfs %v", s.Tmpfs)
	}
	if !slices.Contains(s.Volumes, "relais_screen:"+screenproto.DefaultDir) {
		t.Errorf("volumes %v", s.Volumes)
	}
	if !strings.HasPrefix(s.Image, "ghcr.io/ops-lorva/relais-screen:") {
		t.Errorf("image %q", s.Image)
	}
}

// TestComposeHubReachesScreen: the hub shares the volume and is told where
// the sockets are; both images carry the same version.
func TestComposeHubReachesScreen(t *testing.T) {
	services := readCompose(t)
	hub, screen := services["relais-hub"], services["relais-screen"]
	if !slices.Contains(hub.Volumes, "relais_screen:"+screenproto.DefaultDir) {
		t.Errorf("hub volumes %v", hub.Volumes)
	}
	if hub.Environment[screenproto.EnvSocket] != screenproto.DefaultSocket || hub.Environment[screenproto.EnvProxy] != screenproto.DefaultProxy {
		t.Errorf("hub environment %v", hub.Environment)
	}
	if _, ok := screen.Environment[screenproto.EnvMax]; !ok {
		t.Errorf("screen environment %v", screen.Environment)
	}
	_, hv, _ := strings.Cut(hub.Image, ":")
	_, sv, _ := strings.Cut(screen.Image, ":")
	if hv == "" || hv != sv {
		t.Errorf("versions %q %q", hub.Image, screen.Image)
	}
}

// TestScreenSandboxKept: nothing turns Chromium's sandbox off, and the
// seccomp profile allows the namespaces it needs, never a mount.
func TestScreenSandboxKept(t *testing.T) {
	for _, f := range []string{"../../Dockerfile.screen", "../../docker-compose.yml", "../../internal/screenhost/host.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "--no-sandbox") || strings.Contains(string(b), "disable-setuid-sandbox") {
			t.Errorf("%s turns the sandbox off", f)
		}
	}
	b, err := os.ReadFile("../../deploy/hub/screen-seccomp.json")
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		DefaultAction string `json:"defaultAction"`
		Syscalls      []struct {
			Names  []string `json:"names"`
			Action string   `json:"action"`
			Args   []struct {
				Index    int    `json:"index"`
				Value    uint64 `json:"value"`
				ValueTwo uint64 `json:"valueTwo"`
				Op       string `json:"op"`
			} `json:"args"`
			Includes struct {
				Caps []string `json:"caps"`
			} `json:"includes"`
		} `json:"syscalls"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if p.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Errorf("defaultAction %s", p.DefaultAction)
	}
	const (
		newNS     = 0x00020000
		newCgroup = 0x02000000
		newUTS    = 0x04000000
		newIPC    = 0x08000000
		newUser   = 0x10000000
	)
	var clone, unshare bool
	for _, s := range p.Syscalls {
		if s.Action != "SCMP_ACT_ALLOW" || len(s.Includes.Caps) > 0 {
			continue
		}
		for _, n := range s.Names {
			switch n {
			case "mount", "setns", "pivot_root", "umount2":
				t.Errorf("%s allowed without capability", n)
			case "clone", "unshare":
				if len(s.Args) != 1 || s.Args[0].Op != "SCMP_CMP_MASKED_EQ" || s.Args[0].ValueTwo != 0 {
					t.Errorf("%s allowed without a mask: %+v", n, s.Args)
					continue
				}
				mask := s.Args[0].Value
				if mask&(newNS|newCgroup|newUTS|newIPC) != newNS|newCgroup|newUTS|newIPC {
					t.Errorf("%s: mask %#x lets a mount, uts, ipc or cgroup namespace through", n, mask)
				}
				if mask&newUser == 0 {
					if n == "clone" {
						clone = true
					} else {
						unshare = true
					}
				}
			}
		}
	}
	if !clone || !unshare {
		t.Errorf("user namespaces: clone %v, unshare %v", clone, unshare)
	}
}

// TestScreenImagePublished: the release workflow builds Dockerfile.screen
// for the same platforms as the hub.
func TestScreenImagePublished(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/release-hub.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.Contains(s, "file: Dockerfile.screen") || !strings.Contains(s, "ghcr.io/ops-lorva/relais-screen:${{ steps.version.outputs.version }}") {
		t.Error("release-hub.yml does not publish relais-screen")
	}
	if strings.Count(s, "platforms: linux/amd64,linux/arm64") < 2 {
		t.Error("relais-screen not built for amd64 and arm64")
	}
}

// TestScreenImageDisablesDevTools: the image installs, as a managed
// Chromium policy, deploy/hub/screen-chromium-policy.json, which keeps the
// developer tools off the screen (their pages, devtools://, are blocked):
// a page cannot be rewritten from the screen, nor a typed password read.
// DeveloperToolsAvailability 2 is not used: it also cuts relais-screen's
// own DevTools pipe (screenhost/browser.go), which no page nor technician
// reaches. No password manager nor autofill: nothing typed is offered to
// be kept.
func TestScreenImageDisablesDevTools(t *testing.T) {
	b, err := os.ReadFile("../../deploy/hub/screen-chromium-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if v, ok := p["DeveloperToolsAvailability"]; ok && v != float64(1) {
		t.Errorf("DeveloperToolsAvailability %v cuts the DevTools pipe", v)
	}
	// The browser's own pages (history, downloads, bookmarks, settings),
	// the page sources and the container's files stay out of reach.
	blocked, _ := p["URLBlocklist"].([]any)
	for _, u := range []string{"devtools://*", "chrome-devtools://*", "chrome://*", "chrome-untrusted://*", "view-source:*", "file://*"} {
		if !slices.Contains(blocked, any(u)) {
			t.Errorf("URLBlocklist %v without %s", blocked, u)
		}
	}
	// No file chooser on the container's disk, no download, no printing,
	// nothing kept, no other profile or window kind.
	for k, want := range map[string]any{
		"PasswordManagerEnabled":       false,
		"AutofillAddressEnabled":       false,
		"AutofillCreditCardEnabled":    false,
		"AllowFileSelectionDialogs":    false,
		"DownloadRestrictions":         float64(3),
		"PrintingEnabled":              false,
		"SavingBrowserHistoryDisabled": true,
		"EditBookmarksEnabled":         false,
		"BookmarkBarEnabled":           false,
		"IncognitoModeAvailability":    float64(1),
		"BrowserGuestModeEnabled":      false,
		"BrowserAddPersonEnabled":      false,
	} {
		if p[k] != want {
			t.Errorf("%s %v, want %v", k, p[k], want)
		}
	}
	d, err := os.ReadFile("../../Dockerfile.screen")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "COPY deploy/hub/screen-chromium-policy.json /etc/chromium/policies/managed/") {
		t.Error("Dockerfile.screen does not install the Chromium policy")
	}
}
