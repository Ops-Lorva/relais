package integration

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agent/web"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/clesssh"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/techniciens"
)

// --- Fake NetworkManager ---

// nmFaux plays NetworkManager: relais-* connections set, activated,
// deactivated; a single active connection per interface; an interface
// without a carrier refuses activation, like nmcli connection up.
type nmFaux struct {
	mu        sync.Mutex
	connexion map[string]*nm.Spec
	active    map[string]bool
	porteuse  map[string]bool
}

var _ nm.NM = (*nmFaux)(nil)

func nouveauNMFaux() *nmFaux {
	return &nmFaux{connexion: map[string]*nm.Spec{}, active: map[string]bool{},
		porteuse: map[string]bool{"eth0": true, "eth1": false}}
}

func (f *nmFaux) Connexions(context.Context) ([]nm.Connexion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nm.Connexion
	for nom, s := range f.connexion {
		l = append(l, nm.Connexion{Nom: nom, Type: s.Type, Interface: s.Interface, Active: f.active[nom]})
	}
	slices.SortFunc(l, func(a, b nm.Connexion) int { return strings.Compare(a.Nom, b.Nom) })
	return l, nil
}

func (f *nmFaux) Poser(_ context.Context, s nm.Spec) error {
	if !strings.HasPrefix(s.Nom, nm.Prefixe) {
		return nm.ErrHorsPrefixe
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connexion[s.Nom] = &s
	return nil
}

func (f *nmFaux) Activer(_ context.Context, nom string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.connexion[nom]
	if !ok {
		return fmt.Errorf("connexion %s inconnue", nom)
	}
	physique, _, _ := strings.Cut(s.Interface, ".")
	if !f.porteuse[physique] {
		return fmt.Errorf("%s : pas de porteuse", s.Interface)
	}
	for autre, a := range f.connexion {
		if a.Interface == s.Interface {
			f.active[autre] = false
		}
	}
	f.active[nom] = true
	return nil
}

func (f *nmFaux) Desactiver(_ context.Context, nom string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active[nom] = false
	return nil
}

func (f *nmFaux) Automatique(_ context.Context, nom string, auto bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.connexion[nom]; ok {
		s.Auto = auto
	}
	return nil
}

func (f *nmFaux) Liens(context.Context) ([]nm.Lien, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []nm.Lien
	for _, i := range []string{"eth0", "eth1"} {
		l = append(l, nm.Lien{Interface: i, Type: "ethernet", Porteuse: f.porteuse[i]})
	}
	return l, nil
}

func (f *nmFaux) Joindre(context.Context, string, string) (bool, error) { return true, nil }

func (f *nmFaux) Clients(context.Context, string) (int, error) { return 0, nil }
func (f *nmFaux) EteindreRadio(context.Context) error          { return nil }

// No connection outside relais-* on this box.
func (f *nmFaux) Etrangeres(context.Context) ([]nm.Connexion, error) { return nil, nil }

func (f *nmFaux) Reprendre(context.Context, string) error {
	return errors.New("aucune connexion étrangère")
}

// actives returns the active connections, sorted.
func (f *nmFaux) actives() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var l []string
	for nom, a := range f.active {
		if a {
			l = append(l, nom)
		}
	}
	slices.Sort(l)
	return l
}

// --- Milestone 3 box ---

// boitierJ3 assembles the box's components like relais-agent
// (cmd/relais-agent/service.go): profiles on a fake NetworkManager, SSH
// keys, technicians, event queue, local service, local web page, local
// console sessions; unpaired, it waits for agent.json and goes back to
// waiting on revocation.
type boitierJ3 struct {
	*agentTest // console1 port played by a pseudo-terminal
	nm         *nmFaux
	profils    *agent.Profils
	cles       *agent.Cles
	file       *agent.Spool
	svc        local.Service
	web        *httptest.Server
	racine     string

	mu              sync.Mutex
	fournisseur     *agent.Fournisseur
	client          *agentclient.Client
	enregistrements *agent.Enregistrements
	etat            agentclient.EtatLocal
	revocations     int
}

