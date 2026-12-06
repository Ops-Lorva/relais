package console

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
)

// fauxFlux est un flux en mémoire : le test écrit la sortie de l'équipement
// par sortie, et lit ce que la salle a tapé dans Tape().
type fauxFlux struct {
	lecteur *io.PipeReader
	sortie  *io.PipeWriter

	mu      sync.Mutex
	tape    bytes.Buffer
	tailles [][2]int
	breaks  int
	ferme   bool
	raison  string // rendue par Raison, comme le flux de la passerelle
}

func nouveauFauxFlux() *fauxFlux {
	r, w := io.Pipe()
	return &fauxFlux{lecteur: r, sortie: w}
}

func (f *fauxFlux) Read(p []byte) (int, error) { return f.lecteur.Read(p) }

func (f *fauxFlux) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tape.Write(p)
}

func (f *fauxFlux) Close() error {
	f.mu.Lock()
	f.ferme = true
	f.mu.Unlock()
	f.lecteur.CloseWithError(io.EOF)
	return nil
}

func (f *fauxFlux) Taille(cols, lignes int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tailles = append(f.tailles, [2]int{cols, lignes})
	return nil
}

func (f *fauxFlux) Break() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.breaks++
	return nil
}

func (f *fauxFlux) Raison() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.raison
}

// finir termine le flux côté boîtier, avec la raison donnée.
func (f *fauxFlux) finir(raison string) {
	f.mu.Lock()
	f.raison = raison
	f.mu.Unlock()
	f.sortie.Close()
}

func (f *fauxFlux) Tape() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tape.String()
}

func (f *fauxFlux) Ferme() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ferme
}

// banc prépare un boîtier 1 en ligne dont le flux console est flux ;
// chaque shell ouvert reçoit un flux neuf, gardé dans shells.
type banc struct {
	d      *app.Deps
	salles *Salles
	flux   *fauxFlux
	ouvert int
	mux    *http.ServeMux

	mu       sync.Mutex
	demandes []agentproto.OuvrirFlux
	shells   []*fauxFlux
}

var (
	lea  = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	marc = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
)

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1)`,
		`INSERT INTO ports_console (boitier_id, port_id, nom) VALUES (1, 'console1', 'Console 1')`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le) VALUES (1, 'lea@example.test', 'Léa', 'technicien', 'x', 0), (2, 'marc@example.test', 'Marc', 'technicien', 'x', 0)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{d: d, flux: nouveauFauxFlux()}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Flux = func(boitierID int64, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.ouvert++
		b.demandes = append(b.demandes, o)
		if o.Type == "shell" {
			f := nouveauFauxFlux()
			b.shells = append(b.shells, f)
			return f, nil
		}
		return b.flux, nil
	}
	fa.Connecter(1)
	b.salles = NouvellesSalles(d)
	return b
}

// shell rend le n-ième flux shell ouvert et sa demande d'ouverture ;
// nil s'il n'y en a pas encore.
func (b *banc) shell(n int) (*fauxFlux, agentproto.OuvrirFlux) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var demandes []agentproto.OuvrirFlux
	for _, d := range b.demandes {
		if d.Type == "shell" {
			demandes = append(demandes, d)
		}
	}
	if n >= len(b.shells) {
		return nil, agentproto.OuvrirFlux{}
	}
	return b.shells[n], demandes[n]
}

func (b *banc) rejoindre(t *testing.T, u *app.Utilisateur) *Client {
	t.Helper()
	c, err := b.salles.Rejoindre(Cible{BoitierID: 1, Boitier: "Relais-01", Port: "console1", NomPort: "Console 1"}, u, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// echeance borne l'attente d'un événement par l'échéance du binaire de test
// (go test -timeout) plutôt que par une durée fixe, trop courte sous -race
// sur un runner chargé. Le dixième restant laisse un échec lisible et le
// temps aux nettoyages.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// attendre lit la sortie du client jusqu'à un envoi qui satisfait ok.
func attendre(t *testing.T, c *Client, ok func(Envoi) bool) Envoi {
	t.Helper()
	delai := time.After(echeance(t))
	for {
		select {
		case e, ouvert := <-c.Sortie():
			if !ouvert {
				t.Fatal("sortie du client fermée")
			}
			if ok(e) {
				return e
			}
		case <-delai:
			t.Fatal("délai dépassé")
		}
	}
}

type etatJSON struct {
	T           string `json:"t"`
	Clavier     string `json:"clavier"`
	Moi         bool   `json:"moi"`
	Spectateurs int    `json:"spectateurs"`
	Raison      string `json:"raison"`
	Texte       string `json:"texte"`
}

func texte(t string) func(Envoi) bool {
	return func(e Envoi) bool {
		var m etatJSON
		return !e.Binaire && json.Unmarshal(e.Donnees, &m) == nil && m.T == t
	}
}

func etat(clavier string, moi bool, spectateurs int) func(Envoi) bool {
	return func(e Envoi) bool {
		var m etatJSON
		return !e.Binaire && json.Unmarshal(e.Donnees, &m) == nil && m.T == "etat" &&
			m.Clavier == clavier && m.Moi == moi && m.Spectateurs == spectateurs
	}
}

func sortieContient(s string) func(Envoi) bool {
	var vu []byte
	return func(e Envoi) bool {
		if e.Binaire {
			vu = append(vu, e.Donnees...)
		}
		return bytes.Contains(vu, []byte(s))
	}
}

func attendreQue(t *testing.T, cond func() bool) {
	t.Helper()
	for fin := time.Now().Add(echeance(t)); time.Now().Before(fin); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("condition jamais remplie")
}

func TestPremierALaMain(t *testing.T) {
	b := nouveauBanc(t)
	c := b.rejoindre(t, lea)
	defer c.Quitter()
	attendre(t, c, etat("Léa", true, 0))
	c.Taper([]byte("show ver\r"))
	attendreQue(t, func() bool { return b.flux.Tape() == "show ver\r" })
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'console.audit.opened' AND detail = 'Console 1' AND acteur = 'Léa' AND boitier_id = 1`).Scan(&n)
	if n != 1 {
		t.Fatalf("journal : %d lignes", n)
	}
}

