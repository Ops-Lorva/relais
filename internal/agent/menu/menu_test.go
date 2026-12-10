package menu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// lancements records the commands started by the menu.
type lancements struct {
	appels [][]string
	code   int
}

func (l *lancements) lancer(nom string, args ...string) (int, error) {
	l.appels = append(l.appels, append([]string{nom}, args...))
	return l.code, nil
}

// essai plays touches in the menu, until the end of input, and returns
// the screen produced.
func essai(t *testing.T, f *local.Faux, touches string) (string, *lancements) {
	t.Helper()
	return essaiDepuis(t, f, strings.NewReader(touches))
}

func essaiDepuis(t *testing.T, f *local.Faux, entree io.Reader) (string, *lancements) {
	t.Helper()
	var sortie bytes.Buffer
	l := &lancements{}
	m := nouveauMenu(f, entree, &sortie, "fr")
	m.lancer = l.lancer
	if err := m.boucle(); err != nil {
		t.Fatal(err)
	}
	return sortie.String(), l
}

func faux() *local.Faux {
	return &local.Faux{
		EtatBoitier: agentproto.Etat{
			Ports:  []agentproto.Port{{ID: "console1", Nom: "FTDI FT232R USB UART", Adaptateur: true, Vitesse: 9600}},
			Reseau: agentproto.Reseau{Profil: "atelier", Adresses: []string{"192.0.2.3/24"}, Passerelle: "192.0.2.1"},
		},
		EtatHub:         local.EtatHub{Provisionne: true, EnLigne: true, Chemin: "tunnel", Nom: "relais-04", URL: "https://hub.example"},
		ListeInterfaces: []string{"eth0", "wlan0"},
	}
}