func lancerBoitierJ3(t *testing.T) *boitierJ3 {
	t.Helper()
	maitre, esclave := ouvrirPTY(t)
	b := &boitierJ3{nm: nouveauNMFaux(), racine: t.TempDir()}
	b.agentTest = &agentTest{Dossier: t.TempDir(), maitre: maitre, reglages: make(chan agentproto.Reglages, 8)}
	go b.equipement()
	if err := os.MkdirAll(filepath.Join(b.racine, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(esclave, filepath.Join(b.racine, "dev/ttyUSB0")); err != nil {
		t.Fatal(err)
	}
	dossier := b.Dossier
	var err error
	if b.file, err = agent.OuvrirSpool(dossier); err != nil {
		t.Fatal(err)
	}
	if b.cles, err = agent.ChargerCles(dossier); err != nil {
		t.Fatal(err)
	}
	b.profils = agent.NouveauxProfils(dossier, b.nm, b.envoyerOuGarder)
	b.fournisseur = b.nouveauFournisseur(&agentclient.EtatLocal{}, "")
	b.svc = local.Nouveau(local.Composants{
		Dossier: dossier,
		Echange: t.TempDir(),
		Etat:    func() agentproto.Etat { return b.fournisseurCourant().Etat() },
		Hub:     b.etatHub,
		Appairer: func(ctx context.Context, urlHub, code string) error {
			return appairerJ3(ctx, dossier, urlHub, code)
		},
		Reglages: func() agentproto.Reglages {
			r, _ := agent.LireReglages(dossier)
			return r
		},
		Profils:     b.profils,
		Fournisseur: b.fournisseurCourant,
		Envoyer:     b.envoyerOuGarder,
	})
	b.web = httptest.NewServer(web.Nouveau(b.svc, dossier))
	t.Cleanup(b.web.Close)

	ctx, annuler := context.WithCancel(context.Background())
	var fin sync.WaitGroup
	fin.Add(2)
	go func() { defer fin.Done(); b.profils.Demarrer(ctx) }()
	go func() { defer fin.Done(); b.servir(t, ctx) }()
	t.Cleanup(func() {
		annuler()
		arrete := make(chan struct{})
		go func() { fin.Wait(); close(arrete) }()
		select {
		case <-arrete:
		case <-time.After(echeance(t)):
			t.Error("le boîtier ne s'arrête pas")
		}
	})
	return b
}

// appairerJ3 follows "relais-agent appairer": new WireGuard key, pairing,
// agent.json written (port IDs kept).
func appairerJ3(ctx context.Context, dossier, urlHub, code string) error {
	chemin := filepath.Join(dossier, "agent.json")
	ancien, _, err := agentclient.LireEtat(chemin)
	if err != nil {
		return err
	}
	privee, publique, err := agentclient.NouvelleCleWG()
	if err != nil {
		return err
	}
	rep, err := agentclient.Appairer(ctx, urlHub, true, agentproto.DemandeAppairage{
		Code: code, NomHote: "relais-08", CleWGPublique: publique, VersionAgent: "test", Arch: "amd64",
	})
	if err != nil {
		return err
	}
	return agentclient.EcrireEtat(chemin, agentclient.EtatDepuisAppairage(rep, privee, ancien.Ports))
}

// servir is relais-agent's loop: unpaired, reread agent.json; paired,
// hold the connection; revoked, go back to waiting.
func (b *boitierJ3) servir(t *testing.T, ctx context.Context) {
	chemin := filepath.Join(b.Dossier, "agent.json")
	for ctx.Err() == nil {
		e, ok, err := agentclient.LireEtat(chemin)
		if err != nil {
			t.Errorf("agent.json : %v", err)
			return
		}
		if !ok {
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
			}
			continue
		}
		err = b.connecter(t, ctx, e)
		if ctx.Err() != nil {
			return
		}
		if !errors.Is(err, agentclient.ErrRevoque) {
			t.Errorf("Executer rend %v", err)
			return
		}
		b.mu.Lock()
		b.revocations++
		b.mu.Unlock()
	}
}

// connecter holds the connection to the hub of paired box e.
func (b *boitierJ3) connecter(t *testing.T, ctx context.Context, e agentclient.EtatLocal) error {
	ctx, fin := context.WithCancel(ctx)
	defer fin()
	dossier := b.Dossier
	techs, err := agent.ChargerTechniciens(dossier)
	if err != nil {
		return err
	}
	enregistrements, err := agent.OuvrirEnregistrements(dossier, nil, func() string { return e.URLAgent }, e.Jeton)
	if err != nil {
		return err
	}
	f := b.nouveauFournisseur(&e, dossier)
	changements := make(chan struct{}, 1)
	surveille := make(chan struct{})
	go func() { defer close(surveille); f.Surveiller(ctx, changements) }()
	// The probe stops before connecter returns: nothing writes into the
	// folder any more after the box stops.
	defer func() { fin(); <-surveille }()
	c := &agentclient.Client{
		URLAgent:    e.URLAgent,
		Jeton:       e.Jeton,
		CheminEtat:  filepath.Join(dossier, "agent.json"),
		Bonjour:     func() agentproto.Bonjour { return f.Bonjour("relais-08") },
		Etat:        f.Etat,
		Changements: changements,
		Fournisseur: f,
		SurReglages: func(r agentproto.Reglages) error { return agent.StockerReglages(dossier, r) },
		SurConnecte: func(envoyer func(agentproto.Message) error) {
			b.profils.SurConnecte()
			b.file.Vider(envoyer)
		},
		Retour: time.Second,
		Log:    log.New(journalTest{t}, "agent: ", 0),
	}
	c.Gestionnaires = map[string]func(agentproto.Message) error{
		agentproto.TTechniciens:     func(m agentproto.Message) error { return techs.Gerer(m, c.Envoyer) },
		agentproto.TProfils:         b.profils.Gerer,
		agentproto.TProfilActiver:   b.profils.Gerer,
		agentproto.TProfilConfirmer: b.profils.Gerer,
		agentproto.TClesSSH:         func(m agentproto.Message) error { return b.cles.Gerer(m, c.Envoyer) },
	}
	b.mu.Lock()
	b.fournisseur, b.client, b.enregistrements, b.etat = f, c, enregistrements, e
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.client, b.enregistrements, b.etat = nil, nil, agentclient.EtatLocal{}
		b.mu.Unlock()
	}()
	return c.Executer(ctx)
}

