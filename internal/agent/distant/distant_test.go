package distant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/outils"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fauxOutils joue les outils du boîtier : chaque outil lancé rend un
// identifiant local dont le test pousse les lignes puis le résultat.
type fauxOutils struct {
	mu       sync.Mutex
	appels   []string
	taches   map[string]*fausseTache
	arrets   []string
	capture  outils.Capture
	resoudre outils.Resultat
}

type fausseTache struct {
	lignes chan string
	r      outils.Resultat
	mu     sync.Mutex
}

func nouveauxFauxOutils() *fauxOutils { return &fauxOutils{taches: map[string]*fausseTache{}} }

func (f *fauxOutils) lancer(appel, typ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appels = append(f.appels, appel)
	id := typ + "-local"
	f.taches[id] = &fausseTache{lignes: make(chan string, 1000), r: outils.Resultat{ID: id, Type: typ, Debut: 100}}
	return id, nil
}

func (f *fauxOutils) tache(id string) *fausseTache {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.taches[id]
}

func (f *fauxOutils) Capturer(_ context.Context, c outils.Capture) (string, error) {
	f.mu.Lock()
	f.capture = c
	f.mu.Unlock()
	return f.lancer("capture "+c.Interface, "capture")
}

func (f *fauxOutils) Scanner(_ context.Context, s outils.Scan) (string, error) {
	return f.lancer("scan "+s.Profil+" "+s.Cible, "scan")
}

func (f *fauxOutils) Ping(_ context.Context, cible string, n int) (string, error) {
	return f.lancer("ping "+cible+" "+strconv.Itoa(n), "ping")
}

func (f *fauxOutils) Traceroute(_ context.Context, cible string) (string, error) {
	return f.lancer("traceroute "+cible, "traceroute")
}

func (f *fauxOutils) Resoudre(_ context.Context, nom, serveur string) (outils.Resultat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appels = append(f.appels, "dns "+nom+" "+serveur)
	return f.resoudre, nil
}

func (f *fauxOutils) Suivre(id string) (<-chan string, func() outils.Resultat, error) {
	t := f.tache(id)
	if t == nil {
		return nil, nil, outils.ErrInconnu
	}
	return t.lignes, func() outils.Resultat { t.mu.Lock(); defer t.mu.Unlock(); return t.r }, nil
}

func (f *fauxOutils) Arreter(id string) error {
	f.mu.Lock()
	f.arrets = append(f.arrets, id)
	f.mu.Unlock()
	return nil
}

func (f *fauxOutils) Liste() []outils.Resultat { return nil }

func (f *fauxOutils) lesAppels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.appels...)
}

func (f *fauxOutils) lesArrets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.arrets...)
}

// finir clôt la tâche id avec modifier appliqué au résultat.
func (f *fauxOutils) finir(t *testing.T, id string, modifier func(*outils.Resultat)) {
	t.Helper()
	ft := f.attendreTache(t, id)
	ft.mu.Lock()
	ft.r.Fin = 200
	if modifier != nil {
		modifier(&ft.r)
	}
	ft.mu.Unlock()
	close(ft.lignes)
}