func TestMenuPrincipal(t *testing.T) {
	ecran, l := essai(t, faux(), "q")
	for _, s := range []string{"relais-04", "1 Console", "2 Scripts", "3 Fichiers", "4 Profils", "5 Scan", "6 Capture", "7 Hub", "8 Shell", "q quitter"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if len(l.appels) != 0 {
		t.Fatalf("%v", l.appels)
	}
	// Arrows then Enter: the seventh entry (Hub), then back and exit.
	ecran, _ = essai(t, faux(), "\x1b[B\x1b[B\x1b[B\x1b[B\x1b[B\x1b[B\rqq")
	if !strings.Contains(ecran, "https://hub.example") {
		t.Fatalf("Hub non ouvert :\n%s", ecran)
	}
}

func TestQuitterToujoursPossible(t *testing.T) {
	// End of input (Ctrl-D, disconnection): the menu returns, wherever it
	// is.
	for _, touches := range []string{"", "\x04", "1", "4", "5", "6", "2", "3", "\x03"} {
		essai(t, faux(), touches)
	}
}

func TestShellPuisRetour(t *testing.T) {
	ecran, l := essai(t, faux(), "8q")
	if len(l.appels) != 1 || strings.Join(l.appels[0], " ") != "/bin/bash -l" {
		t.Fatalf("%v", l.appels)
	}
	// The menu is redrawn after the shell.
	if strings.Count(ecran, "8 Shell") < 2 {
		t.Fatalf("menu non redessiné :\n%s", ecran)
	}
}

func TestCommandeSCPPassee(t *testing.T) {
	f := faux()
	l := &lancements{code: 3}
	var sortie bytes.Buffer
	env := map[string]string{"SSH_ORIGINAL_COMMAND": "scp -t echange/", "SSH_CONNECTION": "198.51.100.7 51234 192.0.2.3 22"}
	code, err := Principal(Environnement{
		Entree:  os.Stdin,
		Sortie:  &sortie,
		Env:     func(c string) string { return env[c] },
		Service: func() (local.Service, error) { return f, nil },
		Lancer:  l.lancer,
	})
	if err != nil || code != 3 {
		t.Fatalf("%d %v", code, err)
	}
	if len(l.appels) != 1 || strings.Join(l.appels[0], "|") != "/bin/bash|-c|scp -t echange/" {
		t.Fatalf("%q", l.appels)
	}
	if sortie.Len() != 0 {
		t.Fatalf("le menu a écrit sur le canal de scp : %q", sortie.String())
	}
	if len(f.Connexions) != 2 || f.Connexions[0].Action != "entree" || f.Connexions[1].Action != "sortie" || f.Connexions[0].Origine != "198.51.100.7" {
		t.Fatalf("%+v", f.Connexions)
	}

	// Service unreachable: the command goes through anyway.
	l = &lancements{}
	code, err = Principal(Environnement{
		Entree:  os.Stdin,
		Sortie:  &sortie,
		Env:     func(c string) string { return env[c] },
		Service: func() (local.Service, error) { return nil, errors.New("socket absente") },
		Lancer:  l.lancer,
	})
	if err != nil || code != 0 || len(l.appels) != 1 {
		t.Fatalf("%d %v %v", code, err, l.appels)
	}
}

func TestNonInteractif(t *testing.T) {
	// Input that is not a terminal: the shell, without a menu.
	tube := filepath.Join(t.TempDir(), "entree")
	if err := os.WriteFile(tube, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	entree, err := os.Open(tube)
	if err != nil {
		t.Fatal(err)
	}
	defer entree.Close()
	f := faux()
	l := &lancements{}
	var sortie bytes.Buffer
	code, err := Principal(Environnement{
		Entree:  entree,
		Sortie:  &sortie,
		Env:     func(string) string { return "" },
		Service: func() (local.Service, error) { return f, nil },
		Lancer:  l.lancer,
	})
	if err != nil || code != 0 || len(l.appels) != 1 || strings.Join(l.appels[0], " ") != "/bin/bash -l" {
		t.Fatalf("%d %v %v", code, err, l.appels)
	}
	if strings.Contains(sortie.String(), "Shell") {
		t.Fatalf("menu dessiné : %q", sortie.String())
	}
}

func TestLangue(t *testing.T) {
	for env, attendu := range map[string]string{"fr_FR.UTF-8": "fr", "es_ES.UTF-8": "es", "en_GB.UTF-8": "en", "de_DE.UTF-8": "en", "": "en", "C.UTF-8": "en"} {
		if l := langue(func(c string) string {
			if c == "LANG" {
				return env
			}
			return ""
		}); l != attendu {
			t.Errorf("%q : %s", env, l)
		}
	}
}

func TestCataloguesMenu(t *testing.T) {
	for langue, cles := range i18n.Manquantes() {
		for _, c := range cles {
			if strings.HasPrefix(c, "menu.") {
				t.Errorf("%s : %s manquante", langue, c)
			}
		}
	}
	if i18n.T("fr", "menu.network") == "menu.network" {
		t.Fatal("catalogue non chargé")
	}
}

// outilsFaux returns a capture that writes two lines then waits for the
// stop.
type outilsFaux struct {
	capture outils.Capture
	arrete  chan struct{}
}

func (o *outilsFaux) Capturer(_ context.Context, c outils.Capture) (string, error) {
	o.capture = c
	return "capture-1", nil
}
func (o *outilsFaux) Scanner(context.Context, outils.Scan) (string, error) {
	return "", errHorsReseau
}
func (o *outilsFaux) Ping(context.Context, string, int) (string, error)  { return "", nil }
func (o *outilsFaux) Traceroute(context.Context, string) (string, error) { return "", nil }
func (o *outilsFaux) Resoudre(context.Context, string, string) (outils.Resultat, error) {
	return outils.Resultat{}, nil
}
func (o *outilsFaux) Suivre(string) (<-chan string, func() outils.Resultat, error) {
	c := make(chan string)
	go func() {
		c <- "Capturing on 'eth0'"
		c <- "12 packets captured"
		<-o.arrete
		close(c)
	}()
	return c, func() outils.Resultat {
		return outils.Resultat{Type: "capture", Fichier: "20261203-150405-eth0.pcapng", Fin: 1}
	}, nil
}
func (o *outilsFaux) Arreter(string) error     { close(o.arrete); return nil }
func (o *outilsFaux) Liste() []outils.Resultat { return nil }

func TestCaptureSuivieEtArretee(t *testing.T) {
	f := faux()
	o := &outilsFaux{arrete: make(chan struct{})}
	f.LesOutils = o
	// Capture, eth0, 5 minutes, filter, then q to stop, exit, q.
	ecran, _ := essai(t, f, "612port 22\rqexit\rq")
	if o.capture != (outils.Capture{Interface: "eth0", Filtre: "port 22", Duree: 5 * time.Minute}) {
		t.Fatalf("%+v", o.capture)
	}
	for _, s := range []string{"q : arrêter", "20261203-150405-eth0.pcapng"} {
		if !strings.Contains(ecran, s) {
			t.Fatalf("%q absent :\n%s", s, ecran)
		}
	}
	// Box error (target refused): displayed, back to the menu.
	ecran, _ = essai(t, f, "51; rm -rf /\r\rq")
	if !strings.Contains(ecran, "Erreur : "+errHorsReseau.Error()) {
		t.Fatalf("%s", ecran)
	}
}

var errHorsReseau = errors.New("cible hors des réseaux du boîtier")

// apresOutil gives avant, then, once the tool is finished, apres: what is
// typed after the result is not read while the tool runs.
type apresOutil struct {
	avant, apres string
	fini         chan struct{}
	etape        int
}

func (e *apresOutil) Read(b []byte) (int, error) {
	e.etape++
	switch e.etape {
	case 1:
		return copy(b, e.avant), nil
	case 2:
		<-e.fini
		return copy(b, e.apres), nil
	}
	return 0, io.EOF
}

// outilFini returns a tool that writes lignes, ends on its own and
// signals its end through fini.
type outilFini struct {
	outilsFaux
	lignes   []string
	resultat outils.Resultat
	fini     chan struct{}
}

func (o *outilFini) Capturer(context.Context, outils.Capture) (string, error) {
	return "capture-1", nil
}
func (o *outilFini) Scanner(context.Context, outils.Scan) (string, error) { return "scan-1", nil }
func (o *outilFini) Arreter(string) error                                 { return nil }
func (o *outilFini) Suivre(string) (<-chan string, func() outils.Resultat, error) {
	c := make(chan string, len(o.lignes))
	for _, l := range o.lignes {
		c <- l
	}
	close(c)
	return c, func() outils.Resultat {
		close(o.fini)
		return o.resultat
	}, nil
}

// TestOutilAttendExit: a tool's result stays on screen; any key, another
// input or Ctrl-C do not bring back to the menu, only "exit", "q" or
// "quitter" then Enter. The path of the kept file follows the result.
func TestOutilAttendExit(t *testing.T) {
	for _, sortie := range []string{"exit", "q", "quitter", "EXIT"} {
		f := faux()
		o := &outilFini{lignes: []string{"Capturing on 'eth0'", "12 packets captured"}, fini: make(chan struct{}),
			resultat: outils.Resultat{Type: "capture", Fichier: "20261203-150405-eth0.pcapng", Fin: 1}}
		f.LesOutils = o
		ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "612\r", apres: " x\r\x03\r" + sortie + "\rq", fini: o.fini})
		fin := strings.Index(ecran, "Capture enregistrée")
		if fin < 0 {
			t.Fatalf("%s : résultat absent :\n%s", sortie, ecran)
		}
		apres := ecran[fin:]
		if !strings.Contains(apres, "/var/lib/relais/captures/20261203-150405-eth0.pcapng") {
			t.Errorf("%s : chemin absent :\n%q", sortie, apres)
		}
		consigne := "Tapez exit puis Entrée pour revenir au menu"
		// One instruction, then one per refused input: "x", Ctrl-C, empty.
		if n := strings.Count(apres, "\r\n"+ansiLigne+consigne); n != 4 {
			t.Errorf("%s : consigne affichée %d fois, 4 attendues :\n%q", sortie, n, apres)
		}
		// Nothing clears the screen before exiting: the menu comes back after
		// the last instruction only.
		derniere := strings.LastIndex(apres, consigne)
		if strings.Contains(apres[:derniere], ansiEffacer) || !strings.Contains(apres[derniere:], ansiEffacer) {
			t.Errorf("%s : écran effacé avant exit, ou menu non revenu :\n%q", sortie, apres)
		}
		if !strings.Contains(ecran, "12 packets captured") {
			t.Errorf("%s : sortie de l'outil absente", sortie)
		}
	}
	// End of input (session cut): the menu ends.
	f := faux()
	f.LesOutils = &outilFini{fini: make(chan struct{}), resultat: outils.Resultat{Type: "capture", Fin: 1}}
	essai(t, f, "612\r")
}

