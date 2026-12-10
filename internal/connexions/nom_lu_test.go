package connexions

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// lecteurTest returns a reader whose clock is *quand and whose writes are
// recorded in *notes (without a database).
func lecteurTest(quand *time.Time) (*Lecteur, func() []string) {
	l := NouveauLecteur(nil, 1, "console:console1")
	var mu sync.Mutex
	var notes []string
	l.maintenant = func() time.Time { return *quand }
	l.noter = func(ctx context.Context, boitierID int64, valeur, nom string) error {
		mu.Lock()
		defer mu.Unlock()
		notes = append(notes, fmt.Sprintf("%d %s %s", boitierID, valeur, nom))
		return nil
	}
	return l, func() []string {
		l.Attendre()
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), notes...)
	}
}

// TestLecteurInvite: the name of the last line, if it is a prompt, even
// cut between two reads; nothing behind a credential request nor on an
// output line; at most one write per minute, and only if the name
// changes; 512 bytes kept.
func TestLecteurInvite(t *testing.T) {
	quand := time.Unix(1796000000, 0)
	l, notes := lecteurTest(&quand)
	l.Lire([]byte("\r\nUser Access Verification\r\n\r\nUsername: "))
	l.Lire([]byte("admin\r\nPassword: "))
	if n := notes(); len(n) != 0 {
		t.Fatalf("noté derrière l'identifiant : %v", n)
	}
	l.Lire([]byte("\r\nsw-acc"))
	l.Lire([]byte("es-01>"))
	if n := notes(); len(n) != 1 || n[0] != "1 console:console1 sw-acces-01" {
		t.Fatalf("notes %v", n)
	}
	l.Lire([]byte("enable\r\nsw-acces-01#"))
	quand = quand.Add(2 * time.Minute)
	l.Lire([]byte("\r\nsw-acces-01(config)#"))
	if n := notes(); len(n) != 1 {
		t.Fatalf("même nom noté de nouveau : %v", n)
	}
	l.Lire([]byte("hostname sw-acces-02\r\nsw-acces-02(config)#"))
	if n := notes(); len(n) != 2 || n[1] != "1 console:console1 sw-acces-02" {
		t.Fatalf("nouveau nom : %v", n)
	}
	// Less than a minute later: nothing; a minute later: the last name.
	quand = quand.Add(30 * time.Second)
	l.Lire([]byte("hostname sw-acces-03\r\nsw-acces-03(config)#"))
	if n := notes(); len(n) != 2 {
		t.Fatalf("deux écritures dans la minute : %v", n)
	}
	quand = quand.Add(31 * time.Second)
	l.Lire([]byte("\r\nsw-acces-03(config)#"))
	if n := notes(); len(n) != 3 || n[2] != "1 console:console1 sw-acces-03" {
		t.Fatalf("après la minute : %v", n)
	}
	// Long output, hostile prompt, text after the prompt: nothing.
	quand = quand.Add(time.Hour)
	l.Lire([]byte(strings.Repeat("Gi1/0/1  connected  1  a-full a-1000\r\n", 200)))
	if len(l.fin) > TailleFinLue {
		t.Fatalf("%d octets gardés", len(l.fin))
	}
	l.Lire([]byte("\r\n<img src=x>#"))
	l.Lire([]byte("\r\nsw-acces-04# show"))
	if n := notes(); len(n) != 3 {
		t.Fatalf("noté à tort : %v", n)
	}
}

// TestLecteurDebit: 10,000 prompts per second, each time with another
// name, only give one write per minute.
func TestLecteurDebit(t *testing.T) {
	quand := time.Unix(1796000000, 0)
	l, notes := lecteurTest(&quand)
	for i := range 10000 {
		quand = quand.Add(100 * time.Microsecond)
		l.Lire([]byte(fmt.Sprintf("\r\nsw-%05d#", i)))
	}
	if n := notes(); len(n) != 1 || n[0] != "1 console:console1 sw-00000" {
		t.Fatalf("première seconde : %d écritures %v", len(n), n[:min(len(n), 3)])
	}
	for i := range 600000 {
		quand = quand.Add(100 * time.Microsecond)
		l.Lire([]byte(fmt.Sprintf("\r\nsw-%05d#", i%100000)))
	}
	if n := notes(); len(n) != 2 {
		t.Fatalf("une minute plus tard : %d écritures", len(n))
	}
}

// TestLecteurUneEcritureALaFois: while a write lingers, no other one is
// started; reading the stream never waits for the database.
func TestLecteurUneEcritureALaFois(t *testing.T) {
	quand := time.Unix(1796000000, 0)
	l := NouveauLecteur(nil, 1, "console:console1")
	l.maintenant = func() time.Time { return quand }
	bloque, appels := make(chan struct{}), make(chan string, 10)
	l.noter = func(ctx context.Context, boitierID int64, valeur, nom string) error {
		appels <- nom
		<-bloque
		return nil
	}
	l.Lire([]byte("\r\nsw-a#"))
	if nom := <-appels; nom != "sw-a" {
		t.Fatalf("noté %q", nom)
	}
	fini := make(chan struct{})
	go func() {
		quand = quand.Add(2 * time.Minute)
		l.Lire([]byte("\r\nsw-b#"))
		close(fini)
	}()
	select {
	case <-fini:
	case <-time.After(5 * time.Second):
		t.Fatal("Lire attend l'écriture")
	}
	close(bloque)
	l.Attendre()
	if len(appels) != 0 {
		t.Fatalf("seconde écriture lancée pendant la première : %q", <-appels)
	}
}
