package agent

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// echeance bounds the wait for an event by the test binary's deadline (go
// test -timeout) rather than by a fixed duration, too short under -race
// on a loaded runner. The remaining tenth leaves a readable failure and
// time for cleanups.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// ouvrirPTY opens a pseudo-terminal and returns its master side and the
// path of its slave, which plays the role of the serial port.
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
