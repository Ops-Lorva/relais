package bastion

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// lignesPermises sont les seules lignes d'un fichier généré : commentaire,
// Host suivi de motifs sûrs, ou option connue suivie d'une valeur sans
// espace.
var lignesPermises = regexp.MustCompile(`^(|# [^\n]*|host [A-Za-z0-9+/._-]+( [A-Za-z0-9+/._-]+)*|Host [A-Za-z0-9._-]+|    (HostName|User|Port|ProxyJump|HostKeyAlias|UserKnownHostsFile|StrictHostKeyChecking|UpdateHostKeys) [^\s]+)$`)

func verifierLignes(t *testing.T, f string) {
	t.Helper()
	for i, l := range strings.Split(f, "\n") {
		if !lignesPermises.MatchString(l) {
			t.Errorf("ligne %d hors format : %q", i+1, l)
		}
	}
}

// hubConfig rend une base avec deux sites et des boîtiers : Relais-01
// (site 1), Relais-02 (site 2), Atelier (sans site), Ancien (révoqué,
// site 1) ; Léa voit le site 1.
func hubConfig(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	d.Cfg.SSHListen, d.Cfg.URLPublique = ":2222", "https://relais.example.com"
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (1, 'Relais-01', 1, '10.77.0.2'), (2, 'Relais-02', 2, '10.77.0.3'), (3, 'Atelier', NULL, NULL)`,
		`INSERT INTO boitiers (id, nom, site_id, revoque_le) VALUES (4, 'Ancien', 1, 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

var lea = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}

// TestConfigSSH : un bloc du hub avec sa clé, un bloc par boîtier visible,
// rien pour un boîtier d'un autre site ou révoqué ; l'admin voit tout.
func TestConfigSSH(t *testing.T) {
	ctx := context.Background()
	d := hubConfig(t)
	pub, err := CleHote(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	cle := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	b, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr")
	if err != nil {
		t.Fatal(err)
	}
	f := string(b)
	verifierLignes(t, f)
	for _, m := range []string{
		"Host relais-hub\n    HostName relais.example.com\n    Port 2222\n    User lea\n    HostKeyAlias host\n    UserKnownHostsFile ~/.ssh/relais.conf\n    StrictHostKeyChecking yes\n",
		"Host Relais-01\n    HostName Relais-01\n    User tech\n    ProxyJump relais-hub\n",
		"Host Atelier\n    HostName Atelier\n",
		"# [relais.example.com]:2222 " + cle + "\n",
		"\nhost " + cle + "\n",
		ssh.FingerprintSHA256(pub),
	} {
		if !strings.Contains(f, m) {
			t.Errorf("fichier sans %q :\n%s", m, f)
		}
	}
	for _, m := range []string{"Relais-02", "Ancien"} {
		if strings.Contains(f, m) {
			t.Errorf("fichier avec %q", m)
		}
	}
	if !strings.HasSuffix(f, "\nhost "+cle+"\n") {
		t.Error("la clé du hub n'est pas la dernière ligne")
	}

	admin := &app.Utilisateur{ID: 2, Role: "admin"}
	if b, err = ConfigSSH(ctx, d, admin, "ana", "~/.ssh/relais.conf", "fr"); err != nil || !strings.Contains(string(b), "Host Relais-02\n") {
		t.Fatalf("admin : %v\n%s", err, b)
	}

	// Un boîtier ajouté apparaît au fichier suivant.
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id) VALUES (5, 'Relais-05', 1)`); err != nil {
		t.Fatal(err)
	}
	if b, _ = ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr"); !strings.Contains(string(b), "Host Relais-05\n") {
		t.Fatal("boîtier ajouté absent")
	}

	// Port 22 : ligne known_hosts sans crochets ni Port.
	d.Cfg.SSHListen = ":22"
	if b, _ = ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr"); !strings.Contains(string(b), "# relais.example.com "+cle) || strings.Contains(string(b), "Port ") {
		t.Fatalf("port 22 :\n%s", b)
	}

	// Rebond coupé ou hôte inconnu : pas de fichier.
	d.Cfg.SSHListen = ""
	if _, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr"); !errors.Is(err, ErrSansRebond) {
		t.Fatalf("rebond coupé : %v", err)
	}
	d.Cfg.SSHListen, d.Cfg.URLPublique = ":2222", ""
	if _, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr"); !errors.Is(err, ErrSansRebond) {
		t.Fatalf("hôte inconnu : %v", err)
	}
}

// TestConfigSSHNomsHostiles : un nom qui casserait la syntaxe est
// nettoyé (et le boîtier joint par son IP de tunnel) ou écarté ; aucune
// ligne ne sort du format, et ssh relit le fichier sans erreur.
func TestConfigSSHNomsHostiles(t *testing.T) {
	ctx := context.Background()
	d := hubConfig(t)
	hostiles := []struct {
		nom, ip string
	}{
		{"atelier 2", "10.77.0.10"},
		{"x\nProxyCommand touch /tmp/relais-p", "10.77.0.11"},
		{"x\rHost *", "10.77.0.12"},
		{"*", "10.77.0.13"},
		{"web?", "10.77.0.14"},
		{"!neg", "10.77.0.15"},
		{"-oProxyCommand=x", "10.77.0.16"},
		{"relais-hub", "10.77.0.17"},
		{"RELAIS-01", "10.77.0.18"},
		{"sans ip", ""},
		{`guillemet"`, "10.77.0.19"},
		{"tab\tulé", "10.77.0.20"},
	}
	for i, h := range hostiles {
		var ip any
		if h.ip != "" {
			ip = h.ip
		}
		if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (?, ?, 1, ?)`, 100+i, h.nom, ip); err != nil {
			t.Fatal(err)
		}
	}
	b, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr")
	if err != nil {
		t.Fatal(err)
	}
	f := string(b)
	verifierLignes(t, f)
	for _, m := range []string{
		"Host atelier-2\n    HostName 10.77.0.10\n",
		"Host x-ProxyCommand-touch-tmp-relais-p\n    HostName 10.77.0.11\n",
		"Host web\n    HostName 10.77.0.14\n",
		"Host neg\n    HostName 10.77.0.15\n",
		"Host oProxyCommand-x\n    HostName 10.77.0.16\n",
	} {
		if !strings.Contains(f, m) {
			t.Errorf("fichier sans %q", m)
		}
	}
	// Écartés : nom vide une fois nettoyé, alias du hub, doublon d'un
	// autre boîtier sans tenir compte de la casse, nom à nettoyer sans IP.
	for _, m := range []string{"10.77.0.13", "10.77.0.17", "10.77.0.18", "sans", "Host *"} {
		if strings.Contains(f, m) {
			t.Errorf("fichier avec %q", m)
		}
	}
	if n := strings.Count(f, "\nHost relais-hub\n"); n != 1 {
		t.Errorf("%d bloc(s) relais-hub", n)
	}

	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh absent : relecture par ssh -G sautée")
	}
	chemin := filepath.Join(t.TempDir(), "relais.conf")
	if err := os.WriteFile(chemin, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, hote := range []string{"Relais-01", "atelier-2", "x-ProxyCommand-touch-tmp-relais-p"} {
		sortie, err := exec.Command("ssh", "-F", chemin, "-G", hote).CombinedOutput()
		if err != nil {
			t.Fatalf("ssh -G %s : %v\n%s", hote, err, sortie)
		}
		if !strings.Contains(string(sortie), "\nproxyjump relais-hub\n") || strings.Contains(string(sortie), "proxycommand") {
			t.Errorf("ssh -G %s :\n%s", hote, sortie)
		}
	}
}

// TestConfigSSHValeursHostiles : chemin du fichier, identifiant, hôte et
// port publiés (environnement ou base), IP de tunnel : une valeur qui
// injecterait une directive (retour à la ligne + ProxyCommand, guillemet,
// NUL, zone IPv6) fait refuser le fichier, ou écarter le boîtier.
func TestConfigSSHValeursHostiles(t *testing.T) {
	ctx := context.Background()
	injection := "\nProxyCommand touch /tmp/relais-p"
	for _, f := range []string{"~/.ssh/relais.conf" + injection, `~/.ssh/re"lais.conf`, "~/.ssh/relais.conf\r", "~/.ssh/relais\x00.conf", "~/.ssh/mon fichier.conf", ""} {
		if b, err := ConfigSSH(ctx, hubConfig(t), lea, "lea", f, "fr"); err == nil {
			t.Errorf("fichier %q accepté :\n%s", f, b)
		}
	}
	for _, l := range []string{"lea" + injection, `lea"`, "-oProxyCommand=x", "lea:x", "", "lea\x00"} {
		if b, err := ConfigSSH(ctx, hubConfig(t), lea, l, "~/.ssh/relais.conf", "fr"); err == nil {
			t.Errorf("identifiant %q accepté :\n%s", l, b)
		}
	}
	for _, c := range []struct{ hote, port string }{
		{"relais.example.com" + injection, ""},
		{`relais"example.com`, ""},
		{"fe80::1%eth0" + injection, ""},
		{"-oProxyCommand=x", ""},
		{"relais.example.com", "2222" + injection},
		{"relais.example.com", "0"},
	} {
		d := hubConfig(t)
		d.Cfg.SSHHote, d.Cfg.SSHPort = c.hote, c.port
		if b, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr"); err == nil {
			t.Errorf("hôte %q, port %q de l'environnement acceptés :\n%s", c.hote, c.port, b)
		}
	}
	// En base, écrites sans passer par EnregistrerPublication.
	for cle, v := range map[string]string{reglagePort: "2222" + injection, reglageAdresse: "relais.example.com" + injection} {
		d := hubConfig(t)
		if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)`, cle, []byte(v)); err != nil {
			t.Fatal(err)
		}
		b, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr")
		if err == nil {
			verifierLignes(t, string(b))
			if strings.Contains(string(b), "ProxyCommand") {
				t.Errorf("%s hostile en base :\n%s", cle, b)
			}
		}
	}
	// IP de tunnel avec zone : le boîtier au nom à nettoyer est écarté.
	d := hubConfig(t)
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom, site_id, ip_tunnel) VALUES (50, 'a b', 1, ?)`, "fe80::1%x"+injection); err != nil {
		t.Fatal(err)
	}
	b, err := ConfigSSH(ctx, d, lea, "lea", "~/.ssh/relais.conf", "fr")
	if err != nil {
		t.Fatal(err)
	}
	verifierLignes(t, string(b))
	if strings.Contains(string(b), "Host a-b") || strings.Contains(string(b), "ProxyCommand") {
		t.Errorf("IP de tunnel hostile :\n%s", b)
	}
}