// TestOutilPagination: a result taller than the screen is browsed page by
// page (p); q closes the pagination and brings back to the instruction.
func TestOutilPagination(t *testing.T) {
	// Like nmap: each host found goes through the stream.
	var hotes []outils.Hote
	var flux []string
	for i := range 40 {
		hotes = append(hotes, outils.Hote{IP: fmt.Sprintf("192.0.2.%d", i+1), Nom: fmt.Sprintf("hote-%02d", i+1)})
		flux = append(flux, fmt.Sprintf("192.0.2.%d hote-%02d", i+1, i+1))
	}
	f := faux()
	o := &outilFini{lignes: flux, fini: make(chan struct{}), resultat: outils.Resultat{Type: "scan", Fichier: "20261203-150405.xml", Hotes: hotes, Fin: 1}}
	f.LesOutils = o
	// Scan, discovery, target; then p, Space, ↑, q (pagination), exit, q.
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "51192.0.2.0/24\r", apres: "p\r \x1b[Aqexit\rq", fini: o.fini})
	for _, s := range []string{
		"parcourir le résultat",
		"/var/lib/relais/scans/20261203-150405.xml",
		"Lignes 1 à 20 sur 43", "Lignes 21 à 40 sur 43", "Lignes 20 à 39 sur 43",
		"hote-40",
	} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent :\n%s", s, ecran)
		}
	}
	// Leaving the pagination: back to the instruction, not to the menu.
	q := strings.LastIndex(ecran, "Lignes 20 à 39 sur 43")
	if !strings.Contains(ecran[q:], "Tapez exit puis Entrée pour revenir au menu") {
		t.Errorf("consigne absente après la pagination :\n%q", ecran[q:])
	}
	// Short: no pagination offered.
	o = &outilFini{fini: make(chan struct{}), resultat: outils.Resultat{Type: "capture", Fichier: "a.pcapng", Fin: 1}}
	f.LesOutils = o
	if ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "612\r", apres: "exit\rq", fini: o.fini}); strings.Contains(ecran, "parcourir") || !strings.Contains(ecran, "Tapez exit") {
		t.Errorf("pagination proposée pour un résultat court :\n%s", ecran)
	}
}

