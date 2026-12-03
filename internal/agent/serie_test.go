package agent

import (
	"io"
	"testing"
	"time"
)

func lireAuMoins(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	buf := make([]byte, 0, n)
	tmp := make([]byte, 64)
	for len(buf) < n {
		k, err := r.Read(tmp)
		if err != nil {
			t.Fatalf("lecture : %v (déjà lu %q)", err, buf)
		}
		buf = append(buf, tmp[:k]...)
	}
	return string(buf)
}

func TestSerieEchange(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Write([]byte("show ver\r")); err != nil {
		t.Fatal(err)
	}
	maitre.SetReadDeadline(time.Now().Add(echeance(t)))
	if got := lireAuMoins(t, maitre, 9); got != "show ver\r" {
		t.Fatalf("maître a lu %q", got)
	}
	if _, err := maitre.Write([]byte("SW#")); err != nil {
		t.Fatal(err)
	}
	s.SetReadDeadline(time.Now().Add(echeance(t)))
	if got := lireAuMoins(t, s, 3); got != "SW#" {
		t.Fatalf("agent a lu %q", got)
	}
	if err := s.Taille(132, 40); err != nil {
		t.Fatal(err)
	}
	if err := s.Break(); err != nil {
		t.Fatal(err)
	}
}

func TestSerieVitesseInconnue(t *testing.T) {
	_, esclave := ouvrirPTY(t)
	if _, err := OuvrirSerie(esclave, 12345); err == nil {
		t.Fatal("vitesse 12345 acceptée")
	}
}

func TestSondeRepond(t *testing.T) {
	maitre, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	go func() {
		buf := make([]byte, 16)
		maitre.SetReadDeadline(time.Now().Add(echeance(t)))
		if n, err := maitre.Read(buf); err == nil && n > 0 {
			maitre.Write([]byte("\r\nSW#"))
		}
	}()
	if !Sonder(s, echeance(t)) {
		t.Fatal("équipement muet")
	}
}

func TestSondeMuet(t *testing.T) {
	_, esclave := ouvrirPTY(t)
	s, err := OuvrirSerie(esclave, 9600)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	debut := time.Now()
	if Sonder(s, 300*time.Millisecond) {
		t.Fatal("réponse inventée")
	}
	if d := time.Since(debut); d > time.Second {
		t.Fatalf("sonde trop longue : %v", d)
	}
	// La sonde ne laisse pas d'échéance derrière elle.
	if _, err := s.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
}
