package console

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/aide"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/cliguard"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// trustHostKey retains the fake sshd's host key for 192.0.2.10, as a
// first human session would have.
func trustHostKey(t *testing.T, b *banc, s *fauxSSHD) {
	t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE connexions_declarees SET cle_hote = ? WHERE adresse = '192.0.2.10'`, texteCle(s.cle.PublicKey())); err != nil {
		t.Fatal(err)
	}
}

func iosTarget() CLITarget {
	return CLITarget{BoxID: 1, Connection: "ssh:192.0.2.10", CredentialID: 1, Platform: cliguard.IOS, Reason: "mcp c-0123456789abcdef"}
}

func openCLI(t *testing.T, b *banc, u *app.Utilisateur, c CLITarget) (*CLISession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := OpenCLI(ctx, b.d, u, c)
	if s != nil {
		t.Cleanup(func() { s.Close(context.Background()) })
	}
	return s, err
}

// TestOpenCLIRunsAndRecords: SSH through a stream of the box, password of
// the vault, pager turned off, a command's output without its echo nor
// the prompt, the secrets masked; the raw session recorded as type ssh,
// journal.credential_used with the reason and never a value.
func TestOpenCLIRunsAndRecords(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	trustHostKey(t, b, s)
	s.reponses = map[string]string{"show clock": "*10:00:00.000 UTC Thu Dec 10 2026", "show leak": "value " + mdpSSH + " end"}
	cli, err := openCLI(t, b, lea, iosTarget())
	if err != nil {
		t.Fatal(err)
	}
	out, err := cli.Run("show clock", false, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"*10:00:00.000 UTC Thu Dec 10 2026"}) {
		t.Fatalf("%v %q", err, out.Lines)
	}
	out, err = cli.Run("show leak", false, 5*time.Second, 1<<16)
	if err != nil || len(out.Lines) != 1 || strings.Contains(out.Lines[0], mdpSSH) {
		t.Fatalf("%v %q", err, out.Lines)
	}
	if l := cli.Scrubber().Line("a " + enableSSH + " b " + mdpSSH); strings.Contains(l, enableSSH) || strings.Contains(l, mdpSSH) {
		t.Fatalf("scrubber %q", l)
	}
	if c := b.demandesTCP(); len(c) != 1 || c[0] != "192.0.2.10:22" {
		t.Fatalf("streams %v", c)
	}
	_, _, pty, _, recu, _ := s.etat()
	if pty != [2]int{cliCols, cliRows} || !strings.Contains(recu, "terminal length 0\r") || !strings.Contains(recu, "terminal width 0\r") {
		t.Fatalf("pty %v, received %q", pty, recu)
	}
	if err := cli.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := cli.SessionID()
	if id == 0 {
		t.Fatal("no session recorded")
	}
	var typ, port string
	var fin int64
	b.d.DB.QueryRow(`SELECT type, port_id, IFNULL(fin, 0) FROM sessions_terminal WHERE id = ?`, id).Scan(&typ, &port, &fin)
	if typ != "ssh" || port != "ssh:192.0.2.10" || fin == 0 {
		t.Fatalf("session %q %q %d", typ, port, fin)
	}
	if rec := strings.Join(lireEnregistrementID(t, b, id), "\n"); !strings.Contains(rec, "10:00:00.000 UTC") {
		t.Fatalf("recording %s", rec)
	}
	if d := texteJournal(t, b, "journal.credential_used"); !strings.Contains(d, "Accès IOS") || !strings.Contains(d, "mcp c-0123456789abcdef") {
		t.Fatalf("journal %q", d)
	}
	var journal strings.Builder
	rows, _ := b.d.DB.Query(`SELECT action || ' ' || IFNULL(detail, '') FROM journal`)
	for rows.Next() {
		var l string
		rows.Scan(&l)
		journal.WriteString(l + "\n")
	}
	rows.Close()
	for _, secret := range []string{mdpSSH, enableSSH} {
		if strings.Contains(journal.String(), secret) || strings.Contains(journaux.String(), secret) {
			t.Errorf("%q in the journal or the logs", secret)
		}
	}
	attendreQue(t, func() bool { _, _, _, _, _, actives := s.etat(); return actives == 0 })
}

// TestOpenCLIScrubsScopeSecrets: the session's output is scrubbed of
// every credential the hub could use through the box, not only the
// session's: a device may print another one (vault harvesting).
func TestOpenCLIScrubsScopeSecrets(t *testing.T) {
	b, s := bancSSH(t)
	journaux := journalHub(t)
	trustHostKey(t, b, s)
	s.reponses = map[string]string{"show leak": "other pas-le-bon-Zt9 end"}
	cli, err := openCLI(t, b, lea, iosTarget())
	if err != nil {
		t.Fatal(err)
	}
	out, err := cli.Run("show leak", false, 5*time.Second, 1<<16)
	if err != nil || len(out.Lines) != 1 {
		t.Fatalf("%v %q", err, out.Lines)
	}
	if l := cli.Scrubber().Line(out.Lines[0]); strings.Contains(l, "pas-le-bon-Zt9") {
		t.Fatalf("another credential of the site kept: %q", l)
	}
	if strings.Contains(journaux.String(), "pas-le-bon-Zt9") || strings.Contains(texteJournal(t, b, "journal.credential_used"), "Mauvais mot de passe") {
		t.Fatal("scope values logged or journaled as used")
	}
}

// TestOpenCLIPasswordPromptStops: a password prompt during a command is
// never answered.
func TestOpenCLIPasswordPromptStops(t *testing.T) {
	b, s := bancSSH(t)
	trustHostKey(t, b, s)
	cli, err := openCLI(t, b, lea, iosTarget())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Run("enable", false, 5*time.Second, 1<<16); !errors.Is(err, aide.ErrPasswordPrompt) {
		t.Fatalf("%v", err)
	}
	cli.Close(context.Background())
	_, _, _, _, recu, _ := s.etat()
	if strings.Contains(recu, mdpSSH) || strings.Contains(recu, enableSSH) {
		t.Fatalf("a secret was sent: %q", recu)
	}
}

// TestOpenCLIHostKeyRefused: a changed key, a key waiting for an admin, or
// no key retained yet (no human ever connected): nothing is unsealed nor
// sent, the changed key is noted for an admin.
func TestOpenCLIHostKeyRefused(t *testing.T) {
	for _, c := range []string{"changed", "pending", "none"} {
		t.Run(c, func(t *testing.T) {
			b, s := bancSSH(t)
			switch c {
			case "changed":
				b.d.DB.Exec(`UPDATE connexions_declarees SET cle_hote = ? WHERE adresse = '192.0.2.10'`, texteCle(signataire(t).PublicKey()))
			case "pending":
				trustHostKey(t, b, s)
				b.d.DB.Exec(`UPDATE connexions_declarees SET cle_hote_vue = ? WHERE adresse = '192.0.2.10'`, texteCle(signataire(t).PublicKey()))
			}
			if _, err := openCLI(t, b, lea, iosTarget()); !errors.Is(err, ErrCLIHostKey) {
				t.Fatalf("%v", err)
			}
			mdps, cles, _, _, _, _ := s.etat()
			if len(mdps) != 0 || cles != 0 {
				t.Fatalf("authenticated: %d passwords, %d keys", len(mdps), cles)
			}
			if n := compter(t, b, `SELECT COUNT(*) FROM journal WHERE action = 'journal.credential_used'`); n != 0 {
				t.Fatalf("credential unsealed %d times", n)
			}
			if c == "changed" {
				if n := compter(t, b, `SELECT COUNT(*) FROM connexions_declarees WHERE cle_hote_vue IS NOT NULL`); n != 1 {
					t.Fatal("changed key not noted")
				}
			} else if n := compter(t, b, `SELECT COUNT(*) FROM connexions_declarees WHERE cle_hote IS NOT NULL`); c == "none" && n != 0 {
				t.Fatal("key retained without a human")
			}
		})
	}
}

// TestOpenCLIRefusedBeforeAnyStream: every refusal that can be decided
// in the hub opens nothing on the box.
func TestOpenCLIRefusedBeforeAnyStream(t *testing.T) {
	noSSH := &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	delete(noSSH.Droits, droits.SSHDeclare)
	otherSite := &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	for _, c := range []struct {
		name   string
		u      *app.Utilisateur
		change func(*banc, *CLITarget)
		want   error
	}{
		{"not declared", lea, func(_ *banc, c *CLITarget) { c.Connection = "ssh:192.0.2.99" }, ErrCLINotDeclared},
		{"removed", lea, func(b *banc, _ *CLITarget) { b.d.DB.Exec(`UPDATE connexions_declarees SET retiree_le = 1`) }, ErrCLINotDeclared},
		{"telnet not declared", lea, func(_ *banc, c *CLITarget) { c.Connection = "telnet:192.0.2.10" }, ErrCLINotDeclared},
		{"bad connection", lea, func(_ *banc, c *CLITarget) { c.Connection = "console:console1" }, ErrCLINotDeclared},
		{"credential of another site", lea, func(_ *banc, c *CLITarget) { c.CredentialID = 3 }, ErrCLICredential},
		{"no credential", lea, func(_ *banc, c *CLITarget) { c.CredentialID = 0 }, ErrCLICredential},
		{"archived credential", lea, func(b *banc, _ *CLITarget) { b.d.DB.Exec(`UPDATE identifiants SET archive_le = 1 WHERE id = 1`) }, ErrCLICredential},
		{"offline", lea, func(b *banc, _ *CLITarget) { b.d.Agents.(*apptest.FauxAgents).Deconnecter(1) }, ErrCLIOffline},
		{"old agent", lea, func(b *banc, _ *CLITarget) { b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.6.0'`) }, ErrCLIAgentOutdated},
		{"revoked box", lea, func(b *banc, _ *CLITarget) { b.d.DB.Exec(`UPDATE boitiers SET revoque_le = 1`) }, ErrCLINotFound},
		{"site not seen", otherSite, func(*banc, *CLITarget) {}, ErrCLINotFound},
		{"without ssh.declare", noSSH, func(*banc, *CLITarget) {}, ErrCLIForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, s := bancSSH(t)
			trustHostKey(t, b, s)
			target := iosTarget()
			c.change(b, &target)
			if _, err := openCLI(t, b, c.u, target); !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if l := b.demandesTCP(); len(l) != 0 {
				t.Fatalf("streams opened: %v", l)
			}
		})
	}
}