func TestSpectateurNeTapePas(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	defer c1.Quitter()
	c2 := b.rejoindre(t, marc)
	defer c2.Quitter()
	attendre(t, c2, etat("Léa", false, 1))
	c2.Taper([]byte("reload\r"))
	c2.Taille(200, 50)
	c2.Break()
	c1.Taper([]byte("x"))
	attendreQue(t, func() bool { return b.flux.Tape() != "" })
	if got := b.flux.Tape(); got != "x" {
		t.Fatalf("tapé %q", got)
	}
	b.flux.mu.Lock()
	defer b.flux.mu.Unlock()
	if len(b.flux.tailles) != 0 || b.flux.breaks != 0 {
		t.Fatalf("taille ou break d'un spectateur appliqué : %v %d", b.flux.tailles, b.flux.breaks)
	}
	if b.ouvert != 1 {
		t.Fatalf("%d flux ouverts", b.ouvert)
	}
}

func TestPrendreLaMain(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	defer c1.Quitter()
	c2 := b.rejoindre(t, marc)
	defer c2.Quitter()
	c2.Main()
	attendre(t, c2, etat("Marc", true, 1))
	attendre(t, c1, etat("Marc", false, 1))
	c1.Taper([]byte("a"))
	c2.Taper([]byte("b"))
	c2.Taille(120, 32)
	c2.Break()
	attendreQue(t, func() bool { return b.flux.Tape() == "b" })
	b.flux.mu.Lock()
	if len(b.flux.tailles) != 1 || b.flux.tailles[0] != [2]int{120, 32} || b.flux.breaks != 1 {
		t.Errorf("taille %v, break %d", b.flux.tailles, b.flux.breaks)
	}
	b.flux.mu.Unlock()
	c2.Rendre()
	attendre(t, c1, etat("", false, 2))
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'console.audit.took_control' AND detail = 'Console 1' AND acteur = 'Marc'`).Scan(&n)
	if n != 1 {
		t.Fatalf("journal : %d lignes", n)
	}
}

func TestDiffusionSortie(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	defer c1.Quitter()
	c2 := b.rejoindre(t, marc)
	defer c2.Quitter()
	attendre(t, c2, etat("Léa", false, 1))
	b.flux.sortie.Write([]byte("SW-CLINIQUE#"))
	attendre(t, c1, sortieContient("SW-CLINIQUE#"))
	attendre(t, c2, sortieContient("SW-CLINIQUE#"))
}

func TestRattrapage(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	defer c1.Quitter()
	b.flux.sortie.Write([]byte("debut"))
	b.flux.sortie.Write(bytes.Repeat([]byte("a"), 70<<10))
	b.flux.sortie.Write([]byte("SW-CLINIQUE#"))
	attendre(t, c1, sortieContient("SW-CLINIQUE#"))

	c2 := b.rejoindre(t, marc)
	defer c2.Quitter()
	var recu []byte
	for len(recu) < 64<<10 {
		e := attendre(t, c2, func(e Envoi) bool { return e.Binaire })
		recu = append(recu, e.Donnees...)
	}
	if len(recu) != 64<<10 || !bytes.HasSuffix(recu, []byte("SW-CLINIQUE#")) || bytes.Contains(recu, []byte("debut")) {
		t.Fatalf("rattrapage de %d octets, fin %q", len(recu), recu[len(recu)-12:])
	}
}

func TestDernierDepartFermeFlux(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	c2 := b.rejoindre(t, marc)
	b.flux.sortie.Write([]byte("Router>"))
	attendre(t, c2, sortieContient("Router>"))
	c1.Quitter()
	if b.flux.Ferme() {
		t.Fatal("flux fermé avant le départ du dernier")
	}
	c2.Quitter()
	if !b.flux.Ferme() {
		t.Fatal("flux encore ouvert")
	}
	var fin, octets, ouvertePar int64
	var titre, chemin string
	if err := b.d.DB.QueryRow(`SELECT fin, octets, ouverte_par, titre, chemin FROM sessions_terminal WHERE boitier_id = 1 AND port_id = 'console1'`).
		Scan(&fin, &octets, &ouvertePar, &titre, &chemin); err != nil {
		t.Fatal(err)
	}
	if fin == 0 || octets != int64(len("Router>")) || ouvertePar != 1 || titre != "Relais-01 · Console 1" || chemin == "" || filepath.IsAbs(chemin) {
		t.Fatalf("session : fin %d, octets %d, par %d, titre %q, chemin %q", fin, octets, ouvertePar, titre, chemin)
	}

	// Une nouvelle arrivée rouvre une salle neuve.
	b.flux = nouveauFauxFlux()
	c3 := b.rejoindre(t, lea)
	defer c3.Quitter()
	attendre(t, c3, etat("Léa", true, 0))
	if b.ouvert != 2 {
		t.Fatalf("%d flux ouverts", b.ouvert)
	}
}

// lireEnregistrement déchiffre l'enregistrement de la seule session.
func lireEnregistrement(t *testing.T, b *banc) []string {
	t.Helper()
	var chemin string
	if err := b.d.DB.QueryRow(`SELECT chemin FROM sessions_terminal`).Scan(&chemin); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(chemin, ".cast.rlv") {
		t.Fatalf("chemin %q", chemin)
	}
	f, err := os.Open(filepath.Join(b.d.Cfg.Donnees, chemin))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := b.d.Cles.Lecteur(f)
	if err != nil {
		t.Fatal(err)
	}
	var lignes []string
	s := bufio.NewScanner(r)
	for s.Scan() {
		lignes = append(lignes, s.Text())
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return lignes
}

func TestEnregistrementLisible(t *testing.T) {
	b := nouveauBanc(t)
	c := b.rejoindre(t, lea)
	b.flux.sortie.Write([]byte("SW-CLINIQUE>\xc3"))
	b.flux.sortie.Write([]byte("\xa9"))
	attendre(t, c, sortieContient("é"))
	c.Quitter()

	lignes := lireEnregistrement(t, b)
	var entete struct {
		Version   int    `json:"version"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Timestamp int64  `json:"timestamp"`
		Title     string `json:"title"`
	}
	if err := json.Unmarshal([]byte(lignes[0]), &entete); err != nil {
		t.Fatal(err)
	}
	if entete.Version != 2 || entete.Width != 80 || entete.Height != 24 || entete.Timestamp == 0 || entete.Title != "Relais-01 · Console 1" {
		t.Fatalf("en-tête %s", lignes[0])
	}
	var sortie, marques strings.Builder
	for _, l := range lignes[1:] {
		var ev []any
		if err := json.Unmarshal([]byte(l), &ev); err != nil || len(ev) != 3 {
			t.Fatalf("évènement %q : %v", l, err)
		}
		if _, ok := ev[0].(float64); !ok {
			t.Fatalf("instant %q", l)
		}
		switch ev[1] {
		case "o":
			sortie.WriteString(ev[2].(string))
		case "m":
			marques.WriteString(ev[2].(string) + "\n")
		}
	}
	if sortie.String() != "SW-CLINIQUE>é" {
		t.Errorf("sortie enregistrée %q", sortie.String())
	}
	if !strings.Contains(marques.String(), "main: Léa") {
		t.Errorf("marqueurs %q", marques.String())
	}
}

