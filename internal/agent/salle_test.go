package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// fausseLigne joue la ligne série : ce qu'écrit l'équipement arrive par
// emettre, ce que tape le détenteur du clavier est gardé.
type fausseLigne struct {
	r *io.PipeReader
	w *io.PipeWriter

	mu     sync.Mutex
	recu   bytes.Buffer
	breaks int
	fermee bool
}

func nouvelleFausseLigne() *fausseLigne {
	r, w := io.Pipe()
	return &fausseLigne{r: r, w: w}
}

func (l *fausseLigne) Read(b []byte) (int, error) { return l.r.Read(b) }
func (l *fausseLigne) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.recu.Write(b)
}
func (l *fausseLigne) Close() error {
	l.mu.Lock()
	l.fermee = true
	l.mu.Unlock()
	l.r.Close()
	return nil
}
func (l *fausseLigne) Break() error { l.mu.Lock(); l.breaks++; l.mu.Unlock(); return nil }
func (l *fausseLigne) tape() string { l.mu.Lock(); defer l.mu.Unlock(); return l.recu.String() }
func (l *fausseLigne) nbBreaks() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.breaks
}
func (l *fausseLigne) estFermee() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.fermee }

// emettre envoie b comme sortie de l'équipement ; appelé dans une
// goroutine, d'où t.Error.
func (l *fausseLigne) emettre(t *testing.T, b string) {
	t.Helper()
	if _, err := l.w.Write([]byte(b)); err != nil {
		t.Error(err)
	}
}

// salleTest rend une salle sur une fausse ligne, et le nombre d'ouvertures.
func salleTest(t *testing.T, dossier string) (*Salle, *fausseLigne, *int) {
	t.Helper()
	l := nouvelleFausseLigne()
	ouvertures := 0
	s := NouvelleSalle("console1", func() (io.ReadWriteCloser, error) {
		ouvertures++
		return l, nil
	}, dossier != "")
	s.dossier = dossier
	return s, l, &ouvertures
}