// TestScanSansDoublon: the hosts go through the stream; the summary only
// gives their number and the file, without listing them again.
func TestScanSansDoublon(t *testing.T) {
	f := faux()
	o := &outilFini{lignes: []string{"Découverte : 50 %", "192.0.2.7 sw-coeur 00:11:22:33:44:55 (Cisco)"}, fini: make(chan struct{}),
		resultat: outils.Resultat{Type: "scan", Fichier: "a.xml", Fin: 1, Hotes: []outils.Hote{{IP: "192.0.2.7", Nom: "sw-coeur", MAC: "00:11:22:33:44:55", Fabricant: "Cisco"}}}}
	f.LesOutils = o
	ecran, _ := essaiDepuis(t, f, &apresOutil{avant: "51192.0.2.0/24\r", apres: "exit\rq", fini: o.fini})
	if n := strings.Count(ecran, "192.0.2.7"); n != 1 {
		t.Errorf("hôte affiché %d fois :\n%s", n, ecran)
	}
	for _, s := range []string{"1 hôte trouvé.", "/var/lib/relais/scans/a.xml"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent :\n%s", s, ecran)
		}
	}
}

// TestMessageCourtEntree: a one-line message only closes with Enter; any
// key, the arrows (mouse wheel) or Esc do not bring back to the menu.
func TestMessageCourtEntree(t *testing.T) {
	f := faux() // without tools: Capture answers with an error message
	ecran, _ := essai(t, f, "6 x\x1b[A\x1b[Bq\rq")
	consigne := "Entrée pour continuer"
	i := strings.Index(ecran, consigne)
	if i < 0 {
		t.Fatalf("consigne absente :\n%s", ecran)
	}
	// A single page redrawn afterwards: the menu, after Enter; the other keys
	// did nothing.
	if n := strings.Count(ecran[i:], ansiEffacer+ansiInverse); n != 1 {
		t.Fatalf("%d pages après le message, 1 attendue :\n%q", n, ecran[i:])
	}
}

