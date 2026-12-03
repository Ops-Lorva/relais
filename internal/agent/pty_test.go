package agent

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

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

// ouvrirPTY ouvre un pseudo-terminal et rend son côté maître et le chemin
// de son esclave, qui joue le rôle du port série.
func ouvrirPTY(t *testing.T) (*os.File, string) {
	t.Helper()
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("pas de pseudo-terminal : %v", err)
	}
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(fd)
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(fd)
		t.Fatal(err)
	}
	maitre := os.NewFile(uintptr(fd), "/dev/ptmx")
	t.Cleanup(func() { maitre.Close() })
	return maitre, fmt.Sprintf("/dev/pts/%d", n)
}
