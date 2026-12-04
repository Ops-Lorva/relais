package aide

import (
	"fmt"
	"net"
	"sync"
	"time"
)

// Telnet, RFC 854 minimal : seules les options echo (RFC 857, côté
// équipement) et suppress-go-ahead (RFC 858, des deux côtés) sont
// acceptées ; toute autre est refusée, les sous-négociations ignorées.
const (
	iac  = 255
	dont = 254
	do   = 253
	wont = 252
	will = 251
	sb   = 250
	se   = 240
	nop  = 241

	optEcho = 1
	optSGA  = 3
)

// telnet est un lien telnet : Read rend les données, sans les commandes ;
// les réponses aux négociations partent dans l'ordre, avant les données
// écrites ensuite.
type telnet struct {
	c      net.Conn
	envois chan envoiTelnet
	ferme  chan struct{}
	once   sync.Once

	// Lecture (un seul lecteur).
	etat    int  // 0 données, 1 après IAC, 2 attente d'option, 3 sous-négociation, 4 IAC en sous-négociation
	verbe   byte // WILL, WONT, DO ou DONT en cours
	apresCR bool
	buf     []byte
	distant map[byte]bool // options actives côté équipement (WILL accepté)
	local   map[byte]bool // options actives de notre côté (DO accepté)
}

type envoiTelnet struct {
	b    []byte
	fait chan error
}

func nouveauTelnet(c net.Conn) *telnet {
	t := &telnet{c: c, envois: make(chan envoiTelnet, 64), ferme: make(chan struct{}), buf: make([]byte, 4096),
		distant: map[byte]bool{}, local: map[byte]bool{}}
	go t.ecrire()
	return t
}

func (t *telnet) ecrire() {
	for {
		select {
		case e := <-t.envois:
			_, err := t.c.Write(e.b)
			if e.fait != nil {
				e.fait <- err
			}
		case <-t.ferme:
			return
		}
	}
}

func (t *telnet) envoyer(b []byte, attendre bool) error {
	e := envoiTelnet{b: b}
	if attendre {
		e.fait = make(chan error, 1)
	}
	select {
	case t.envois <- e:
	case <-t.ferme:
		return net.ErrClosed
	}
	if !attendre {
		return nil
	}
	select {
	case err := <-e.fait:
		return err
	case <-t.ferme:
		return net.ErrClosed
	}
}

// Write double IAC.
func (t *telnet) Write(b []byte) (int, error) {
	o := make([]byte, 0, len(b))
	for _, c := range b {
		o = append(o, c)
		if c == iac {
			o = append(o, iac)
		}
	}
	if err := t.envoyer(o, true); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (t *telnet) Close() error {
	t.once.Do(func() { close(t.ferme) })
	return t.c.Close()
}

// negocier répond à IAC verbe opt.
func (t *telnet) negocier(verbe, opt byte) {
	repondre := func(v byte) { t.envoyer([]byte{iac, v, opt}, false) }
	switch verbe {
	case will:
		if opt == optEcho || opt == optSGA {
			if !t.distant[opt] {
				t.distant[opt] = true
				repondre(do)
			}
		} else {
			repondre(dont)
		}
	case wont:
		if t.distant[opt] {
			t.distant[opt] = false
			repondre(dont)
		}
	case do:
		if opt == optSGA {
			if !t.local[opt] {
				t.local[opt] = true
				repondre(will)
			}
		} else {
			repondre(wont)
		}
	case dont:
		if t.local[opt] {
			t.local[opt] = false
			repondre(wont)
		}
	}
}

func (t *telnet) Read(b []byte) (int, error) {
	for {
		n, err := t.c.Read(t.buf[:min(len(t.buf), len(b))])
		k := 0
		for _, c := range t.buf[:n] {
			switch t.etat {
			case 0:
				switch {
				case c == iac:
					t.etat = 1
				case c == 0 && t.apresCR:
					t.apresCR = false
				default:
					t.apresCR = c == '\r'
					b[k] = c
					k++
				}
			case 1:
				switch c {
				case iac:
					b[k] = iac
					k++
					t.etat = 0
				case will, wont, do, dont:
					t.verbe, t.etat = c, 2
				case sb:
					t.etat = 3
				default: // NOP, GA, AYT…
					t.etat = 0
				}
			case 2:
				t.negocier(t.verbe, c)
				t.etat = 0
			case 3:
				if c == iac {
					t.etat = 4
				}
			case 4:
				if c == se {
					t.etat = 0
				} else {
					t.etat = 3
				}
			}
		}
		if k > 0 || err != nil {
			return k, err
		}
	}
}

// avecPort ajoute port à adresse qui n'en a pas (IPv6 entre crochets ou
// nue).
func avecPort(adresse, port string) string {
	if _, _, err := net.SplitHostPort(adresse); err == nil {
		return adresse
	}
	if len(adresse) > 1 && adresse[0] == '[' && adresse[len(adresse)-1] == ']' {
		adresse = adresse[1 : len(adresse)-1]
	}
	return net.JoinHostPort(adresse, port)
}

// ouvrirTelnet ouvre une session telnet vers adresse (port 23 par défaut).
func ouvrirTelnet(adresse string, delai time.Duration) (*session, error) {
	c, err := net.DialTimeout("tcp", avecPort(adresse, "23"), delai)
	if err != nil {
		return nil, fmt.Errorf("telnet %s : %w", adresse, err)
	}
	return nouvelleSession("telnet", nouveauTelnet(c)), nil
}
