package menu

import (
	"bytes"
	"context"
	"errors"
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

// lancements retient les commandes lancées par le menu.
type lancements struct {
	appels [][]string
	code   int
}

func (l *lancements) lancer(nom string, args ...string) (int, error) {
	l.appels = append(l.appels, append([]string{nom}, args...))
	return l.code, nil
}

// essai joue touches dans le menu, jusqu'à la fin de l'entrée, et rend
// l'écran produit.
func essai(t *testing.T, f *local.Faux, touches string) (string, *lancements) {
	t.Helper()
	var sortie bytes.Buffer
	l := &lancements{}
	m := nouveauMenu(f, strings.NewReader(touches), &sortie, "fr")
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
	for _, s := range []string{"relais-04", "1 Réseau", "2 Console", "3 Fichiers", "4 Capture", "5 Scan", "6 Hub", "7 Shell", "q Quitter"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent de l'écran :\n%s", s, ecran)
		}
	}
	if len(l.appels) != 0 {
		t.Fatalf("%v", l.appels)
	}
	// Flèches puis Entrée : la sixième entrée (Hub), puis retour et sortie.
	ecran, _ = essai(t, faux(), "\x1b[B\x1b[B\x1b[B\x1b[B\x1b[B\rqq")
	if !strings.Contains(ecran, "https://hub.example") {
		t.Fatalf("Hub non ouvert :\n%s", ecran)
	}
}

func TestQuitterToujoursPossible(t *testing.T) {
	// Fin de l'entrée (Ctrl-D, déconnexion) : le menu rend la main, d'où
	// qu'il soit.
	for _, touches := range []string{"", "\x04", "1", "4", "5", "6", "2", "3", "\x03"} {
		essai(t, faux(), touches)
	}
}

func TestShellPuisRetour(t *testing.T) {
	ecran, l := essai(t, faux(), "7q")
	if len(l.appels) != 1 || strings.Join(l.appels[0], " ") != "/bin/bash -l" {
		t.Fatalf("%v", l.appels)
	}
	// Le menu est redessiné après le shell.
	if strings.Count(ecran, "7 Shell") < 2 {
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

	// Service injoignable : la commande passe quand même.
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
	// Entrée qui n'est pas un terminal : le shell, sans menu.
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

// outilsFaux rend une capture qui écrit deux lignes puis attend l'arrêt.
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
	// Capture, eth0, 5 minutes, filtre, puis q pour arrêter, une touche, q.
	ecran, _ := essai(t, f, "412port 22\rq q")
	if o.capture != (outils.Capture{Interface: "eth0", Filtre: "port 22", Duree: 5 * time.Minute}) {
		t.Fatalf("%+v", o.capture)
	}
	for _, s := range []string{"q : arrêter", "20261203-150405-eth0.pcapng"} {
		if !strings.Contains(ecran, s) {
			t.Fatalf("%q absent :\n%s", s, ecran)
		}
	}
	// Erreur du boîtier (cible refusée) : affichée, retour au menu.
	ecran, _ = essai(t, f, "51; rm -rf /\r q")
	if !strings.Contains(ecran, "Erreur : "+errHorsReseau.Error()) {
		t.Fatalf("%s", ecran)
	}
}

var errHorsReseau = errors.New("cible hors des réseaux du boîtier")