func (f *fauxOutils) attendreTache(t *testing.T, id string) *fausseTache {
	t.Helper()
	limite := time.Now().Add(2 * time.Second)
	for time.Now().Before(limite) {
		if ft := f.tache(id); ft != nil {
			return ft
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("outil %s jamais lancé", id)
	return nil
}

// fauxHub reçoit les messages du boîtier.
type fauxHub struct {
	recus chan agentproto.Message
}

func (h *fauxHub) envoyer(m agentproto.Message) error {
	h.recus <- m
	return nil
}

// attendre rend le prochain message de type typ, en sautant les autres.
func (h *fauxHub) attendre(t *testing.T, typ string) agentproto.Message {
	t.Helper()
	for {
		select {
		case m := <-h.recus:
			if m.Type == typ {
				return m
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("aucun %s reçu", typ)
		}
	}
}

func (h *fauxHub) fin(t *testing.T) agentproto.OutilFin {
	t.Helper()
	var f agentproto.OutilFin
	if err := h.attendre(t, agentproto.TOutilFin).Lire(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

func nouveauDistant(t *testing.T, o outils.Outils, url string) (*distant, *fauxHub) {
	t.Helper()
	h := &fauxHub{recus: make(chan agentproto.Message, 10000)}
	d := nouveau(o, h.envoyer, "jeton-boitier", nil, func() string { return url }, t.TempDir(), nil)
	d.repliMin, d.repliMax = time.Millisecond, 5*time.Millisecond
	return d, h
}

func message(t *testing.T, typ string, v any) agentproto.Message {
	t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func lancer(t *testing.T, d *distant, l agentproto.OutilLancer) {
	t.Helper()
	if err := d.lancer(message(t, agentproto.TOutilLancer, l)); err != nil {
		t.Fatal(err)
	}
}

func TestOutilDistant(t *testing.T) {
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, "")
	lancer(t, d, agentproto.OutilLancer{ID: "o-0123456789abcdef", Type: agentproto.OutilPing,
		Params: map[string]string{"cible": "192.0.2.1", "nombre": "4"}, UtilisateurID: 7})
	ft := o.attendreTache(t, "ping-local")
	ft.lignes <- "PING 192.0.2.1"
	var l agentproto.OutilLigne
	if err := h.attendre(t, agentproto.TOutilLigne).Lire(&l); err != nil {
		t.Fatal(err)
	}
	if l.ID != "o-0123456789abcdef" || l.Ligne != "PING 192.0.2.1" {
		t.Fatalf("ligne %+v", l)
	}
	if a := o.lesAppels(); len(a) != 1 || a[0] != "ping 192.0.2.1 4" {
		t.Fatalf("appels %v", a)
	}
	o.finir(t, "ping-local", func(r *outils.Resultat) {
		for i := 0; i < 300; i++ {
			r.Lignes = append(r.Lignes, "ligne "+strconv.Itoa(i))
		}
	})
	f := h.fin(t)
	if f.ID != "o-0123456789abcdef" || f.Erreur != "" || f.Capture || f.Resultat == nil {
		t.Fatalf("fin %+v", f)
	}
	r := f.Resultat
	if r.Type != "ping" || r.Debut != 100 || r.Fin != 200 || len(r.Lignes) != 200 || r.Lignes[0] != "ligne 100" || r.Lignes[199] != "ligne 299" {
		t.Fatalf("résultat %+v", r)
	}
}

func TestOutilDistantScan(t *testing.T) {
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, "")
	lancer(t, d, agentproto.OutilLancer{ID: "o-1", Type: agentproto.OutilScan,
		Params: map[string]string{"profil": "decouverte", "cible": "192.0.2.0/24"}})
	o.finir(t, "scan-local", func(r *outils.Resultat) {
		r.Hotes = []outils.Hote{{IP: "192.0.2.2", MAC: "00:11:22:33:44:55", Fabricant: "Cisco", Nom: "sw1", Ports: []int{22, 443}, Banniere: "SSH-2.0"}}
	})
	f := h.fin(t)
	if f.Resultat == nil || len(f.Resultat.Hotes) != 1 {
		t.Fatalf("fin %+v", f)
	}
	if x := f.Resultat.Hotes[0]; x.IP != "192.0.2.2" || x.MAC != "00:11:22:33:44:55" || x.Fabricant != "Cisco" || x.Nom != "sw1" || len(x.Ports) != 2 || x.Banniere != "SSH-2.0" {
		t.Fatalf("hôte %+v", x)
	}
	if a := o.lesAppels(); a[0] != "scan decouverte 192.0.2.0/24" {
		t.Fatalf("appels %v", a)
	}
}

func TestOutilDistantDNS(t *testing.T) {
	o := nouveauxFauxOutils()
	o.resoudre = outils.Resultat{ID: "dns-1", Type: "dns", Debut: 5, Fin: 6, Lignes: []string{"192.0.2.9"}}
	d, h := nouveauDistant(t, o, "")
	lancer(t, d, agentproto.OutilLancer{ID: "o-2", Type: agentproto.OutilDNS, Params: map[string]string{"nom": "sw1.example", "serveur": "192.0.2.53"}})
	f := h.fin(t)
	if f.Resultat == nil || f.Resultat.Type != "dns" || len(f.Resultat.Lignes) != 1 || f.Resultat.Lignes[0] != "192.0.2.9" {
		t.Fatalf("fin %+v", f)
	}
	if a := o.lesAppels(); a[0] != "dns sw1.example 192.0.2.53" {
		t.Fatalf("appels %v", a)
	}
}

// Les lignes arrivées en rafale sont regroupées : 50 messages par seconde
// au plus, rien de perdu.
func TestLignesRegroupees(t *testing.T) {
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, "")
	d.periodeLignes = 100 * time.Millisecond
	lancer(t, d, agentproto.OutilLancer{ID: "o-3", Type: agentproto.OutilTraceroute, Params: map[string]string{"cible": "192.0.2.1"}})
	ft := o.attendreTache(t, "traceroute-local")
	for i := 0; i < 500; i++ {
		ft.lignes <- "saut " + strconv.Itoa(i)
	}
	o.finir(t, "traceroute-local", nil)
	var lignes []string
	messages := 0
	for {
		m := <-h.recus
		if m.Type == agentproto.TOutilFin {
			break
		}
		var l agentproto.OutilLigne
		if err := m.Lire(&l); err != nil {
			t.Fatal(err)
		}
		messages++
		lignes = append(lignes, strings.Split(l.Ligne, "\n")...)
	}
	if len(lignes) != 500 || lignes[0] != "saut 0" || lignes[499] != "saut 499" {
		t.Fatalf("%d lignes : %v…", len(lignes), lignes[:min(3, len(lignes))])
	}
	if messages > 5 {
		t.Fatalf("%d messages pour une rafale", messages)
	}
}

func TestDemandeRefusee(t *testing.T) {
	for _, c := range []agentproto.OutilLancer{
		{ID: "o-4", Type: agentproto.OutilPing, Params: map[string]string{"cible": "-f", "nombre": "4"}},
		{ID: "o-4", Type: agentproto.OutilPing, Params: map[string]string{"cible": "192.0.2.1", "nombre": "quatre"}},
		{ID: "o-4", Type: agentproto.OutilTraceroute, Params: map[string]string{"cible": "--help"}},
		{ID: "o-4", Type: agentproto.OutilScan, Params: map[string]string{"profil": "decouverte", "cible": "-iL/etc/shadow"}},
		{ID: "o-4", Type: agentproto.OutilCapture, Params: map[string]string{"interface": "eth0", "duree": "x", "taille_max": "1"}},
		{ID: "o-4", Type: "shell", Params: map[string]string{}},
	} {
		o := nouveauxFauxOutils()
		d, h := nouveauDistant(t, o, "")
		lancer(t, d, c)
		f := h.fin(t)
		if f.ID != "o-4" || f.Erreur == "" || f.Resultat != nil {
			t.Errorf("%s %v : fin %+v", c.Type, c.Params, f)
		}
		if a := o.lesAppels(); len(a) != 0 {
			t.Errorf("%s %v : lancé %v", c.Type, c.Params, a)
		}
	}
}

// Une cible refusée sur le boîtier l'est aussi depuis le hub, pour la même
// raison.
func TestValidationIdentique(t *testing.T) {
	dossier := t.TempDir()
	o := outils.Nouveau(dossier, execInterdit{t})
	ctx := context.Background()
	cas := []struct {
		l     agentproto.OutilLancer
		local func() error
	}{
		{agentproto.OutilLancer{Type: agentproto.OutilPing, Params: map[string]string{"cible": "a b", "nombre": "4"}},
			func() error { _, err := o.Ping(ctx, "a b", 4); return err }},
		{agentproto.OutilLancer{Type: agentproto.OutilPing, Params: map[string]string{"cible": "192.0.2.1", "nombre": "21"}},
			func() error { _, err := o.Ping(ctx, "192.0.2.1", 21); return err }},
		{agentproto.OutilLancer{Type: agentproto.OutilTraceroute, Params: map[string]string{"cible": "x;reboot"}},
			func() error { _, err := o.Traceroute(ctx, "x;reboot"); return err }},
		{agentproto.OutilLancer{Type: agentproto.OutilDNS, Params: map[string]string{"nom": "$(id)"}},
			func() error { _, err := o.Resoudre(ctx, "$(id)", ""); return err }},
		{agentproto.OutilLancer{Type: agentproto.OutilScan, Params: map[string]string{"profil": "decouverte", "cible": "10.0.0.0/8"}},
			func() error {
				_, err := o.Scanner(ctx, outils.Scan{Profil: "decouverte", Cible: "10.0.0.0/8"})
				return err
			}},
		{agentproto.OutilLancer{Type: agentproto.OutilScan, Params: map[string]string{"profil": "tout", "cible": "192.0.2.1"}},
			func() error { _, err := o.Scanner(ctx, outils.Scan{Profil: "tout", Cible: "192.0.2.1"}); return err }},
		{agentproto.OutilLancer{Type: agentproto.OutilCapture, Params: map[string]string{"interface": "lo", "duree": "30", "taille_max": "209715200"}},
			func() error {
				_, err := o.Capturer(ctx, outils.Capture{Interface: "lo", Duree: 30 * time.Second, TailleMax: 209715200})
				return err
			}},
	}
	for i, c := range cas {
		attendue := c.local()
		if attendue == nil {
			t.Fatalf("cas %d accepté en local", i)
		}
		h := &fauxHub{recus: make(chan agentproto.Message, 10)}
		d := nouveau(o, h.envoyer, "j", nil, func() string { return "" }, dossier, nil)
		c.l.ID = "o-" + strconv.Itoa(i+1)
		lancer(t, d, c.l)
		if f := h.fin(t); f.Erreur != attendue.Error() || f.Resultat != nil {
			t.Errorf("cas %d : fin %+v, attendu %q", i, f, attendue)
		}
	}
}

// execInterdit échoue le test si une commande est lancée.
type execInterdit struct{ t *testing.T }

func (e execInterdit) Lancer(_ context.Context, nom string, args ...string) ([]byte, error) {
	e.t.Errorf("commande lancée : %s %v", nom, args)
	return nil, errors.New("interdit")
}

func TestArretDistant(t *testing.T) {
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, "")
	lancer(t, d, agentproto.OutilLancer{ID: "o-5", Type: agentproto.OutilPing, Params: map[string]string{"cible": "192.0.2.1", "nombre": "5"}})
	o.attendreTache(t, "ping-local")
	if err := d.arreter(message(t, agentproto.TOutilArreter, agentproto.OutilArreter{ID: "o-inconnu"})); err != nil {
		t.Fatal(err)
	}
	if err := d.arreter(message(t, agentproto.TOutilArreter, agentproto.OutilArreter{ID: "o-5"})); err != nil {
		t.Fatal(err)
	}
	limite := time.Now().Add(2 * time.Second)
	for len(o.lesArrets()) == 0 && time.Now().Before(limite) {
		time.Sleep(time.Millisecond)
	}
	if a := o.lesArrets(); len(a) != 1 || a[0] != "ping-local" {
		t.Fatalf("arrêts %v", a)
	}
	o.finir(t, "ping-local", func(r *outils.Resultat) { r.Erreur = "interrompu" })
	if f := h.fin(t); f.Resultat == nil || f.Resultat.Erreur != "interrompu" {
		t.Fatalf("fin %+v", f)
	}
	// Fini : un nouvel arrêt est ignoré.
	if err := d.arreter(message(t, agentproto.TOutilArreter, agentproto.OutilArreter{ID: "o-5"})); err != nil {
		t.Fatal(err)
	}
	if a := o.lesArrets(); len(a) != 1 {
		t.Fatalf("arrêts %v", a)
	}
}

// fauxDepot sert POST /agent/v1/captures et rend les codes prévus, l'un
// après l'autre (le dernier ensuite).
type fauxDepot struct {
	mu      sync.Mutex
	codes   []int
	appels  int
	corps   []byte
	entete  http.Header
	requete string
}

func (f *fauxDepot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.corps, _ = io.ReadAll(r.Body)
	f.entete = r.Header.Clone()
	f.requete = r.Method + " " + r.URL.RequestURI()
	code := f.codes[min(f.appels, len(f.codes)-1)]
	f.appels++
	w.WriteHeader(code)
}

func (f *fauxDepot) nombre() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.appels
}

// capturer lance une capture distante finie sur un fichier pcapng écrit
// dans le dossier d'état.
func capturer(t *testing.T, d *distant, o *fauxOutils, contenu string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(d.dossier, outils.DossierCaptures), 0o750); err != nil {
		t.Fatal(err)
	}
	chemin := filepath.Join(d.dossier, outils.DossierCaptures, "20261203-100000-eth0.pcapng")
	if err := os.WriteFile(chemin, []byte(contenu), 0o640); err != nil {
		t.Fatal(err)
	}
	lancer(t, d, agentproto.OutilLancer{ID: "o-c", Type: agentproto.OutilCapture,
		Params: map[string]string{"interface": "eth0", "duree": "60", "taille_max": "209715200", "filtre": "port 53"}})
	o.finir(t, "capture-local", func(r *outils.Resultat) { r.Fichier = "20261203-100000-eth0.pcapng" })
	return chemin
}

