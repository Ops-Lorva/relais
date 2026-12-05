package aide

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestMain : lancé sous le nom relais-agent (lien posé par banc), le
// binaire de test est « relais-agent aide … » ; RELAIS_TEST_ARGS note ses
// arguments.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "relais-agent" {
		if f := os.Getenv("RELAIS_TEST_ARGS"); f != "" {
			if a, err := os.OpenFile(f, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600); err == nil {
				json.NewEncoder(a).Encode(os.Args)
				a.Close()
			}
		}
		if len(os.Args) < 2 || os.Args[1] != "aide" {
			os.Exit(CodeUsage)
		}
		os.Exit(Commande(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

const (
	racineAide = "../../../deploy/aide"
	jetonTest  = "jeton-de-l-execution"
	mdpTest    = "Mdp-tres-secret-42"
)

// servirSocket sert les opérations aide.* de x sur une socket, comme
// l'agent : jeton et exécution vérifiés, puis le service.
func servirSocket(t *testing.T, svc *Service, x Execution) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", socket)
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
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				var q Trame
				if LireTrame(r, &q) != nil {
					return
				}
				if q.Jeton != jetonTest || q.ID != x.ID || !strings.HasPrefix(q.Op, PrefixeOp) || q.Aide == nil {
					json.NewEncoder(c).Encode(Trame{Erreur: "jeton refusé"})
					return
				}
				svc.Servir(x, strings.TrimPrefix(q.Op, PrefixeOp), *q.Aide, r, c)
			}()
		}
	}()
	return socket
}

// banc est un script prêt à lancer : socket de l'agent, faux hub, lien
// relais-agent vers le binaire de test.
type banc struct {
	env  []string
	dir  string
	args string
	hub  *fauxHub
	svc  *Service
	f    *fauxEquipement
}

func nouveauBanc(t *testing.T, connexion string, f *fauxEquipement, console func(string, int64, string) (Console, error)) *banc {
	t.Helper()
	bin := t.TempDir()
	moi, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moi, filepath.Join(bin, "relais-agent")); err != nil {
		t.Fatal(err)
	}
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	svc := Nouveau(Composants{Dossier: t.TempDir(), Console: console})
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "jeton-agent")
	x := Execution{ID: "x-9", Connexion: connexion, Destination: "site"}
	t.Cleanup(func() { svc.Fermer(x.ID) })
	aide, _ := filepath.Abs(racineAide)
	b := &banc{dir: t.TempDir(), hub: h, svc: svc, f: f}
	b.args = filepath.Join(b.dir, "..", filepath.Base(b.dir)+".args")
	b.env = []string{
		"PATH=" + bin + ":/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "RELAIS_AIDE=" + aide + "/relais.sh", "PYTHONPATH=" + aide,
		"RELAIS_SOCKET=" + servirSocket(t, svc, x), "RELAIS_JETON=" + jetonTest, "RELAIS_EXECUTION=" + x.ID,
		"RELAIS_CONNEXION=" + connexion, "RELAIS_DESTINATION=site", "RELAIS_TEST_ARGS=" + b.args,
		"RELAIS_ACCES_USER=admin", "RELAIS_ACCES_PASS=" + mdpTest, "RELAIS_ACCES_ENABLE=" + mdpTest,
	}
	return b
}

func (b *banc) lancer(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Env = b.dir, b.env
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasSuffix(string(out), "scenario ok\n") {
		t.Fatalf("%v : %v\n%s", args, err, out)
	}
	return string(out)
}

// verifier : l'équipement a reçu le secret, qui n'est passé dans aucun
// argument de relais-agent ni dans la sortie ; le rapport est au hub.
func (b *banc) verifier(t *testing.T, sortie string) {
	t.Helper()
	if !slices.Contains(b.f.recu(), "username x secret "+mdpTest) {
		t.Errorf("secret non reçu par l'équipement : %q", b.f.recu())
	}
	if strings.Contains(sortie, mdpTest) || !strings.Contains(sortie, Masque) {
		t.Errorf("secret dans la sortie : %q", sortie)
	}
	args, err := os.ReadFile(b.args)
	if err != nil || !strings.Contains(string(args), "envoyer-secret") || strings.Contains(string(args), mdpTest) {
		t.Errorf("arguments de relais-agent : %v\n%s", err, args)
	}
	if b.hub.nombre() != 1 || b.hub.recus[0].Header.Get("X-Relais-Nom") != "Rapport%20final.md" || string(b.hub.corps[0]) != "rapport\n" {
		t.Errorf("dépôt : %d", b.hub.nombre())
	}
}

// TestBibliothequeShell : relais.sh pour de vrai, contre un faux
// commutateur en telnet puis en SSH.
func TestBibliothequeShell(t *testing.T) {
	for _, nature := range []string{"telnet", "ssh"} {
		t.Run(nature, func(t *testing.T) {
			f := &fauxEquipement{login: nature == "telnet", utilisateur: "admin", mdp: mdpTest, enable: mdpTest}
			var adresse string
			if nature == "telnet" {
				adresse = fauxTelnet(t, f)
			} else {
				var arreter func()
				adresse, arreter = fauxSSH(t, "127.0.0.1:0", nouvelleCleHote(t), f, nil)
				t.Cleanup(arreter)
			}
			b := nouveauBanc(t, nature+":"+adresse, f, nil)
			sc, _ := filepath.Abs(racineAide + "/tests/scenario.sh")
			b.verifier(t, b.lancer(t, "sh", sc))
		})
	}
}

