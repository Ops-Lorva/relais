package connexions

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// lecteurTest rend un lecteur dont l'horloge est *quand et dont les
// écritures sont notées dans *notes (sans base).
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

// TestLecteurInvite : le nom de la dernière ligne, si elle est une
// invite, même coupée entre deux lectures ; rien derrière une demande
// d'identifiant ni sur une ligne de sortie ; au plus une écriture par
// minute, et seulement si le nom change ; 512 octets gardés.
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
	// Moins d'une minute après : rien ; une minute après : le dernier nom.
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
	// Sortie longue, invite hostile, texte après l'invite : rien.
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

// TestLecteurDebit : 10 000 invites par seconde, chaque fois d'un autre
// nom, ne donnent qu'une écriture par minute.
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

// TestLecteurUneEcritureALaFois : pendant qu'une écriture traîne, aucune
// autre n'est lancée ; la lecture du flux n'attend jamais la base.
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
