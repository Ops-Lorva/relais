package agent

import (
	"strings"
	"testing"
	"time"
)

// TestShellToucheCtrl : les octets de contrôle passent tels quels jusqu'au
// pseudo-terminal. Ctrl+C (0x03) interrompt la commande au premier plan
// (isig, terminal de contrôle, SIGINT non ignoré) ; Ctrl+O (0x0f) et Ctrl+X
// (0x18), ceux de nano, arrivent au programme qui lit le terminal.
func TestShellToucheCtrl(t *testing.T) {
	f, _ := fournisseurShell(t)
	fl := ouvrirShell(t, f, 80, 24)
	l := lire(fl)
	commande(t, fl, l, "true")

	l.tout.Reset()
	debut := time.Now()
	if _, err := fl.Write([]byte("sleep 30; echo FINI-$((1+1))\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := fl.Write([]byte{0x03}); err != nil {
		t.Fatal(err)
	}
	sortie := commande(t, fl, l, "echo apres")
	if strings.Contains(sortie, "FINI-2") || time.Since(debut) > 20*time.Second {
		t.Fatalf("Ctrl+C n'a pas interrompu sleep : %q", sortie)
	}

	// cat -v montre chaque octet de contrôle reçu : ^O, ^X.
	l.tout.Reset()
	if _, err := fl.Write([]byte("cat -v\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := fl.Write([]byte("A\x0fB\x18C\n\x04")); err != nil {
		t.Fatal(err)
	}
	l.attendre(t, "A^OB^XC")
}
