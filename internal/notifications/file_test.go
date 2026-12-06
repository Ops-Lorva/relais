package notifications

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

var (
	bruno = &app.Utilisateur{ID: 1, Nom: "Bruno", Role: "admin", TousSites: true}
	lea   = &app.Utilisateur{ID: 2, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 3, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
)

// banc prépare un hub : Bruno (admin, fr), Léa (technicienne du site 1,
// es), Marc (technicien du site 2, en) ; Relais-04 sur Clinique Nord (1),
// Relais-02 sur Cabinet Est (2).
func banc(t *testing.T) *app.Deps {
	t.Helper()
	d := apptest.Deps(t)
	d.Cfg.URLPublique = "https://relais.example.test"
	for _, q := range []string{
		`INSERT INTO utilisateurs (id, email, nom, role, tous_sites, mdp_hash, cree_le, langue) VALUES
			(1, 'bruno@example.test', 'Bruno', 'admin', 1, 'x', 0, 'fr'),
			(2, 'lea@example.test', 'Léa', 'technicien', 0, 'x', 0, 'es'),
			(3, 'marc@example.test', 'Marc', 'technicien', 0, 'x', 0, 'en')`,
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0), (2, 'Cabinet Est', 0)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1), (3, 2)`,
		`INSERT INTO boitiers (id, nom, site_id, cree_le) VALUES (4, 'Relais-04', 1, 0), (2, 'Relais-02', 2, 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

// horloge est une heure de test qu'on avance à la main.
type horloge struct {
	mu sync.Mutex
	t  time.Time
}

func (h *horloge) maintenant() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.t
}

func (h *horloge) avancer(d time.Duration) {
	h.mu.Lock()
	h.t = h.t.Add(d)
	h.mu.Unlock()
}

// recepteur est un webhook de test : il note les corps reçus et répond
// code.
type recepteur struct {
	mu     sync.Mutex
	corps  [][]byte
	entete []http.Header
	code   int
	recu   chan struct{}
}

func nouveauRecepteur(t *testing.T, code int) (*recepteur, *httptest.Server) {
	t.Helper()
	r := &recepteur{code: code, recu: make(chan struct{}, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.corps = append(r.corps, b)
		r.entete = append(r.entete, req.Header.Clone())
		r.mu.Unlock()
		w.WriteHeader(r.code)
		r.recu <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	return r, srv
}

func (r *recepteur) nombre() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.corps)
}

func (r *recepteur) dernier() ([]byte, http.Header) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.corps[len(r.corps)-1], r.entete[len(r.entete)-1]
}

func attendreRecu(t *testing.T, r *recepteur, delai time.Duration) {
	t.Helper()
	select {
	case <-r.recu:
	case <-time.After(delai):
		t.Fatal("rien reçu")
	}
}

