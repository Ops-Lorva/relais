package web

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fauxOutils note les lancements ; Suivre rend le canal lignes.
type fauxOutils struct {
	mu      sync.Mutex
	lances  []string
	lignes  chan string
	liste   []outils.Resultat
	arretes []string
}

func (f *fauxOutils) noter(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lances = append(f.lances, s)
}

func (f *fauxOutils) Capturer(_ context.Context, c outils.Capture) (string, error) {
	if c.Filtre == "port vingt-deux" {
		return "", errors.New("filtre invalide")
	}
	f.noter("capture " + c.Interface + " " + c.Filtre + " " + c.Duree.String())
	return "c1", nil
}
func (f *fauxOutils) Scanner(_ context.Context, s outils.Scan) (string, error) {
	f.noter("scan " + s.Profil + " " + s.Cible)
	return "s1", nil
}
func (f *fauxOutils) Ping(_ context.Context, cible string, n int) (string, error) {
	f.noter("ping " + cible)
	return "p1", nil
}
func (f *fauxOutils) Traceroute(_ context.Context, cible string) (string, error) {
	f.noter("traceroute " + cible)
	return "t1", nil
}
func (f *fauxOutils) Resoudre(_ context.Context, nom, serveur string) (outils.Resultat, error) {
	f.noter("dns " + nom + " " + serveur)
	return outils.Resultat{Type: "dns", Lignes: []string{nom + " 192.0.2.2"}}, nil
}
func (f *fauxOutils) Suivre(id string) (<-chan string, func() outils.Resultat, error) {
	if id != "p1" {
		return nil, nil, errors.New("inconnu")
	}
	return f.lignes, func() outils.Resultat { return outils.Resultat{ID: id, Type: "ping", Erreur: "perte 50 %"} }, nil
}
func (f *fauxOutils) Arreter(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.arretes = append(f.arretes, id)
	return nil
}
func (f *fauxOutils) Liste() []outils.Resultat { return f.liste }

func fauxAvecOutils() (*local.Faux, *fauxOutils) {
	o := &fauxOutils{lignes: make(chan string), liste: []outils.Resultat{
		{ID: "s0", Type: "scan", Debut: 1796227000, Fin: 1796227060, Hotes: []outils.Hote{{IP: "192.0.2.50", Nom: "imprimante"}, {IP: "192.0.2.51"}}},
		{ID: "c0", Type: "capture", Debut: 1796226000, Fin: 1796226060, Fichier: "eth0-1.pcapng"},
	}}
	f := fauxReseau()
	f.LesOutils = o
	return f, o
}