// TestFichiersAttendExit: the list of files stays displayed until exit;
// when long, it is browsed with p.
func TestFichiersAttendExit(t *testing.T) {
	f := faux()
	f.Contenus = map[string]map[string][]byte{"echange": {}}
	for i := range 30 {
		f.Contenus["echange"][fmt.Sprintf("config-%02d.txt", i)] = []byte("x")
	}
	ecran, _ := essai(t, f, "3 \x1b[A\rp\r qexit\rq")
	debut := strings.Index(ecran, "config-00.txt")
	if debut < 0 {
		t.Fatalf("liste absente :\n%s", ecran)
	}
	apres := ecran[debut:]
	// Longer than the screen, the instruction goes on its own lines.
	consigne := "Tapez exit puis Entrée pour revenir au menu, p puis"
	if n := strings.Count(apres, "\r\n"+ansiLigne+consigne); n < 2 {
		t.Errorf("consigne rappelée %d fois :\n%q", n, apres)
	}
	premiere := strings.Index(apres, consigne)
	p := strings.Index(apres, "Lignes ")
	if premiere < 0 || p < premiere {
		t.Fatalf("consigne ou pagination absente :\n%q", apres)
	}
	// Between the instruction and the pagination, only the pagination's page
	// clears the screen: the key and the arrow did nothing.
	if n := strings.Count(apres[premiere:p], ansiEffacer); n != 1 {
		t.Errorf("%d effacements avant la pagination, 1 attendu :\n%q", n, apres[premiere:p])
	}
	if !strings.Contains(apres[p:], consigne) {
		t.Errorf("consigne absente après la pagination :\n%q", apres[p:])
	}
}

// TestHubAttendExit: the hub's state (several lines) follows the same
// rule.
func TestHubAttendExit(t *testing.T) {
	f := faux()
	f.EtatHub = local.EtatHub{Provisionne: true, URL: "https://hub.example.test"}
	ecran, _ := essai(t, f, "7 \rexit\rq")
	i := strings.Index(ecran, "hub.example.test")
	if i < 0 || strings.Count(ecran[i:], "Tapez exit puis Entrée pour revenir au menu") < 2 {
		t.Fatalf("écran :\n%q", ecran)
	}
}

// TestHubCauseTraduite: the cause of an inactive tunnel is displayed
// under the label of the box's local page, never as a raw code; an
// unknown cause stays readable as is.
func TestHubCauseTraduite(t *testing.T) {
	for _, c := range []struct{ langue, cause, attendu string }{
		{"fr", "udp_bloque", "Cause : UDP bloqué par le réseau"},
		{"en", "udp_bloque", "Cause: UDP blocked by the network"},
		{"es", "udp_bloque", "Causa: UDP bloqueado por la red"},
		{"fr", "noyau", "Cause : WireGuard absent du système"},
		{"en", "noyau", "Cause: WireGuard missing from the system"},
		{"es", "noyau", "Causa: WireGuard ausente del sistema"},
		{"fr", "config", "Cause : configuration refusée"},
		{"en", "config", "Cause: configuration rejected"},
		{"es", "config", "Causa: configuración rechazada"},
		{"fr", "inedite", "Cause : inedite"},
	} {
		f := faux()
		f.EtatHub = local.EtatHub{Provisionne: true, URL: "https://hub.example.test", Cause: c.cause}
		var sortie bytes.Buffer
		m := nouveauMenu(f, strings.NewReader("7 \rexit\rq"), &sortie, c.langue)
		m.lancer = (&lancements{}).lancer
		if err := m.boucle(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(sortie.String(), c.attendu) {
			t.Errorf("%s %s : %q absent de l'écran :\n%q", c.langue, c.cause, c.attendu, sortie.String())
		}
	}
}