// attendreSortie lit p jusqu'à trouver attendu.
func attendreSortie(t *testing.T, p io.Reader, attendu string) {
	t.Helper()
	fin := make(chan string, 1)
	go func() {
		var lu []byte
		b := make([]byte, 256)
		for {
			n, err := p.Read(b)
			lu = append(lu, b[:n]...)
			if bytes.Contains(lu, []byte(attendu)) || err != nil {
				fin <- string(lu)
				return
			}
		}
	}()
	select {
	case lu := <-fin:
		if !strings.Contains(lu, attendu) {
			t.Fatalf("lu %q, %q attendu", lu, attendu)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%q jamais lu", attendu)
	}
}

func TestUnSeulClavier(t *testing.T) {
	s, l, ouvertures := salleTest(t, "")
	hub, err := s.entrer(true, 0, "", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	local, err := s.entrer(false, 7, "lea", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if *ouvertures != 1 {
		t.Fatalf("ligne ouverte %d fois", *ouvertures)
	}
	if _, err := s.entrer(true, 0, "", 80, 24); !errors.Is(err, ErrPortOccupe) {
		t.Errorf("second flux du hub : %v", err)
	}
	if !hub.Clavier() || local.Clavier() {
		t.Fatalf("clavier : hub %v, local %v", hub.Clavier(), local.Clavier())
	}
	// Les deux voient la console.
	go l.emettre(t, "Switch>")
	attendreSortie(t, hub, "Switch>")
	attendreSortie(t, local, "Switch>")

	if _, err := local.Write([]byte("reload\r")); !errors.Is(err, ErrSansClavier) {
		t.Errorf("frappe sans le clavier : %v", err)
	}
	if _, err := hub.Write([]byte("show ver\r")); err != nil {
		t.Fatal(err)
	}
	if got := l.tape(); got != "show ver\r" {
		t.Errorf("ligne : %q", got)
	}

	hub.Close()
	local.Close()
	if !l.estFermee() {
		t.Error("ligne restée ouverte après le départ de tous")
	}
}

func TestPriseDeMain(t *testing.T) {
	s, l, _ := salleTest(t, "")
	local, _ := s.entrer(false, 7, "lea", 80, 24)
	hub, _ := s.entrer(true, 0, "", 80, 24)
	if !local.Clavier() || hub.Clavier() {
		t.Fatalf("le premier arrivé n'a pas le clavier")
	}
	// Le hub n'a aucun moyen de prendre la main : sa frappe est perdue.
	if n, err := hub.Write([]byte("x")); err != nil || n != 1 {
		t.Errorf("frappe du hub sans le clavier : %d %v", n, err)
	}
	if err := local.RendreLaMain(); err != nil {
		t.Fatal(err)
	}
	if local.Clavier() || !hub.Clavier() {
		t.Fatalf("clavier non rendu au hub")
	}
	hub.Write([]byte("a"))
	if err := local.PrendreLaMain(); err != nil {
		t.Fatal(err)
	}
	if !local.Clavier() || hub.Clavier() {
		t.Fatalf("clavier non pris")
	}
	local.Write([]byte("b"))
	hub.Write([]byte("c"))
	// Le détenteur qui part laisse le clavier au suivant.
	local.Close()
	if !hub.Clavier() {
		t.Fatal("clavier perdu au départ du détenteur")
	}
	hub.Write([]byte("d"))
	if got := l.tape(); got != "abd" {
		t.Errorf("ligne : %q", got)
	}
	hub.Close()
}

func TestBreakReserve(t *testing.T) {
	s, l, _ := salleTest(t, "")
	hub, _ := s.entrer(true, 0, "", 80, 24)
	local, _ := s.entrer(false, 7, "lea", 80, 24)
	if err := local.Break(); !errors.Is(err, ErrSansClavier) {
		t.Errorf("break sans le clavier : %v", err)
	}
	if err := hub.Break(); err != nil {
		t.Fatal(err)
	}
	local.PrendreLaMain()
	if err := hub.Break(); !errors.Is(err, ErrSansClavier) {
		t.Errorf("break du hub sans le clavier : %v", err)
	}
	if err := local.Break(); err != nil {
		t.Fatal(err)
	}
	if n := l.nbBreaks(); n != 2 {
		t.Errorf("%d breaks, 2 attendus", n)
	}
	hub.Close()
	local.Close()
}

func TestEnregistrementLocal(t *testing.T) {
	dossier := t.TempDir()
	s, l, _ := salleTest(t, dossier)

	// Une session du hub seule n'est pas enregistrée ici (le hub le fait).
	hub, _ := s.entrer(true, 0, "", 80, 24)
	go l.emettre(t, "avant\r\n")
	attendreSortie(t, hub, "avant")
	local, _ := s.entrer(false, 7, "lea", 100, 30)
	local.PrendreLaMain()
	go l.emettre(t, "Password: é")
	attendreSortie(t, local, "Password: é")
	local.Write([]byte("secret\r"))
	local.Close()
	hub.Close()

	casts, _ := filepath.Glob(filepath.Join(dossier, DossierSessions, "*.cast"))
	if len(casts) != 1 || !strings.HasSuffix(casts[0], "-console1.cast") {
		t.Fatalf("enregistrements : %v", casts)
	}
	f, err := os.Open(casts[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Scan()
	var entete struct {
		Version, Width, Height int
		Timestamp              int64
	}
	if err := json.Unmarshal(sc.Bytes(), &entete); err != nil || entete.Version != 2 || entete.Width != 100 || entete.Height != 30 || entete.Timestamp == 0 {
		t.Fatalf("en-tête %q : %+v %v", sc.Text(), entete, err)
	}
	var sortie string
	for sc.Scan() {
		var ev []any
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil || len(ev) != 3 {
			t.Fatalf("évènement %q : %v", sc.Text(), err)
		}
		if ev[1] != "o" {
			t.Errorf("évènement %v : seule la sortie est gardée", ev)
		}
		sortie += ev[2].(string)
	}
	if sortie != "Password: é" || strings.Contains(sortie, "avant") {
		t.Errorf("sortie enregistrée %q", sortie)
	}
	st, _ := f.Stat()
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}

	m, err := lireMeta(strings.TrimSuffix(casts[0], ".cast") + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if m.Port != "console1" || m.UtilisateurID != 7 || m.Identifiant != "lea" || m.Debut == 0 || m.Fin < m.Debut || m.Octets != int64(len("Password: é")) {
		t.Errorf("méta %+v", m)
	}
}

func TestConsoleLocaleFournisseur(t *testing.T) {
	f, maitre, etatDir := banc(t)
	local, err := f.ConsoleLocale("console1", 7, "lea", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	fl, err := f.Ouvrir(t.Context(), agentproto.OuvrirFlux{Canal: 1, Type: "console", Port: "console1"})
	if err != nil {
		t.Fatalf("flux du hub à côté de la console locale : %v", err)
	}
	if _, err := f.ConsoleLocale("console9", 7, "lea", 80, 24); !errors.Is(err, ErrPortInconnu) {
		t.Errorf("port inconnu : %v", err)
	}
	if _, err := local.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8)
	maitre.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := maitre.Read(b); err != nil || string(b[:n]) != "x" {
		t.Fatalf("lu %q %v", b[:n], err)
	}
	local.Close()
	fl.Close()
	if casts, _ := filepath.Glob(filepath.Join(etatDir, DossierSessions, "*.cast")); len(casts) != 1 {
		t.Errorf("enregistrements : %v", casts)
	}
}

func TestEnregistrementBorne(t *testing.T) {
	avant := tailleMaxCast
	tailleMaxCast = 300
	defer func() { tailleMaxCast = avant }()
	dossier := t.TempDir()
	s, l, _ := salleTest(t, dossier)
	local, _ := s.entrer(false, 7, "lea", 80, 24)
	for i := range 20 {
		go l.emettre(t, strings.Repeat("x", 30)+string(rune('a'+i)))
		attendreSortie(t, local, string(rune('a'+i)))
	}
	local.Close()
	casts, _ := filepath.Glob(filepath.Join(dossier, DossierSessions, "*.cast"))
	st, err := os.Stat(casts[0])
	if err != nil || st.Size() > 300 {
		t.Fatalf("enregistrement de %d octets, 300 au plus : %v", st.Size(), err)
	}
	m, _ := lireMeta(strings.TrimSuffix(casts[0], ".cast") + ".json")
	if m.Octets != 20*31 || m.Fin == 0 {
		t.Errorf("méta %+v", m)
	}
}
