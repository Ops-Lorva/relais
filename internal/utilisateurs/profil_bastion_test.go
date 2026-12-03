package utilisateurs

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/bastion"
)

// TestProfilRebondSSH : le profil donne la ligne known_hosts du rebond
// (hôte de RELAIS_PUBLIC_URL, port de RELAIS_SSH_LISTEN) et un exemple de
// ~/.ssh/config avec l'identifiant court ; rien quand le rebond est coupé.
func TestProfilRebondSSH(t *testing.T) {
	d, h := hub(t)
	_, c := compte(t, d, "Lea", "technicien")

	if corps := requete(h, "GET", "/profile", nil, c).Body.String(); strings.Contains(corps, "ProxyJump") {
		t.Fatal("rebond affiché alors qu'il est coupé")
	}

	d.Cfg.SSHListen = ":2222"
	d.Cfg.URLPublique = "https://relais.example.com"
	pub, err := bastion.CleHote(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	ligne := "[relais.example.com]:2222 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	corps := requete(h, "GET", "/profile", nil, c).Body.String()
	for _, m := range []string{html(ligne), html(ssh.FingerprintSHA256(pub)), "HostName relais.example.com", "Port 2222", "User lea", "ProxyJump relais-hub", "ssh -J lea@relais.example.com:2222 tech@"} {
		if !strings.Contains(corps, m) {
			t.Errorf("profil sans %q", m)
		}
	}

	d.Cfg.SSHListen = "0.0.0.0:22"
	corps = requete(h, "GET", "/profile", nil, c).Body.String()
	if !strings.Contains(corps, html("relais.example.com "+strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))))) || strings.Contains(corps, "[relais.example.com]") {
		t.Error("port 22 : ligne known_hosts sans crochets attendue")
	}
}