// TestOpenCLIWrongPassword: an authentication refused by the device.
func TestOpenCLIWrongPassword(t *testing.T) {
	b, s := bancSSH(t)
	trustHostKey(t, b, s)
	target := iosTarget()
	target.CredentialID = 4
	if _, err := openCLI(t, b, lea, target); !errors.Is(err, ErrCLIAuth) {
		t.Fatalf("%v", err)
	}
}

// TestOpenCLILinuxSkipsLogin: on Linux the SSH session is already the
// user's shell: no enable, a $ prompt, no pager command.
func TestOpenCLILinuxSkipsLogin(t *testing.T) {
	b, s := bancSSH(t)
	trustHostKey(t, b, s)
	s.invite = "pi@relais:~$ "
	s.reponses = map[string]string{"uptime": " 10:00:00 up 3 days,  1 user"}
	target := iosTarget()
	target.Platform = cliguard.Linux
	cli, err := openCLI(t, b, lea, target)
	if err != nil {
		t.Fatal(err)
	}
	out, err := cli.Run("uptime", false, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{" 10:00:00 up 3 days,  1 user"}) {
		t.Fatalf("%v %q", err, out.Lines)
	}
	_, _, _, _, recu, _ := s.etat()
	if strings.Contains(recu, "enable") || strings.Contains(recu, "terminal") {
		t.Fatalf("received %q", recu)
	}
}

