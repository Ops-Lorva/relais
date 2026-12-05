package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestShellNePeutPasLireLEtat : « relais-agent shell-pty » refuse de
// servir un shell sous un compte qui peut lire l'état de l'agent (jeton
// du boîtier dans agent.json) ; il s'arrête avant même de chercher son
// socket.
func TestShellNePeutPasLireLEtat(t *testing.T) {
	t.Setenv("LISTEN_FDS", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(`{"jeton":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := lancer([]string{"shell-pty", "--dossier", t.TempDir()}, &out, dir)
	if err == nil || !strings.Contains(err.Error(), "état de l'agent") {
		t.Fatalf("état lisible : %v", err)
	}
	// État illisible (absent ici) : il va plus loin et réclame son socket.
	err = lancer([]string{"shell-pty", "--dossier", t.TempDir()}, &out, filepath.Join(dir, "absent"))
	if err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("sans socket : %v", err)
	}
}

// directives rend les valeurs de la directive nom d'un fichier d'unité.
func directives(t *testing.T, chemin, nom string) []string {
	t.Helper()
	b, err := os.ReadFile(chemin)
	if err != nil {
		t.Fatal(err)
	}
	var v []string
	for _, l := range strings.Split(string(b), "\n") {
		if k, val, ok := strings.Cut(strings.TrimSpace(l), "="); ok && k == nom {
			v = append(v, val)
		}
	}
	return v
}

// TestUnitesShell : le shell du navigateur tourne sous relais-shell, sans
// groupe de l'agent ni des techniciens, avec le bac à sable de l'agent,
// sans CAP_NET_ADMIN (ni pare-feu, ni interfaces, ni routes du boîtier :
// la garde du Wi-Fi tient, F1 de l'audit v1) ;
// seul le groupe relais (l'agent) joint son socket ; le paquet crée le
// compte sans l'ajouter à relais ni à relais-tech.
func TestUnitesShell(t *testing.T) {
	const deploy = "../../deploy"
	socket := filepath.Join(deploy, "systeme/relais-shell.socket")
	service := filepath.Join(deploy, "systeme/relais-shell@.service")
	for nom, attendu := range map[string]string{
		"ListenStream": "/run/relais-shell/shell.sock", "SocketUser": "root", "SocketGroup": "relais",
		"SocketMode": "0660", "Accept": "yes",
	} {
		if v := directives(t, socket, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("socket %s = %q, %q attendu", nom, v, attendu)
		}
	}
	for nom, attendu := range map[string]string{
		"User": "relais-shell", "Group": "relais-shell", "ExecStart": "/usr/bin/relais-agent shell-pty",
		"NoNewPrivileges": "yes", "ProtectSystem": "strict", "ProtectHome": "yes", "PrivateTmp": "yes",
		"AmbientCapabilities":   "CAP_NET_BIND_SERVICE CAP_NET_RAW",
		"CapabilityBoundingSet": "CAP_NET_BIND_SERVICE CAP_NET_RAW",
		"StateDirectory":        "relais-shell", "StateDirectoryMode": "0700",
	} {
		if v := directives(t, service, nom); len(v) != 1 || v[0] != attendu {
			t.Errorf("service %s = %q, %q attendu", nom, v, attendu)
		}
	}
	if v := directives(t, service, "SupplementaryGroups"); len(v) != 0 {
		t.Errorf("groupes supplémentaires %q", v)
	}
	if v := directives(t, service, "InaccessiblePaths"); len(v) != 1 || !strings.Contains(v[0], "/var/lib/relais") {
		t.Errorf("InaccessiblePaths %q", v)
	}
	if v := strings.Join(directives(t, service, "ReadWritePaths"), " "); strings.Contains(v, "/var/lib/relais ") || strings.HasSuffix(v, "/var/lib/relais") {
		t.Errorf("ReadWritePaths %q", v)
	}
	b, err := os.ReadFile(filepath.Join(deploy, "debian/postinst"))
	if err != nil {
		t.Fatal(err)
	}
	postinst := string(b)
	if !regexp.MustCompile(`useradd --system --user-group --home-dir /var/lib/relais-shell[^\n]*\\\n\s*--shell /usr/sbin/nologin relais-shell`).MatchString(postinst) {
		t.Error("postinst : compte relais-shell absent")
	}
	if regexp.MustCompile(`usermod[^\n]*relais-shell`).MatchString(postinst) {
		t.Error("postinst : relais-shell ajouté à un groupe")
	}
	if !strings.Contains(postinst, "relais-shell.socket") {
		t.Error("postinst : relais-shell.socket non activé")
	}
}
