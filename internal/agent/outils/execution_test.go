package outils

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

// fauxExec répond aux commandes courtes (dumpcap -d).
type fauxExec struct {
	mu     sync.Mutex
	appels [][]string
	refus  string // une commande dont un argument contient refus échoue
	// muet : une commande dont un argument contient muet réussit sans rien
	// écrire, comme dumpcap -d (4.4) sur un filtre invalide.
	muet string
}

func (f *fauxExec) Lancer(_ context.Context, nom string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appels = append(f.appels, append([]string{nom}, args...))
	for _, a := range args {
		if f.refus != "" && strings.Contains(a, f.refus) {
			return nil, fmt.Errorf("%s : filtre refusé", nom)
		}
		if f.muet != "" && strings.Contains(a, f.muet) {
			return nil, nil
		}
	}
	return []byte("(000) ret      #262144\n"), nil
}

func (f *fauxExec) nombre() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.appels)
}

// fauxFlux joue des commandes longues : il rend les lignes prévues pour la
// commande puis, si bloquer, attend Interrompre.
type fauxFlux struct {
	mu      sync.Mutex
	appels  [][]string
	lignes  map[string][]string
	bloquer bool
}

func (f *fauxFlux) Demarrer(ctx context.Context, sortie func(string), nom string, args ...string) (Processus, error) {
	f.mu.Lock()
	f.appels = append(f.appels, append([]string{nom}, args...))
	lignes, bloquer := f.lignes[nom], f.bloquer
	f.mu.Unlock()
	p := &fauxProcessus{fin: make(chan struct{}), stop: make(chan struct{})}
	go func() {
		defer close(p.fin)
		for _, l := range lignes {
			sortie(l)
		}
		if bloquer {
			select {
			case <-p.stop:
			case <-ctx.Done():
			}
		}
	}()
	return p, nil
}

func (f *fauxFlux) nombre() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.appels)
}

func (f *fauxFlux) dernier() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.appels) == 0 {
		return nil
	}
	return f.appels[len(f.appels)-1]
}

type fauxProcessus struct {
	fin, stop chan struct{}
	une       sync.Once
}

func (p *fauxProcessus) Interrompre() error {
	p.une.Do(func() { close(p.stop) })
	return nil
}
func (p *fauxProcessus) Attendre() error { <-p.fin; return nil }

// essai rend des outils sur un dossier temporaire, avec eth0 et wlan0,
// le réseau 192.0.2.0/24 et 90 % de place libre.
func essai(t *testing.T) (*lanceur, *fauxExec, *fauxFlux) {
	t.Helper()
	x := &fauxExec{}
	f := &fauxFlux{lignes: map[string][]string{}}
	o := nouveau(t.TempDir(), x, f)
	o.interfaces = func() ([]string, error) {
		return []string{"lo", "eth0", "eth0.20", "wlan0", "relais0", "wg0", "tun0"}, nil
	}
	o.routes = func() (bool, []netip.Prefix) { return false, nil }
	o.mdns = func(context.Context, []netip.Addr) map[netip.Addr]identiteMDNS { return nil }
	o.reseaux = func() ([]netip.Prefix, error) {
		return []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("203.0.113.0/22")}, nil
	}
	o.placeLibre = func(string) (uint64, uint64, error) { return 90, 100, nil }
	o.serveursDNS = func() []string { return []string{"192.0.2.53"} }
	return o, x, f
}

// attendre suit id jusqu'au bout et rend les lignes et le résultat.
func attendre(t *testing.T, o Outils, id string) ([]string, Resultat) {
	t.Helper()
	lignes, resultat, err := o.Suivre(id)
	if err != nil {
		t.Fatal(err)
	}
	var vues []string
	delai := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lignes:
			if !ok {
				return vues, resultat()
			}
			vues = append(vues, l)
		case <-delai:
			t.Fatalf("%s ne finit pas (%v)", id, vues)
		}
	}
}

func TestSuivreInconnu(t *testing.T) {
	o, _, _ := essai(t)
	if _, _, err := o.Suivre("rien"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("%v", err)
	}
	if err := o.Arreter("rien"); !errors.Is(err, ErrInconnu) {
		t.Fatalf("%v", err)
	}
}

func TestExecuteurSansFlux(t *testing.T) {
	// Un Executeur simple sert aussi : sa sortie arrive d'un bloc à la fin.
	x := sortieFixe("ligne 1\nligne 2\n")
	o := nouveau(t.TempDir(), x, nil)
	id, err := o.Ping(context.Background(), "192.0.2.1", 2)
	if err != nil {
		t.Fatal(err)
	}
	vues, r := attendre(t, o, id)
	if strings.Join(vues, "|") != "ligne 1|ligne 2" || r.Fin == 0 || r.Erreur != "" {
		t.Fatalf("%v %+v", vues, r)
	}
}

type sortieFixe string

func (s sortieFixe) Lancer(context.Context, string, ...string) ([]byte, error) { return []byte(s), nil }

func TestSystemePingReel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_SYSTEME") != "1" {
		t.Skip("RELAIS_TEST_SYSTEME=1 pour lancer ping sur ce système")
	}
	o := Nouveau(t.TempDir(), systeme.ExecuteurSysteme{})
	id, err := o.Ping(context.Background(), "127.0.0.1", 2)
	if err != nil {
		t.Fatal(err)
	}
	vues, r := attendre(t, o, id)
	if len(vues) < 3 || r.Erreur != "" {
		t.Fatalf("%v %+v", vues, r)
	}
}
