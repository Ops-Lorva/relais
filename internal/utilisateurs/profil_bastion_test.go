package utilisateurs

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/bastion"
)

// TestProfilRebondSSH: the profile gives the jump's known_hosts line
// (host of RELAIS_PUBLIC_URL, port of RELAIS_SSH_LISTEN, unless
// RELAIS_SSH_HOST) and an example of
// ~/.ssh/config with the short identifier; nothing when the jump is off.
func TestProfilRebondSSH(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Lea", "technicien")

	if corps := requete(h, "GET", "/account/field", nil, c).Body.String(); strings.Contains(corps, "ProxyJump") {
		t.Fatal("rebond affiché alors qu'il est coupé")
	}

	d.Cfg.SSHListen = ":2222"
	d.Cfg.URLPublique = "https://relais.example.com"
	pub, err := bastion.CleHote(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	ligne := "[relais.example.com]:2222 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	corps := requete(h, "GET", "/account/field", nil, c).Body.String()
	for _, m := range []string{html(ligne), html(ssh.FingerprintSHA256(pub)), "HostName relais.example.com", "Port 2222", "User lea", "ProxyJump relais-hub", "ssh -J lea@relais.example.com:2222 tech@"} {
		if !strings.Contains(corps, m) {
			t.Errorf("profil sans %q", m)
		}
	}

	d.Cfg.SSHListen = "0.0.0.0:22"
	corps = requete(h, "GET", "/account/field", nil, c).Body.String()
	if !strings.Contains(corps, html("relais.example.com "+strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))))) || strings.Contains(corps, "[relais.example.com]") {
		t.Error("port 22 : ligne known_hosts sans crochets attendue")
	}

	// RELAIS_SSH_HOST: name distinct from the public URL (HTTP proxy), public
	// port distinct from the listening port (Docker mapping).
	d.Cfg.SSHListen = ":2222"
	d.Cfg.SSHHote, d.Cfg.SSHPort = "ssh.relais.example.com", "2522"
	corps = requete(h, "GET", "/account/field", nil, c).Body.String()
	for _, m := range []string{html("[ssh.relais.example.com]:2522 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))), "HostName ssh.relais.example.com", "Port 2522", "ssh -J lea@ssh.relais.example.com:2522 tech@"} {
		if !strings.Contains(corps, m) {
			t.Errorf("RELAIS_SSH_HOST : profil sans %q", m)
		}
	}
	// Without a port, the listener's.
	d.Cfg.SSHPort = ""
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@ssh.relais.example.com:2222 tech@") {
		t.Error("RELAIS_SSH_HOST sans port : port d'écoute attendu")
	}
	// Réglages → Réseau takes precedence over the environment.
	if err := bastion.EnregistrerPublication(context.Background(), d, "2522", "hub.example.org"); err != nil {
		t.Fatal(err)
	}
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@hub.example.org:2522 tech@") {
		t.Error("réglages en base : ssh -J lea@hub.example.org:2522 attendu")
	}
	if err := bastion.EnregistrerPublication(context.Background(), d, "2222", ""); err != nil {
		t.Fatal(err)
	}
	// An IPv6 address keeps its brackets in ssh -J.
	d.Cfg.SSHHote, d.Cfg.SSHPort = "2001:db8::7", "22"
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@[2001:db8::7] tech@") || !strings.Contains(corps, html("2001:db8::7 ssh-ed25519")) {
		t.Error("RELAIS_SSH_HOST IPv6 : ssh -J lea@[2001:db8::7] attendu")
	}
}