func webhook(t *testing.T, d *app.Deps, nom, typ, url string, evts ...evenements.Type) int64 {
	t.Helper()
	id, _, err := AjouterWebhook(context.Background(), d, bruno, Webhook{Nom: nom, Type: typ, Langue: "en", Evenements: evts, Actif: true}, url, "")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func compter(t *testing.T, d *app.Deps, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRepriseApresRedemarrage : un envoi mis en file sans ouvrier (hub
// arrêté) part au démarrage suivant.
func TestRepriseApresRedemarrage(t *testing.T) {
	d := banc(t)
	r, srv := nouveauRecepteur(t, 200)
	id := webhook(t, d, "Supervision", "json", srv.URL, evenements.BoitierAppaire)
	s := nouveauService(d)
	if err := s.mettreEnFileWebhook(context.Background(), id, evenements.Evenement{Type: evenements.BoitierAppaire, Quand: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM envois WHERE envoye_le IS NULL`); n != 1 {
		t.Fatalf("%d envoi(s) en attente", n)
	}
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	Demarrer(ctx, d)
	attendreRecu(t, r, 10*time.Second)
	attendreQue(t, func() bool { return compter(t, d, `SELECT COUNT(*) FROM envois WHERE envoye_le IS NOT NULL`) == 1 })
}

// TestReessaisEtAbandon : un échec replanifie à 30 s × 2ⁿ (plafond 1 h) ;
// après 8 essais, l'envoi est abandonné et journalisé.
func TestReessaisEtAbandon(t *testing.T) {
	d := banc(t)
	r, srv := nouveauRecepteur(t, 500)
	id := webhook(t, d, "Supervision", "json", srv.URL, evenements.BoitierAppaire)
	h := &horloge{t: time.Unix(1_800_000_000, 0)}
	s := nouveauService(d)
	s.maintenant = h.maintenant
	ctx := context.Background()
	if err := s.mettreEnFileWebhook(ctx, id, evenements.Evenement{Type: evenements.BoitierAppaire, Quand: h.maintenant()}); err != nil {
		t.Fatal(err)
	}
	attendus := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute}
	for i, attendu := range attendus {
		s.traiter(ctx)
		s.attendre()
		var essais, prochain int64
		var erreur string
		d.DB.QueryRow(`SELECT essais, prochain_le, IFNULL(derniere_erreur, '') FROM envois`).Scan(&essais, &prochain, &erreur)
		if essais != int64(i+1) || time.Unix(prochain, 0).Sub(h.maintenant()) != attendu || erreur == "" {
			t.Fatalf("essai %d : essais %d, délai %v (attendu %v), erreur %q", i+1, essais, time.Unix(prochain, 0).Sub(h.maintenant()), attendu, erreur)
		}
		// Pas encore l'heure : rien ne part.
		s.traiter(ctx)
		s.attendre()
		if r.nombre() != i+1 {
			t.Fatalf("essai %d : %d requêtes", i+1, r.nombre())
		}
		h.avancer(attendu)
	}
	s.traiter(ctx)
	s.attendre()
	if n := compter(t, d, `SELECT COUNT(*) FROM envois WHERE abandonne_le IS NOT NULL AND essais = 8`); n != 1 {
		t.Fatal("envoi non abandonné après 8 essais")
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'notifications.audit.abandoned'`); n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	h.avancer(2 * time.Hour)
	s.traiter(ctx)
	s.attendre()
	if r.nombre() != 8 {
		t.Errorf("%d requêtes après abandon", r.nombre())
	}
	if d := delaiReessai(20); d != time.Hour {
		t.Errorf("plafond : %v", d)
	}
}

// TestChargeScellee : le lien d'invitation n'est jamais en clair en base.
func TestChargeScellee(t *testing.T) {
	d := banc(t)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	lien := "https://relais.example.test/invite/jeton-secret-0123456789"
	envoyee, err := EnvoyerInvitation(context.Background(), d, 2, lien)
	if err != nil || !envoyee {
		t.Fatalf("invitation : %v, %v", envoyee, err)
	}
	var charge []byte
	if err := d.DB.QueryRow(`SELECT charge FROM envois WHERE canal = 'mail' AND cible = 'utilisateur:2'`).Scan(&charge); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(charge, []byte("jeton-secret")) || bytes.Contains(charge, []byte("lea@example.test")) {
		t.Fatal("charge en clair")
	}
	clair, err := d.Cles.Ouvrir(charge)
	if err != nil || !bytes.Contains(clair, []byte("jeton-secret-0123456789")) {
		t.Fatalf("charge illisible : %v", err)
	}
}

// TestCibleEnPanneNeBloquePas : un webhook qui ne répond pas n'empêche ni
// un autre d'être servi en moins d'une seconde, ni Publier de rendre la
// main.
func TestCibleEnPanneNeBloquePas(t *testing.T) {
	d := banc(t)
	libere := make(chan struct{})
	muet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-libere:
		case <-time.After(30 * time.Second):
		}
	}))
	t.Cleanup(muet.Close)
	t.Cleanup(func() { close(libere) })
	r, srv := nouveauRecepteur(t, 204)
	webhook(t, d, "En panne", "json", muet.URL, evenements.BoitierAppaire)
	webhook(t, d, "Supervision", "json", srv.URL, evenements.BoitierAppaire)
	ctx, arreter := context.WithCancel(context.Background())
	defer arreter()
	Demarrer(ctx, d)
	boitier := int64(4)
	debut := time.Now()
	for range 3 {
		d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierAppaire, BoitierID: &boitier})
	}
	if ecart := time.Since(debut); ecart > 50*time.Millisecond {
		t.Errorf("Publier a pris %v", ecart)
	}
	for range 3 {
		attendreRecu(t, r, time.Second)
	}
	if ecart := time.Since(debut); ecart > time.Second {
		t.Errorf("webhook servi en %v", ecart)
	}
}

func attendreQue(t *testing.T, cond func() bool) {
	t.Helper()
	for fin := time.Now().Add(10 * time.Second); time.Now().Before(fin); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condition jamais remplie")
}