// fakeTelnet is a device on a telnet port: it negotiates echo and
// suppress-go-ahead, then Username:, Password:, then its prompt at each
// line, with echo. The hub's negotiation answers are skipped.
type fakeTelnet struct {
	prompt string
	mu     sync.Mutex
	got    []string // lines received
}

func (f *fakeTelnet) connect() (agentproto.Flux, error) {
	hub, device := net.Pipe()
	go func() {
		defer device.Close()
		device.Write([]byte{255, 251, 1, 255, 251, 3})
		io.WriteString(device, "\r\nUser Access Verification\r\n\r\nUsername: ")
		var line []byte
		step, command := 0, 0
		b := make([]byte, 256)
		for {
			n, err := device.Read(b)
			if err != nil {
				return
			}
			for _, c := range b[:n] {
				if command > 0 || c == 255 {
					// IAC verb option.
					command = (command + 1) % 3
					continue
				}
				switch c {
				case '\n':
				case '\r':
					l := string(line)
					line = line[:0]
					f.mu.Lock()
					f.got = append(f.got, l)
					f.mu.Unlock()
					switch step {
					case 0:
						io.WriteString(device, "\r\nPassword: ")
					case 1:
						if l != mdpSSH {
							io.WriteString(device, "\r\n% Login invalid\r\n\r\nUsername: ")
							step = -1
						} else {
							io.WriteString(device, "\r\n"+f.prompt)
						}
					default:
						if l == "show clock" {
							io.WriteString(device, "\r\n*10:00:00.000 UTC")
							device.Write([]byte{255, 241}) // NOP
						}
						io.WriteString(device, "\r\n"+f.prompt)
					}
					step++
				default:
					line = append(line, c)
					if step != 1 {
						device.Write([]byte{c})
					}
				}
			}
		}
	}()
	return &fluxTCPFaux{Conn: hub}, nil
}