func TestOutilsSortieDirecte(t *testing.T) {
	f, o := fauxAvecOutils()
	h := Nouveau(f, t.TempDir())
	w := poster(t, h, "/outils/ping", url.Values{"cible": {"192.0.2.1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/outils/suivi/p1" {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Location"))
	}
	contient(t, demander(t, h, "GET", "/outils/suivi/p1", nil, "").Body.String(),
		`<pre class="term" data-flux="/outils/flux/p1"`, `/outils/outils.js`, `action="/outils/arreter/p1"`)

	srv := serveurTechnicien(t, h)
	r, err := http.Get(srv.URL + "/outils/flux/p1")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.Header.Get("Content-Type") != "text/plain; charset=utf-8" || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("en-têtes %v", r.Header)
	}
	lu := bufio.NewReader(r.Body)
	// Chaque ligne arrive aussitôt, l'outil tournant encore.
	for _, l := range []string{"64 bytes from 192.0.2.1: icmp_seq=1", "64 bytes from 192.0.2.1: icmp_seq=2"} {
		envoye := make(chan struct{})
		go func() { o.lignes <- l; close(envoye) }()
		ligne, err := lu.ReadString('\n')
		if err != nil || strings.TrimSpace(ligne) != l {
			t.Fatalf("%q %v", ligne, err)
		}
		<-envoye
	}
	close(o.lignes)
	reste := make([]byte, 512)
	n, _ := lu.Read(reste)
	if !strings.Contains(string(reste[:n]), "perte 50 %") {
		t.Fatalf("fin %q", reste[:n])
	}
	if w := demander(t, h, "GET", "/outils/flux/inconnu", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
	// Arrêter.
	if w := poster(t, h, "/outils/arreter/p1", nil); w.Code != http.StatusSeeOther || len(o.arretes) != 1 {
		t.Fatalf("%d %v", w.Code, o.arretes)
	}
}

// TestDureesCaptureBornees : la page ne propose que des durées que l'agent
// accepte (outils.DureeMaxCapture au plus).
func TestDureesCaptureBornees(t *testing.T) {
	for _, d := range dureesCapture {
		if time.Duration(d)*time.Second > outils.DureeMaxCapture {
			t.Errorf("durée proposée %d s, %v au plus", d, outils.DureeMaxCapture)
		}
	}
	f, o := fauxAvecOutils()
	h := Nouveau(f, t.TempDir())
	if corps := demander(t, h, "GET", "/outils", nil, "").Body.String(); strings.Contains(corps, `<option value="3600"`) {
		t.Error("capture d'une heure proposée")
	}
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"3600"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("capture d'une heure : %d", w.Code)
	}
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"900"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("capture de 15 min : %d", w.Code)
	}
	if len(o.lances) != 1 {
		t.Fatalf("lancés : %v", o.lances)
	}
}

func TestCibleProposee(t *testing.T) {
	f, o := fauxAvecOutils()
	h := Nouveau(f, t.TempDir())
	corps := demander(t, h, "GET", "/outils", nil, "").Body.String()
	// Passerelle, voisin, hôtes du dernier scan ; réseaux du boîtier pour
	// le scan ; interfaces pour la capture.
	contient(t, corps, `<option value="192.0.2.1">`, `<option value="192.0.2.2">`, `<option value="192.0.2.50">`, `<option value="192.0.2.51">`,
		`<option value="192.0.2.0/24">`, `<option value="eth0">`, `<option value="eth1">`,
		`<option value="decouverte">`, `href="/fichiers/captures/eth0-1.pcapng"`)
	// Saisie libre vérifiée : rien de lancé si elle ne l'est pas.
	for _, c := range []url.Values{
		{"cible": {""}, "saisie": {"192.0.2.1; reboot"}},
		{"cible": {""}, "saisie": {"-oG /tmp/x"}},
		{"cible": {""}, "saisie": {""}},
	} {
		if w := poster(t, h, "/outils/ping", c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v : %d", c, w.Code)
		}
	}
	if w := poster(t, h, "/outils/scan", url.Values{"profil": {"decouverte"}, "cible": {""}, "saisie": {"192.0.2.0/33"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("scan : %d", w.Code)
	}
	if w := poster(t, h, "/outils/scan", url.Values{"profil": {"tout"}, "cible": {"192.0.2.0/24"}}); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("profil de scan inconnu : %d", w.Code)
	}
	if len(o.lances) != 0 {
		t.Fatalf("lancés : %v", o.lances)
	}
	// La saisie, vérifiée, l'emporte sur la liste.
	poster(t, h, "/outils/traceroute", url.Values{"cible": {"192.0.2.1"}, "saisie": {"sw1.example.test"}})
	poster(t, h, "/outils/scan", url.Values{"profil": {"ports-courants"}, "cible": {"192.0.2.0/24"}})
	// Capture : filtre libre vérifié par l'outil, proposé ensuite.
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"60"}, "filtre": {"port vingt-deux"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("filtre refusé : %d", w.Code)
	}
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth9"}, "duree": {"60"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("interface inconnue : %d", w.Code)
	}
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"7"}}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("durée hors liste : %d", w.Code)
	}
	if w := poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"60"}, "filtre": {"port 22"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("capture : %d", w.Code)
	}
	contient(t, demander(t, h, "GET", "/outils", nil, "").Body.String(), `<datalist id="filtres"><option value="port 22"></datalist>`)
	// DNS : résultat affiché tout de suite.
	w := poster(t, h, "/outils/dns", url.Values{"nom": {"sw1.example.test"}, "cible": {"192.0.2.1"}})
	if w.Code != http.StatusOK {
		t.Fatalf("dns : %d", w.Code)
	}
	contient(t, w.Body.String(), "sw1.example.test 192.0.2.2")
	attendu := []string{"traceroute sw1.example.test", "scan ports-courants 192.0.2.0/24", "capture eth0 port 22 1m0s", "dns sw1.example.test 192.0.2.1"}
	if strings.Join(o.lances, "|") != strings.Join(attendu, "|") {
		t.Fatalf("lancés %v", o.lances)
	}
}

func TestActionsJournalisees(t *testing.T) {
	f, _ := fauxAvecOutils()
	f.EtatWifi.Source = "local"
	f.Contenus = map[string]map[string][]byte{"captures": {"eth0-1.pcapng": []byte("x")}}
	f.EtatBoitier.Ports = []agentproto.Port{{ID: "console1", Adaptateur: true}}
	h := Nouveau(f, t.TempDir())
	// Profil et Wi‑Fi : journalisés par le service lui-même (local).
	poster(t, h, "/reseau/activer", url.Values{"nom": {"atelier"}})
	corps, typ := envoi(t, "notes.txt", []byte("x"))
	demander(t, h, "POST", "/fichiers/echange", corps, typ)
	demander(t, h, "GET", "/fichiers/captures/eth0-1.pcapng", nil, "")
	poster(t, h, "/outils/capture", url.Values{"interface": {"eth0"}, "duree": {"60"}})
	poster(t, h, "/outils/scan", url.Values{"profil": {"decouverte"}, "cible": {"192.0.2.0/24"}})
	poster(t, h, "/outils/ping", url.Values{"cible": {"192.0.2.1"}})
	poster(t, h, "/outils/traceroute", url.Values{"cible": {"192.0.2.1"}})
	poster(t, h, "/outils/dns", url.Values{"nom": {"sw1.example.test"}})
	poster(t, h, "/outils/arreter/p1", nil)
	attendu := []string{
		"alice profil.activer atelier",
		"alice fichier.depot notes.txt",
		"alice fichier.telecharger captures/eth0-1.pcapng",
		"alice outils.capture eth0 60s",
		"alice outils.scan decouverte 192.0.2.0/24",
		"alice outils.ping 192.0.2.1",
		"alice outils.traceroute 192.0.2.1",
		"alice outils.dns sw1.example.test",
		"alice outils.arreter p1",
	}
	if got := f.Journaux(); strings.Join(got, "\n") != strings.Join(attendu, "\n") {
		t.Fatalf("journal\n%s\nattendu\n%s", strings.Join(got, "\n"), strings.Join(attendu, "\n"))
	}
}