func (b *boitierJ3) nouveauFournisseur(e *agentclient.EtatLocal, dossierEtat string) *agent.Fournisseur {
	return agent.NouveauFournisseur(agent.Config{
		Racine: b.racine, DossierEtat: dossierEtat, Vitesse: 9600, EtatProfil: b.profils.Etat,
	}, e)
}

func (b *boitierJ3) fournisseurCourant() *agent.Fournisseur {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fournisseur
}

func (b *boitierJ3) etatHub() local.EtatHub {
	b.mu.Lock()
	c, e := b.client, b.etat
	b.mu.Unlock()
	if c == nil {
		_, provisionne, _ := agentclient.LireEtat(filepath.Join(b.Dossier, "agent.json"))
		return local.EtatHub{Provisionne: provisionne}
	}
	return local.EtatHub{Provisionne: true, EnLigne: c.EnLigne(), Nom: e.Nom, BoitierID: e.BoitierID}
}

func (b *boitierJ3) envoyerOuGarder(m agentproto.Message) error {
	b.mu.Lock()
	c := b.client
	b.mu.Unlock()
	if c != nil && c.Envoyer(m) == nil {
		return nil
	}
	return b.file.Ajouter(m)
}

// deposerSessions drops the finished local sessions, like
// Enregistrements.Surveiller at connection then every 5 min.
func (b *boitierJ3) deposerSessions() error {
	b.mu.Lock()
	e := b.enregistrements
	b.mu.Unlock()
	if e == nil {
		return agentclient.ErrHorsLigne
	}
	return e.Deposer(context.Background())
}

func (b *boitierJ3) revoque() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revocations
}

// --- Browser of the local web page ---

// navigateurBoitier is a phone on the management Wi‑Fi: cookies, without
// following redirects.
type navigateurBoitier struct {
	t      *testing.T
	base   string
	client *http.Client
}

