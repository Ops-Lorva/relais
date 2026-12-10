package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// repondreTexte makes the PTY's console answer with texte at each
// carriage return, from one probe to the next: in between, with the
// slave closed, the master returns EIO.
func repondreTexte(t *testing.T, maitre *os.File, texte string) {
	t.Helper()
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := maitre.Read(buf)
			if errors.Is(err, os.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if bytes.Contains(buf[:n], []byte("\r")) {
				maitre.Write([]byte(texte))
			}
		}
	}()
}

// TestSondeLitLeNom: the probe returns the text received at the selected
// speed; the name read from the prompt is only reported once read by two
// probes in a row (a prompt scrolling by during a reboot does not give a
// transient name), and its arrival is a change to signal.
func TestSondeLitLeNom(t *testing.T) {
	ouvrir, _ := essaisVitesse(t, 115200)
	v, texte, ok := trouverVitesse(ouvrir, func() bool { return true }, 0)
	if !ok || v != 115200 || string(texte) != "\r\nsw-atelier>" {
		t.Fatalf("%d %q %v", v, texte, ok)
	}

	remplacerAttente(t)
	f, maitre, _ := banc(t)
	repondreTexte(t, maitre, "\r\nsw-acces-01>")
	f.sonder(context.Background())
	if p := portDe(t, f.Etat(), "console1"); !p.Repond || p.Vitesse != 9600 || p.Hostname != "" {
		t.Fatalf("première sonde : %+v", p)
	}
	if !f.sonder(context.Background()) {
		t.Fatal("nom lu sans changement signalé")
	}
	if p := portDe(t, f.Etat(), "console1"); p.Hostname != "sw-acces-01" {
		t.Fatalf("deuxième sonde : %+v", p)
	}
	if f.sonder(context.Background()) {
		t.Fatal("même nom signalé comme un changement")
	}
}

// TestSondeSansNomDerriereMotDePasse: a console that asks for a password
// answers, but gives no name.
func TestSondeSansNomDerriereMotDePasse(t *testing.T) {
	remplacerAttente(t)
	f, maitre, _ := banc(t)
	repondreTexte(t, maitre, "\r\n\r\nUser Access Verification\r\n\r\nPassword: ")
	f.sonder(context.Background())
	f.sonder(context.Background())
	if p := portDe(t, f.Etat(), "console1"); !p.Repond || p.Hostname != "" {
		t.Fatalf("port %+v", p)
	}
}