// TestBibliothequePython : relais.py pour de vrai, en SSH.
func TestBibliothequePython(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 absent")
	}
	f := &fauxEquipement{utilisateur: "admin", mdp: mdpTest, enable: mdpTest}
	adresse, arreter := fauxSSH(t, "127.0.0.1:0", nouvelleCleHote(t), f, nil)
	defer arreter()
	b := nouveauBanc(t, "ssh:"+adresse, f, nil)
	sc, _ := filepath.Abs(racineAide + "/tests/scenario.py")
	b.verifier(t, b.lancer(t, "python3", sc))
}

// fausseConsole est une place dans la salle d'un port : clavier pris,
// breaks comptés.
type fausseConsole struct {
	net.Conn
	mu           sync.Mutex
	main, breaks int
}

func (c *fausseConsole) PrendreLaMain() error { c.mu.Lock(); c.main++; c.mu.Unlock(); return nil }
func (c *fausseConsole) Break() error         { c.mu.Lock(); c.breaks++; c.mu.Unlock(); return nil }

// TestBibliothequeConsole : console par la salle du port (clavier pris,
// identité de l'exécution), login, break ; break refusé hors console.
func TestBibliothequeConsole(t *testing.T) {
	f := &fauxEquipement{login: true, utilisateur: "admin", mdp: mdpTest, enable: mdpTest}
	var cons *fausseConsole
	var port, qui string
	b := nouveauBanc(t, "console:console1", f, func(p string, _ int64, id string) (Console, error) {
		a, c := net.Pipe()
		go func() { f.servir(c); c.Close() }()
		cons, port, qui = &fausseConsole{Conn: a}, p, id
		return cons, nil
	})
	sc := filepath.Join(b.dir, "console.sh")
	os.WriteFile(sc, []byte(`. "$RELAIS_AIDE"
relais_connect || exit 10
relais_console_login || exit 11
relais_break || exit 12
relais_envoyer "show version" && relais_attendre_invite '# *$' 5 || exit 13
echo "scenario ok"
`), 0o600)
	out := b.lancer(t, "sh", sc)
	if cons == nil || port != "console1" || qui != "script:x-9" || cons.main != 1 || cons.breaks != 1 || !strings.Contains(out, "Switch#") {
		t.Fatalf("console %q %q %+v : %s", port, qui, cons, out)
	}

	// Hors console, break est un échec attendu.
	b = nouveauBanc(t, "ssh:192.0.2.1", f, nil)
	os.WriteFile(sc, []byte(`. "$RELAIS_AIDE"; relais_break; [ $? -eq 1 ] && echo "scenario ok"`+"\n"), 0o600)
	b.lancer(t, "sh", sc)
}

// TestCommandeCodes : usage (2), hors exécution ou jeton refusé (3),
// connexion impossible (1).
func TestCommandeCodes(t *testing.T) {
	b := nouveauBanc(t, "telnet:127.0.0.1:1", &fauxEquipement{}, nil)
	sc := filepath.Join(b.dir, "codes.sh")
	os.WriteFile(sc, []byte(`. "$RELAIS_AIDE"
relais-agent aide; [ $? -eq 2 ] || exit 10
relais-agent aide danser; [ $? -eq 2 ] || exit 11
relais_envoyer "a" "b"; [ $? -eq 2 ] || exit 12
relais_attendre_invite '(' 2>/dev/null; [ $? -eq 2 ] || exit 13
relais_connect 'pas bon'; [ $? -eq 2 ] || exit 14
relais_connect acces; [ $? -eq 1 ] || exit 15
RELAIS_JETON=faux relais-agent aide fin; [ $? -eq 3 ] || exit 16
RELAIS_JETON= relais-agent aide fin; [ $? -eq 3 ] || exit 17
relais_deposer absent.txt; [ $? -eq 1 ] || exit 18
echo "scenario ok"
`), 0o600)
	b.lancer(t, "sh", sc)
}

// TestContratDocsScripts : chaque fonction du tableau de la page Scripts,
// en français et en anglais, existe dans relais.sh, relais.py (même
// signature) et les commandes.
func TestContratDocsScripts(t *testing.T) {
	sh, err1 := os.ReadFile(racineAide + "/relais.sh")
	py, err2 := os.ReadFile(racineAide + "/relais.py")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	ligne := regexp.MustCompile("(?m)^\\| `(relais_[a-z_]+)[^`]*` \\| `([a-z_]+\\([^`]*\\))` \\| `([a-z-]+)[^`]*`")
	for _, page := range []string{"../../../docs/fr/scripts.md", "../../../docs/en/scripts.md"} {
		doc, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		vues := 0
		for _, m := range ligne.FindAllStringSubmatch(string(doc), -1) {
			vues++
			if !strings.Contains(string(sh), "\n"+m[1]+"() {") {
				t.Errorf("%s : relais.sh sans %s", page, m[1])
			}
			if !strings.Contains(string(py), "\ndef "+m[2]+":") {
				t.Errorf("%s : relais.py sans def %s", page, m[2])
			}
			if !slices.Contains(Commandes, m[3]) {
				t.Errorf("%s : commande %s absente", page, m[3])
			}
		}
		if vues != len(Commandes) {
			t.Fatalf("%d fonctions dans %s, %d commandes", vues, page, len(Commandes))
		}
	}
}