func nouveauNavigateurBoitier(t *testing.T, base string) *navigateurBoitier {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &navigateurBoitier{t: t, base: base, client: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (n *navigateurBoitier) faire(methode, chemin string, f url.Values) reponse {
	n.t.Helper()
	req, err := http.NewRequest(methode, n.base+chemin, strings.NewReader(f.Encode()))
	if err != nil {
		n.t.Fatal(err)
	}
	req.Header.Set("Accept-Language", "fr")
	if f != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", n.base)
	}
	resp, err := n.client.Do(req)
	if err != nil {
		n.t.Fatal(err)
	}
	defer resp.Body.Close()
	corps, err := io.ReadAll(resp.Body)
	if err != nil {
		n.t.Fatal(err)
	}
	return reponse{Code: resp.StatusCode, Corps: string(corps), Location: resp.Header.Get("Location")}
}

// --- Utilities ---

// cleSSHTest returns an ed25519 public key in authorized_keys format.
func cleSSHTest(t *testing.T, commentaire string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var b []byte
	for _, champ := range [][]byte{[]byte("ssh-ed25519"), pub} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(champ)))
		b = append(b, champ...)
	}
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(b) + " " + commentaire
}

// formulaireProfil returns the form of a single-interface profile with
// static addressing, with its gateway if gw is not empty.
func formulaireProfil(nom, iface, adresse, gw string) url.Values {
	f := url.Values{"nom": {nom}, "if_0_nom": {iface}, "if_0_mode": {"fixe"}, "if_0_adr": {adresse}}
	if gw != "" {
		f.Set("gw", gw)
		f.Set("gw_if", iface)
	}
	return f
}