// TestConfigSSHAvecOpenSSH : le vrai client ssh, avec le seul fichier
// généré, vérifie la clé du hub sans question et rebondit vers le boîtier.
func TestConfigSSHAvecOpenSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh absent")
	}
	b := nouveauBanc(t)
	hote, port, _ := strings.Cut(b.adresse, ":")
	b.d.Cfg.SSHListen, b.d.Cfg.SSHHote, b.d.Cfg.SSHPort = ":"+port, hote, port
	dossier := t.TempDir()
	chemin := filepath.Join(dossier, "relais.conf")
	f, err := ConfigSSH(context.Background(), b.d, &app.Utilisateur{ID: 1, Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}, "lea", chemin, "fr")
	if err != nil {
		t.Fatal(err)
	}
	cle := filepath.Join(dossier, "cle")
	_, privee, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signataire, err := ssh.NewSignerFromKey(privee)
	if err != nil {
		t.Fatal(err)
	}
	b.ajouterCle(t, 1, signataire)
	blocCle, err := ssh.MarshalPrivateKey(privee, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cle, pem.EncodeToMemory(blocCle), 0o600); err != nil {
		t.Fatal(err)
	}
	// Options du poste de test, avant les blocs du fichier.
	entete := "IdentityFile " + cle + "\nIdentitiesOnly yes\nIdentityAgent none\nBatchMode yes\nConnectTimeout 10\n\n"
	if err := os.WriteFile(chemin, append([]byte(entete), f...), 0o600); err != nil {
		t.Fatal(err)
	}
	// Le faux sshd du boîtier renvoie sa bannière puis l'écho : la
	// poignée de main avec le boîtier échoue, mais seulement après que le
	// hub a été vérifié et le rebond ouvert.
	sortie, _ := exec.Command("ssh", "-F", chemin, "Relais-01", "true").CombinedOutput()
	if strings.Contains(string(sortie), "Host key verification failed") && b.nombreOuverts() == 0 {
		t.Fatalf("clé du hub refusée :\n%s", sortie)
	}
	if strings.Contains(string(sortie), "authenticity of host") {
		t.Fatalf("question à la première connexion :\n%s", sortie)
	}
	if b.nombreOuverts() != 1 {
		t.Fatalf("%d rebond(s) ouvert(s) ; ssh :\n%s", b.nombreOuverts(), sortie)
	}
}
