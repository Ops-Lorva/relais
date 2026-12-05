package utilisateurs

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/bastion"
)

// TestProfilRebondSSH : le profil donne la ligne known_hosts du rebond
// (hôte de RELAIS_PUBLIC_URL, port de RELAIS_SSH_LISTEN, sauf
// RELAIS_SSH_HOST) et un exemple de
// ~/.ssh/config avec l'identifiant court ; rien quand le rebond est coupé.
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

	// RELAIS_SSH_HOST : nom distinct de l'URL publique (proxy HTTP), port
	// public distinct du port d'écoute (mappage Docker).
	d.Cfg.SSHListen = ":2222"
	d.Cfg.SSHHote, d.Cfg.SSHPort = "ssh.relais.example.com", "2522"
	corps = requete(h, "GET", "/account/field", nil, c).Body.String()
	for _, m := range []string{html("[ssh.relais.example.com]:2522 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))), "HostName ssh.relais.example.com", "Port 2522", "ssh -J lea@ssh.relais.example.com:2522 tech@"} {
		if !strings.Contains(corps, m) {
			t.Errorf("RELAIS_SSH_HOST : profil sans %q", m)
		}
	}
	// Sans port, celui de l'écoute.
	d.Cfg.SSHPort = ""
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@ssh.relais.example.com:2222 tech@") {
		t.Error("RELAIS_SSH_HOST sans port : port d'écoute attendu")
	}
	// Réglages → Réseau passe devant l'environnement.
	if err := bastion.EnregistrerPublication(context.Background(), d, "2522", "hub.example.org"); err != nil {
		t.Fatal(err)
	}
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@hub.example.org:2522 tech@") {
		t.Error("réglages en base : ssh -J lea@hub.example.org:2522 attendu")
	}
	if err := bastion.EnregistrerPublication(context.Background(), d, "2222", ""); err != nil {
		t.Fatal(err)
	}
	// Une adresse IPv6 garde ses crochets dans ssh -J.
	d.Cfg.SSHHote, d.Cfg.SSHPort = "2001:db8::7", "22"
	if corps = requete(h, "GET", "/account/field", nil, c).Body.String(); !strings.Contains(corps, "ssh -J lea@[2001:db8::7] tech@") || !strings.Contains(corps, html("2001:db8::7 ssh-ed25519")) {
		t.Error("RELAIS_SSH_HOST IPv6 : ssh -J lea@[2001:db8::7] attendu")
	}
}