// TestBoutEnBoutBoitier: milestone 3 end to end, on a complete hub and a
// box assembled like relais-agent (fake NetworkManager). Pairing from the
// local service; profiles written on the hub, received and set; profile
// activated remotely and confirmed by the reconnection; profile without a
// link activated on the box → rollback to the previous one and event; a
// technician's SSH key returned by cles-ssh; technician login on the
// local web page (milestone 2 credential and PIN), local console recorded
// and reported to the hub; revocation → unprovisioned → re-pairing.
func TestBoutEnBoutBoitier(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, arreter := context.WithCancel(context.Background())
	t.Cleanup(arreter)
	techniciens.Demarrer(ctx, h.D)
	profils.Demarrer(ctx, h.D)
	clesssh.Demarrer(ctx, h.D)
	retours := make(chan evenements.Evenement, 16)
	h.D.Evenements.Abonner(func(e evenements.Evenement) {
		if e.Type != evenements.BoitierProfilRetour {
			return
		}
		// Without a reader (test already failed), the subscriber does not stay
		// blocked.
		select {
		case retours <- e:
		default:
		}
	})

	admin := installer(t, h)
	atelier := creerSite(t, admin, "Atelier Sud")
	lea := creerTechnicien(t, h, admin, "Léa", atelier)
	const pinLea = "58392040"
	exiger(t, "PIN de Léa", lea.post("/profile/pin/choose", url.Values{
		"pin": {pinLea}, "confirmation": {pinLea}, "elevation": {lea.elever()},
	}), http.StatusOK)
	cle := cleSSHTest(t, "lea@poste")
	exiger(t, "clé SSH de Léa", lea.post("/profile/keys", url.Values{"nom": {"poste"}, "cle": {cle}, "elevation": {lea.elever()}}), http.StatusOK)
	var leaID int64
	if err := h.D.DB.QueryRow(`SELECT id FROM utilisateurs WHERE nom = 'Léa'`).Scan(&leaID); err != nil {
		t.Fatal(err)
	}
	identifiant, err := techniciens.Identifiant(ctx, h.D, leaID)
	if err != nil || identifiant == "" {
		t.Fatalf("identifiant de Léa : %q %v", identifiant, err)
	}

	// Fresh box: paired from its local service (web page, menu).
	b := lancerBoitierJ3(t)
	if b.svc.Hub().Provisionne {
		t.Fatal("boîtier neuf déjà provisionné")
	}
	if err := b.svc.Appairer(ctx, h.URL, codeAppairage(t, admin, "Relais-08", atelier)); err != nil {
		t.Fatalf("appairage local : %v", err)
	}
	id := b.svc.Hub().BoitierID
	attendre(t, "Relais-08 en ligne", func() bool {
		id = b.svc.Hub().BoitierID
		return id != 0 && h.P.EnLigne(id)
	})
	base := "/devices/" + strconv.FormatInt(id, 10)

	// Profiles written on the hub, received and set on the box (inactive).
	exiger(t, "profil Bureau", admin.post(base+"/profiles", formulaireProfil("Bureau", "eth0", "192.0.2.10/24", "192.0.2.1")), http.StatusSeeOther)
	exiger(t, "profil Isolé", admin.post(base+"/profiles", formulaireProfil("Isolé", "eth1", "198.51.100.10/24", "")), http.StatusSeeOther)
	attendre(t, "profils reçus", func() bool {
		l, _ := b.svc.Profils()
		return len(l.Liste) == 2
	})
	var connexionBureau string
	attendre(t, "connexions posées", func() bool {
		cs, _ := b.nm.Connexions(ctx)
		for _, c := range cs {
			if c.Interface == "eth0" {
				connexionBureau = c.Nom
			}
		}
		return len(cs) == 2
	})
	if a := b.nm.actives(); len(a) != 0 {
		t.Fatalf("connexions actives avant toute activation : %v", a)
	}

	// Remote activation: trial, reconnection requested, confirmation by the
	// connection that arrived after the activation.
	exiger(t, "activation de Bureau", admin.post(base+"/profiles/activate", url.Values{"nom": {"Bureau"}}), http.StatusSeeOther)
	attendre(t, "Bureau actif sur le hub", func() bool {
		e, err := profils.LireEtat(ctx, h.D, id)
		return err == nil && e.Actif == "Bureau" && e.Etat == "actif"
	})
	if a := b.nm.actives(); !slices.Equal(a, []string{connexionBureau}) {
		t.Fatalf("connexions actives : %v, %s attendue", a, connexionBureau)
	}
	if _, e := b.svc.Profils(); e.Nom != "Bureau" || e.Etat != "actif" {
		t.Fatalf("état local : %+v", e)
	}

	// Profile without a link activated on the box: applied at once, without
	// trial or rollback (we are in front of the box), and reported to the
	// hub.
	if err := b.svc.ActiverProfil(local.Identite{Identifiant: identifiant, Origine: "web"}, "Isolé"); err != nil {
		t.Fatalf("activation locale : %v", err)
	}
	if _, e := b.svc.Profils(); e.Nom != "Isolé" || e.Etat != "actif" {
		t.Fatalf("état local après l'activation locale : %+v", e)
	}
	attendre(t, "Isolé actif sur le hub", func() bool {
		e, err := profils.LireEtat(ctx, h.D, id)
		return err == nil && e.Actif == "Isolé" && e.Etat == "actif"
	})
	select {
	case evt := <-retours:
		t.Fatalf("retour après une activation locale : %+v", evt)
	default:
	}
	if n := compter(t, h, `SELECT COUNT(*) FROM journal WHERE action = 'profiles.audit.retour' AND boitier_id = ?`, id); n != 0 {
		t.Fatalf("%d retour(s) au journal", n)
	}
	// Bureau set back the same way for what follows.
	if err := b.svc.ActiverProfil(local.Identite{Identifiant: identifiant, Origine: "web"}, "Bureau"); err != nil {
		t.Fatalf("retour local à Bureau : %v", err)
	}
	attendre(t, "Bureau actif sur le hub", func() bool {
		e, err := profils.LireEtat(ctx, h.D, id)
		return err == nil && e.Actif == "Bureau" && e.Etat == "actif"
	})
	if a := b.nm.actives(); !slices.Equal(a, []string{connexionBureau}) {
		t.Fatalf("après le retour local à Bureau, connexions actives : %v", a)
	}

	// Léa's SSH key: received, and returned by cles-ssh for tech only.
	corpsCle := strings.Join(strings.Fields(cle)[:2], " ")
	attendre(t, "clé de Léa sur le boîtier", func() bool {
		c, err := agent.ChargerCles(b.Dossier)
		if err != nil {
			return false
		}
		l := c.Autorisees(agent.UtilisateurCles)
		return len(l) == 1 && strings.HasPrefix(l[0], corpsCle)
	})
	if c, _ := agent.ChargerCles(b.Dossier); len(c.Autorisees("root")) != 0 {
		t.Fatal("clés rendues pour root")
	}

	// Local web page: list of the site's technicians, PIN, then shared
	// console recorded and reported to the hub.
	tel := nouveauNavigateurBoitier(t, b.web.URL)
	attendre(t, "Léa dans la liste de la page web", func() bool {
		return strings.Contains(tel.faire(http.MethodGet, "/connexion", nil).Corps, identifiant)
	})
	if r := tel.faire(http.MethodGet, "/console", nil); r.Code != http.StatusSeeOther {
		t.Fatalf("console sans session : %d", r.Code)
	}
	if r := tel.faire(http.MethodPost, "/connexion", url.Values{"identifiant": {identifiant}, "pin": {"111222"}}); r.Code == http.StatusSeeOther {
		t.Fatal("mauvais PIN accepté")
	}
	r := tel.faire(http.MethodPost, "/connexion", url.Values{"identifiant": {identifiant}, "pin": {pinLea}, "suite": {"/console"}})
	if r.Code != http.StatusSeeOther || r.Location != "/console" {
		t.Fatalf("connexion de Léa : %d %q\n%s", r.Code, r.Location, extrait(r.Corps))
	}
	if r := tel.faire(http.MethodGet, "/console", nil); r.Code != http.StatusOK || !strings.Contains(r.Corps, "Léa") {
		t.Fatalf("console : %d\n%s", r.Code, extrait(r.Corps))
	}
	attendre(t, "console1 signalée au hub", func() bool {
		return compter(t, h, `SELECT COUNT(*) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id) == 1
	})
	wsURL := "ws" + strings.TrimPrefix(b.web.URL, "http") + "/ws/terminal?port=console1"
	cctx, cfin := context.WithTimeout(ctx, delaiEtape)
	defer cfin()
	ws, _, err := websocket.Dial(cctx, wsURL, &websocket.DialOptions{HTTPClient: tel.client})
	if err != nil {
		t.Fatalf("console locale : %v", err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	if err := ws.Write(cctx, websocket.MessageText, []byte(`{"t":"main"}`)); err != nil {
		t.Fatal(err)
	}
	var sortie strings.Builder
	envoye := false
	for !strings.Contains(sortie.String(), "SW#") {
		typ, m, err := ws.Read(cctx)
		if err != nil {
			t.Fatalf("console locale : %v (reçu %q)", err, sortie.String())
		}
		if typ == websocket.MessageBinary {
			sortie.Write(m)
		} else if !envoye && strings.Contains(string(m), `"moi":true`) {
			if err := ws.Write(cctx, websocket.MessageBinary, []byte("show clock\r")); err != nil {
				t.Fatal(err)
			}
			envoye = true
		}
	}
	b.attendreRecu(t, "show clock\r")
	ws.Close(websocket.StatusNormalClosure, "")
	attendre(t, "session locale de Léa sur le hub", func() bool {
		b.deposerSessions()
		return compter(t, h, `SELECT COUNT(*) FROM sessions_terminal WHERE boitier_id = ? AND origine = 'boitier' AND fin IS NOT NULL`, id) == 1
	})

	// Revocation: the box goes back to unprovisioned (agent.json renamed,
	// never erased), then re-pairs from its local service.
	exiger(t, "révocation", admin.post(fmt.Sprintf("%s/revoke", base), url.Values{"confirm": {"1"}}), http.StatusSeeOther)
	attendre(t, "Relais-08 non provisionné", func() bool { return b.revoque() == 1 && !b.svc.Hub().Provisionne })
	if l, _ := filepath.Glob(filepath.Join(b.Dossier, "agent.json.revoque-*")); len(l) != 1 {
		t.Fatalf("agent.json renommé : %v", l)
	}
	if err := b.svc.Appairer(ctx, h.URL, codeAppairage(t, admin, "Relais-08b", atelier)); err != nil {
		t.Fatalf("réappairage : %v", err)
	}
	attendre(t, "Relais-08b en ligne", func() bool {
		n := b.svc.Hub().BoitierID
		return n != 0 && n != id && h.P.EnLigne(n)
	})
}