// TestOpenCLITelnet: a declared telnet address on its own port, logged
// in with the vault's credential, recorded as type telnet.
func TestOpenCLITelnet(t *testing.T) {
	b, _ := bancSSH(t)
	b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'telnet', '192.0.2.20', 2323, 0)`)
	dev := &fakeTelnet{prompt: "sw-acces-02#"}
	fa := b.d.Agents.(*apptest.FauxAgents)
	var targets []string
	fa.Flux = func(_ int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		targets = append(targets, o.Cible)
		return dev.connect()
	}
	cli, err := openCLI(t, b, lea, CLITarget{BoxID: 1, Connection: "telnet:192.0.2.20", CredentialID: 1, Platform: cliguard.IOS, Reason: "mcp c-1"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := cli.Run("show clock", false, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"*10:00:00.000 UTC"}) {
		t.Fatalf("%v %q", err, out.Lines)
	}
	cli.Close(context.Background())
	if !slices.Equal(targets, []string{"192.0.2.20:2323"}) {
		t.Fatalf("streams %v", targets)
	}
	var typ string
	b.d.DB.QueryRow(`SELECT type FROM sessions_terminal WHERE id = ?`, cli.SessionID()).Scan(&typ)
	if typ != "telnet" {
		t.Fatalf("type %q", typ)
	}
	// The recording holds what the device printed, not the telnet
	// negotiation.
	rec := strings.Join(lireEnregistrementID(t, b, cli.SessionID()), "\n")
	if !strings.Contains(rec, "10:00:00.000 UTC") || strings.Contains(rec, `\ufffd`) || strings.Contains(rec, "\ufffd") || strings.Contains(rec, `\u00ff`) {
		t.Fatalf("recording %q", rec)
	}
}

// TestOpenCLITelnetUnsupportedPlatforms: Linux and Comware have no login
// the driver knows over telnet: refused before any stream.
func TestOpenCLITelnetUnsupportedPlatforms(t *testing.T) {
	for _, p := range []cliguard.Platform{cliguard.Linux, cliguard.Comware} {
		b, _ := bancSSH(t)
		b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port, ajoutee_le) VALUES (1, 'telnet', '192.0.2.20', 23, 0)`)
		if _, err := openCLI(t, b, lea, CLITarget{BoxID: 1, Connection: "telnet:192.0.2.20", CredentialID: 1, Platform: p}); !errors.Is(err, ErrCLIUnsupported) {
			t.Fatalf("%s: %v", p, err)
		}
		if l := b.demandesTCP(); len(l) != 0 {
			t.Fatalf("%s: streams %v", p, l)
		}
	}
}