func TestCaptureTeleversee(t *testing.T) {
	depot := &fauxDepot{codes: []int{http.StatusServiceUnavailable, http.StatusCreated}}
	srv := httptest.NewServer(depot)
	defer srv.Close()
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, strings.Replace(srv.URL, "http", "ws", 1)+"/agent/v1")
	chemin := capturer(t, d, o, "pcapng factice")
	f := h.fin(t)
	if !f.Capture || f.Resultat == nil || f.Resultat.Type != "capture" || f.Erreur != "" {
		t.Fatalf("fin %+v", f)
	}
	if c := o.capture; c.Interface != "eth0" || c.Duree != time.Minute || c.TailleMax != 209715200 || c.Filtre != "port 53" {
		t.Fatalf("capture %+v", c)
	}
	depot.mu.Lock()
	defer depot.mu.Unlock()
	somme := sha256.Sum256([]byte("pcapng factice"))
	if depot.appels != 2 || string(depot.corps) != "pcapng factice" || depot.requete != "POST /agent/v1/captures?outil=o-c" ||
		depot.entete.Get(agentproto.EnteteSHA256) != hex.EncodeToString(somme[:]) ||
		depot.entete.Get("Authorization") != "Bearer jeton-boitier" {
		t.Fatalf("dépôt %d %q %q %v", depot.appels, depot.corps, depot.requete, depot.entete)
	}
	// Déposée : la copie locale est marquée, jamais supprimée.
	if _, err := os.Stat(chemin); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copie locale encore là : %v", err)
	}
	if _, err := os.Stat(chemin + ".envoye"); err != nil {
		t.Fatal(err)
	}
}

