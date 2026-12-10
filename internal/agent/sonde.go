package agent

import (
	"io"
	"time"
)

// vitessesEssayees: order of the attempts when the speed is not known.
var vitessesEssayees = []int{9600, 115200, 19200, 38400, 57600}

// attenteVitesse: listening after the carriage return, at each speed.
var attenteVitesse = 1500 * time.Millisecond

// TrouverVitesse looks for a console's speed: a carriage return at each
// speed (the known speed first, then 9600, 115200, 19200, 38400, 57600),
// until a printable response. ouvrir opens the port at a speed; libre is
// consulted before each attempt and stops everything as soon as someone
// is in a session. Returns false if nothing answered readably.
func TrouverVitesse(ouvrir func(vitesse int) (io.ReadWriteCloser, error), libre func() bool, connue int) (int, bool) {
	v, _, ok := trouverVitesse(ouvrir, libre, connue)
	return v, ok
}

// trouverVitesse is TrouverVitesse, which also returns the text received
// at the selected speed (4 KiB at most): the probe reads the prompt in it.
func trouverVitesse(ouvrir func(vitesse int) (io.ReadWriteCloser, error), libre func() bool, connue int) (int, []byte, bool) {
	ordre := vitessesEssayees
	if connue != 0 {
		ordre = []int{connue}
		for _, v := range vitessesEssayees {
			if v != connue {
				ordre = append(ordre, v)
			}
		}
	}
	for _, v := range ordre {
		if !libre() {
			return 0, nil, false
		}
		rw, err := ouvrir(v)
		if err != nil {
			return 0, nil, false
		}
		recu := ecouter(rw, attenteVitesse)
		rw.Close()
		if Imprimable(recu) {
			return v, recu, true
		}
	}
	return 0, nil, false
}

// ecouter writes "\r" and returns what comes back during attente (4 KiB
// at most).
func ecouter(rw io.ReadWriter, attente time.Duration) []byte {
	if _, err := rw.Write([]byte("\r")); err != nil {
		return nil
	}
	var recu []byte
	buf := make([]byte, 256)
	if d, ok := rw.(interface{ SetReadDeadline(time.Time) error }); ok {
		if d.SetReadDeadline(time.Now().Add(attente)) != nil {
			return nil
		}
		defer d.SetReadDeadline(time.Time{})
		for len(recu) < 4096 {
			n, err := rw.Read(buf)
			recu = append(recu, buf[:n]...)
			if err != nil {
				break
			}
		}
		return recu
	}
	fin := time.After(attente)
	morceaux := make(chan []byte)
	go func() {
		defer close(morceaux)
		for {
			n, err := rw.Read(buf)
			if n > 0 {
				morceaux <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	for len(recu) < 4096 {
		select {
		case m, ok := <-morceaux:
			if !ok {
				return recu
			}
			recu = append(recu, m...)
		case <-fin:
			// The read in progress ends when the port is closed.
			go func() {
				for range morceaux {
				}
			}()
			return recu
		}
	}
	go func() {
		for range morceaux {
		}
	}()
	return recu
}

// Imprimable says whether a response is text: at least one visible
// character, and at least nine bytes out of ten printable ASCII or
// whitespace. At the wrong speed, a console mostly returns garbage bytes.
func Imprimable(b []byte) bool {
	visibles, lisibles := 0, 0
	for _, c := range b {
		switch {
		case c > 0x20 && c < 0x7f:
			visibles++
			lisibles++
		case c == ' ' || c == '\r' || c == '\n' || c == '\t':
			lisibles++
		}
	}
	return visibles > 0 && lisibles*10 >= len(b)*9
}
