package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// repondreTexte fait répondre la console du PTY par texte à chaque retour
// chariot, d'une sonde à l'autre : entre deux, l'esclave fermé, le maître
// rend EIO.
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

// TestSondeLitLeNom : la sonde rend le texte reçu à la vitesse retenue ;
// le nom lu sur l'invite n'est remonté qu'une fois lu par deux sondes de
// suite (une invite qui défile pendant un redémarrage ne donne pas de nom
// passager), et son arrivée est un changement à signaler.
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

// TestSondeSansNomDerriereMotDePasse : une console qui demande un mot de
// passe répond, mais ne donne aucun nom.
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