// 409 : une autre capture est déjà gardée pour cet outil, inutile de
// recommencer ; la copie locale reste.
func TestCaptureConflit(t *testing.T) {
	for _, code := range []int{http.StatusConflict, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusBadRequest, http.StatusUnauthorized} {
		depot := &fauxDepot{codes: []int{code, http.StatusCreated}}
		srv := httptest.NewServer(depot)
		o := nouveauxFauxOutils()
		d, h := nouveauDistant(t, o, srv.URL+"/agent/v1")
		chemin := capturer(t, d, o, "pcapng")
		f := h.fin(t)
		srv.Close()
		if f.Capture || f.Resultat == nil {
			t.Errorf("%d : fin %+v", code, f)
		}
		if n := depot.nombre(); n != 1 {
			t.Errorf("%d : %d dépôts", code, n)
		}
		if _, err := os.Stat(chemin); err != nil {
			t.Errorf("%d : %v", code, err)
		}
	}
}

func TestCaptureRevoque(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { agentproto.RefuserRevoque(w) }))
	defer srv.Close()
	o := nouveauxFauxOutils()
	d, h := nouveauDistant(t, o, srv.URL+"/agent/v1")
	var revoque atomic.Bool
	d.revoque = func() { revoque.Store(true) }
	capturer(t, d, o, "pcapng")
	if f := h.fin(t); f.Capture {
		t.Fatalf("fin %+v", f)
	}
	if !revoque.Load() {
		t.Fatal("révocation non signalée")
	}
}

