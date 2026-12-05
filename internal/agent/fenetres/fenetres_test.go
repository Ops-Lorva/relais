package fenetres

import (
	"net/netip"
	"testing"
	"time"
)

var (
	t0      = time.Unix(1796227200, 0)
	switch1 = netip.MustParseAddr("192.168.1.10")
	autre   = netip.MustParseAddr("192.168.1.66")
)

// TestHorsFenetre : sans action en cours, aucun dépôt.
func TestHorsFenetre(t *testing.T) {
	f := Nouvelles()
	if _, ok := f.Admettre(switch1, t0); ok {
		t.Fatal("dépôt admis sans fenêtre")
	}
	var nul *Fenetres
	if _, ok := nul.Admettre(switch1, t0); ok {
		t.Fatal("dépôt admis sans registre")
	}
}

// TestAdresseConnue : une exécution SSH admet sa cible seulement, autant
// de dépôts qu'il faut, jusqu'à sa fin.
func TestAdresseConnue(t *testing.T) {
	f := Nouvelles()
	f.Ouvrir("h-1", "ssh:192.168.1.10", t0)
	for i := 0; i < 3; i++ {
		if id, ok := f.Admettre(switch1, t0.Add(time.Hour)); !ok || id != "h-1" {
			t.Fatalf("dépôt %d de la cible : %q %v", i, id, ok)
		}
	}
	if _, ok := f.Admettre(autre, t0); ok {
		t.Fatal("dépôt d'une autre adresse admis")
	}
	f.Fermer("h-1")
	if _, ok := f.Admettre(switch1, t0); ok {
		t.Fatal("dépôt admis après la fin de l'exécution")
	}
}

// TestAdresseDonneeParLeScript : sur une console, l'adresse lue sur
// l'équipement et passée à relais_ip_vers ouvre la fenêtre pour elle.
func TestAdresseDonneeParLeScript(t *testing.T) {
	f := Nouvelles()
	f.Ouvrir("h-2", "console:console1", t0)
	f.Ajouter("h-2", switch1)
	if _, ok := f.Admettre(autre, t0); ok {
		t.Fatal("adresse connue : une autre admise")
	}
	for i := 0; i < 2; i++ {
		if id, ok := f.Admettre(switch1, t0.Add(time.Hour)); !ok || id != "h-2" {
			t.Fatalf("dépôt %d : %q %v", i, id, ok)
		}
	}
	f.Ajouter("inconnue", autre)
	if _, ok := f.Admettre(autre, t0); ok {
		t.Fatal("adresse ajoutée à une exécution inconnue")
	}
}

// TestConsoleSansAdresse : adresse inconnue, fenêtre courte, un seul
// dépôt.
func TestConsoleSansAdresse(t *testing.T) {
	f := Nouvelles()
	f.Ouvrir("l-3", "console:console1", t0)
	if _, ok := f.Admettre(autre, t0.Add(DureeSansAdresse)); ok {
		t.Fatal("dépôt admis après la fenêtre courte")
	}
	if id, ok := f.Admettre(switch1, t0.Add(time.Minute)); !ok || id != "l-3" {
		t.Fatalf("premier dépôt : %q %v", id, ok)
	}
	if _, ok := f.Admettre(switch1, t0.Add(2*time.Minute)); ok {
		t.Fatal("second dépôt admis sans adresse connue")
	}
	g := Nouvelles()
	g.Ouvrir("l-4", "", t0)
	if _, ok := g.Admettre(switch1, t0.Add(time.Minute)); !ok {
		t.Fatal("exécution sans connexion : premier dépôt refusé")
	}
}

// TestRendre : un dépôt sans adresse connue refusé ensuite (quota) est
// rendu à sa fenêtre, qui en admet un autre, un seul.
func TestRendre(t *testing.T) {
	f := Nouvelles()
	f.Ouvrir("l-6", "console:console1", t0)
	id, ok := f.Admettre(switch1, t0.Add(time.Minute))
	if !ok {
		t.Fatal("premier dépôt refusé")
	}
	f.Rendre(id)
	f.Rendre(id)
	f.Rendre("inconnue")
	if _, ok := f.Admettre(switch1, t0.Add(2*time.Minute)); !ok {
		t.Fatal("dépôt rendu non repris")
	}
	if _, ok := f.Admettre(switch1, t0.Add(3*time.Minute)); ok {
		t.Fatal("second dépôt admis sans adresse connue")
	}
	var nul *Fenetres
	nul.Rendre("l-6")
}

// TestBorne : les adresses ajoutées par une exécution sont bornées.
func TestBorne(t *testing.T) {
	f := Nouvelles()
	f.Ouvrir("h-5", "", t0)
	for i := 0; i < 1000; i++ {
		f.Ajouter("h-5", netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}))
	}
	if n := len(f.ouvertes["h-5"].sources); n > sourcesMax {
		t.Fatalf("%d adresses gardées", n)
	}
}
