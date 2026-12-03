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

// vitessesEssayees : ordre des essais quand la vitesse n'est pas connue.
var vitessesEssayees = []int{9600, 115200, 19200, 38400, 57600}

// attenteVitesse : écoute après le retour chariot, à chaque vitesse.
var attenteVitesse = 1500 * time.Millisecond

// TrouverVitesse cherche la vitesse d'une console : un retour chariot à
// chaque vitesse (la vitesse connue d'abord, puis 9600, 115200, 19200,
// 38400, 57600), jusqu'à une réponse imprimable. ouvrir ouvre le port à
// une vitesse ; libre est consulté avant chaque essai et arrête tout dès
// que quelqu'un est en session. Rend faux si rien n'a répondu lisiblement.
func TrouverVitesse(ouvrir func(vitesse int) (io.ReadWriteCloser, error), libre func() bool, connue int) (int, bool) {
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
			return 0, false
		}
		rw, err := ouvrir(v)
		if err != nil {
			return 0, false
		}
		ok := Imprimable(ecouter(rw, attenteVitesse))
		rw.Close()
		if ok {
			return v, true
		}
	}
	return 0, false
}

// ecouter écrit "\r" et rend ce qui revient pendant attente (4 Kio au plus).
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
			// La lecture en cours se termine à la fermeture du port.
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

// Imprimable dit si une réponse est du texte : au moins un caractère
// visible, et au moins neuf octets sur dix en ASCII imprimable ou blanc.
// À la mauvaise vitesse, une console rend surtout des octets incohérents.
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