// Hub injoignable puis revenu : le dépôt reprend, outil.fin attend que le
// lien soit rouvert.
func TestCaptureHorsLigne(t *testing.T) {
	depot := &fauxDepot{codes: []int{http.StatusCreated}}
	srv := httptest.NewServer(depot)
	defer srv.Close()
	var url atomic.Value
	url.Store("")
	var enLigne atomic.Bool
	o := nouveauxFauxOutils()
	recus := make(chan agentproto.Message, 100)
	d := nouveau(o, func(m agentproto.Message) error {
		if !enLigne.Load() {
			return agentclient.ErrHorsLigne
		}
		recus <- m
		return nil
	}, "j", nil, func() string { return url.Load().(string) }, t.TempDir(), nil)
	d.repliMin, d.repliMax = time.Millisecond, 5*time.Millisecond
	capturer(t, d, o, "pcapng")
	time.Sleep(50 * time.Millisecond)
	url.Store(srv.URL + "/agent/v1")
	for depot.nombre() == 0 {
		time.Sleep(time.Millisecond)
	}
	enLigne.Store(true)
	h := &fauxHub{recus: recus}
	if f := h.fin(t); !f.Capture {
		t.Fatalf("fin %+v", f)
	}
}

func TestBrancher(t *testing.T) {
	c := &agentclient.Client{Jeton: "j", CheminEtat: filepath.Join(t.TempDir(), "agent.json")}
	Brancher(c, nouveauxFauxOutils(), nil, func() string { return "" })
	if c.Gestionnaires[agentproto.TOutilLancer] == nil || c.Gestionnaires[agentproto.TOutilArreter] == nil {
		t.Fatalf("gestionnaires %v", c.Gestionnaires)
	}
	c = &agentclient.Client{Gestionnaires: map[string]func(agentproto.Message) error{"autre": func(agentproto.Message) error { return nil }}}
	Brancher(c, nouveauxFauxOutils(), nil, func() string { return "" })
	if c.Gestionnaires["autre"] == nil || c.Gestionnaires[agentproto.TOutilLancer] == nil {
		t.Fatalf("gestionnaires %v", c.Gestionnaires)
	}
}