func TestDeconnexionAgentFermeSalle(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	c2 := b.rejoindre(t, marc)
	b.flux.sortie.Write([]byte("Router>"))
	attendre(t, c2, sortieContient("Router>"))
	b.flux.sortie.Close()
	for _, c := range []*Client{c1, c2} {
		attendre(t, c, texte("fin"))
		attendreQue(t, func() bool {
			select {
			case _, ouvert := <-c.Sortie():
				return !ouvert
			default:
				return false
			}
		})
	}
	attendreQue(t, func() bool {
		var fin *int64
		b.d.DB.QueryRow(`SELECT fin FROM sessions_terminal`).Scan(&fin)
		return fin != nil
	})
	lignes := lireEnregistrement(t, b)
	if len(lignes) < 2 || !strings.Contains(strings.Join(lignes[1:], "\n"), "Router>") {
		t.Fatalf("enregistrement %q", lignes)
	}
	c1.Quitter()
	c2.Quitter()
}

// nomLu rend le nom lu de console1 du boîtier 1.
func (b *banc) nomLu() string {
	var nom string
	b.d.DB.QueryRow(`SELECT IFNULL(nom_lu, '') FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`).Scan(&nom)
	return nom
}

// sousPeu attend que cond devienne vraie, au plus jusqu'à l'échéance du test.
func sousPeu(t *testing.T, quoi string, cond func() bool) {
	t.Helper()
	limite := time.Now().Add(echeance(t))
	for !cond() {
		if time.Now().After(limite) {
			t.Fatalf("délai dépassé : %s", quoi)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSalleLitLInvite : le nom d'hôte lu sur l'invite d'une console ouverte
// depuis le hub (tout agent, 0.6.1 compris) devient le nom lu de la
// console ; ni le nom de l'adaptateur ni un nom choisi ne changent.
func TestSalleLitLInvite(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE ports_console SET nom_choisi = 'Cœur' WHERE boitier_id = 1 AND port_id = 'console1'`)
	c := b.rejoindre(t, lea)
	defer c.Quitter()
	b.flux.sortie.Write([]byte("\r\nPassword: "))
	b.flux.sortie.Write([]byte("\r\nsw-acces-01>"))
	sousPeu(t, "nom lu", func() bool { return b.nomLu() == "sw-acces-01" })
	var nom, choisi string
	b.d.DB.QueryRow(`SELECT nom, nom_choisi FROM ports_console WHERE boitier_id = 1 AND port_id = 'console1'`).Scan(&nom, &choisi)
	if nom != "Console 1" || choisi != "Cœur" {
		t.Fatalf("nom %q, choisi %q", nom, choisi)
	}
}

// TestSalleShellIgnoree : rien n'est lu sur le shell du boîtier.
func TestSalleShellIgnoree(t *testing.T) {
	b := nouveauBanc(t)
	sh, err := b.salles.Rejoindre(Cible{BoitierID: 1, Boitier: "Relais-01", Type: "shell"}, lea, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Quitter()
	b.salles.mu.Lock()
	for k, sl := range b.salles.salles {
		if sl.cible.shell() && sl.lecteur != nil {
			t.Errorf("salle shell %v avec un lecteur d'invite", k)
		}
	}
	b.salles.mu.Unlock()
	f, _ := b.shell(0)
	f.sortie.Write([]byte("\r\nsw-shell-01#"))
	attendre(t, sh, func(e Envoi) bool { return e.Binaire && strings.Contains(string(e.Donnees), "sw-shell-01#") })
	// La console, elle, est lue : une fois son nom noté, celui du shell ne
	// l'a été nulle part.
	c := b.rejoindre(t, lea)
	defer c.Quitter()
	b.flux.sortie.Write([]byte("\r\nsw-console-01#"))
	sousPeu(t, "nom lu", func() bool { return b.nomLu() == "sw-console-01" })
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM ports_console WHERE nom_lu = 'sw-shell-01'`).Scan(&n)
	if n != 0 {
		t.Fatalf("nom lu sur le shell noté")
	}
}

// TestSalleDebit : 10 000 invites d'affilée (un nom différent à chaque
// fois) ne donnent qu'une écriture dans la minute : la première. La fin
// de la lecture se voit à la fin de la salle (flux fermé), pas sur la
// sortie d'un client : un client qui ne suit pas est coupé (fileClient),
// voulu, et le test ne doit pas dépendre de sa vitesse.
func TestSalleDebit(t *testing.T) {
	b := nouveauBanc(t)
	c := b.rejoindre(t, lea)
	defer c.Quitter()
	go func() {
		for range c.Sortie() {
		}
	}()
	b.salles.mu.Lock()
	var sl *salle
	for _, s := range b.salles.salles {
		sl = s
	}
	b.salles.mu.Unlock()
	if sl == nil || sl.lecteur == nil {
		t.Fatal("salle sans lecteur d'invite")
	}
	for i := range 10000 {
		fmt.Fprintf(b.flux.sortie, "\r\nsw-%05d#", i)
	}
	// Fermé, le flux est lu jusqu'au bout avant que la salle finisse.
	b.flux.sortie.Close()
	sousPeu(t, "flux lu jusqu'au bout", func() bool {
		sl.mu.Lock()
		defer sl.mu.Unlock()
		return sl.finie
	})
	sl.lecteur.Attendre()
	if nom := b.nomLu(); nom != "sw-00000" {
		t.Fatalf("nom lu %q : plus d'une écriture dans la minute", nom)
	}
}

// TestRattrapageApresRechargement : la sortie récente d'une console reste
// servie à la prochaine ouverture (rechargement de la page, retour sur
// l'onglet) quand la salle s'est fermée entre-temps ; l'enregistrement de
// la nouvelle session ne la reprend pas. Un shell n'est jamais rejoué.
func TestRattrapageApresRechargement(t *testing.T) {
	b := nouveauBanc(t)
	c1 := b.rejoindre(t, lea)
	b.flux.sortie.Write([]byte("SW-CLINIQUE#"))
	attendre(t, c1, sortieContient("SW-CLINIQUE#"))
	c1.Quitter()

	b.flux = nouveauFauxFlux()
	c2 := b.rejoindre(t, marc)
	defer c2.Quitter()
	attendre(t, c2, sortieContient("SW-CLINIQUE#"))
	c2.Quitter()
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal`).Scan(&n)
	if n != 1 {
		t.Fatalf("rattrapage enregistré comme une nouvelle session : %d sessions", n)
	}

	shell := Cible{BoitierID: 1, Boitier: "Relais-01", Type: "shell"}
	s1, err := b.salles.Rejoindre(shell, lea, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := b.shell(0)
	f.sortie.Write([]byte("root@relais:~#"))
	attendre(t, s1, sortieContient("root@relais:~#"))
	s1.Quitter()
	s2, err := b.salles.Rejoindre(shell, lea, "fr", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Quitter()
	attendre(t, s2, etat("Léa", true, 0))
	select {
	case e := <-s2.Sortie():
		if e.Binaire {
			t.Fatalf("shell rejoué : %q", e.Donnees)
		}
	default:
	}
}

// TestSessionVideSansTrace : une ouverture sans aucun octet échangé
// (rechargement de la page) ne laisse ni session ni fichier ; la session
// naît au premier octet, sortie ou frappe, avec l'heure d'ouverture et
// les marqueurs d'avant.
func TestSessionVideSansTrace(t *testing.T) {
	b := nouveauBanc(t)
	compter := func() int {
		var n int
		b.d.DB.QueryRow(`SELECT COUNT(*) FROM sessions_terminal`).Scan(&n)
		return n
	}
	for range 3 {
		c := b.rejoindre(t, lea)
		attendre(t, c, etat("Léa", true, 0))
		c.Quitter()
		b.flux = nouveauFauxFlux()
	}
	if n := compter(); n != 0 {
		t.Fatalf("%d sessions vides enregistrées", n)
	}
	if l, _ := os.ReadDir(filepath.Join(b.d.Cfg.Donnees, "sessions")); len(l) != 0 {
		t.Fatalf("%d fichiers de session vides", len(l))
	}

	c := b.rejoindre(t, lea)
	attendre(t, c, etat("Léa", true, 0))
	c.Taper([]byte("\r"))
	sousPeu(t, "session à la frappe", func() bool { return compter() == 1 })
	b.flux.sortie.Write([]byte("SW-CLINIQUE>"))
	attendre(t, c, sortieContient("SW-CLINIQUE>"))
	c.Quitter()
	lignes := lireEnregistrement(t, b)
	if !strings.Contains(strings.Join(lignes, "\n"), "main: Léa") || !strings.Contains(strings.Join(lignes, "\n"), "SW-CLINIQUE>") {
		t.Fatalf("enregistrement : %q", lignes)
	}
	var fin, octets int64
	b.d.DB.QueryRow(`SELECT fin, octets FROM sessions_terminal`).Scan(&fin, &octets)
	if fin == 0 || octets != int64(len("SW-CLINIQUE>")) {
		t.Fatalf("fin %d octets %d", fin, octets)
	}
}
