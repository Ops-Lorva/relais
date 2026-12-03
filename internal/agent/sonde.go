package agent

import (
	"io"
	"time"
)

// Sonder écrit "\r" et dit si au moins un octet revient avant attente.
func Sonder(rw io.ReadWriter, attente time.Duration) bool {
	if _, err := rw.Write([]byte("\r")); err != nil {
		return false
	}
	if d, ok := rw.(interface{ SetReadDeadline(time.Time) error }); ok {
		if err := d.SetReadDeadline(time.Now().Add(attente)); err != nil {
			return false
		}
		defer d.SetReadDeadline(time.Time{})
		buf := make([]byte, 256)
		n, _ := rw.Read(buf)
		return n > 0
	}
	recu := make(chan bool, 1)
	go func() {
		buf := make([]byte, 256)
		n, _ := rw.Read(buf)
		recu <- n > 0
	}()
	select {
	case ok := <-recu:
		return ok
	case <-time.After(attente):
		return false
	}
}
