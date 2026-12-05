package fenetres

import (
	"net/netip"
	"strconv"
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

// TestDepotSansAdresseRetenu (recette v1) : sur une console, un dépôt
// admis avant que le script n'annonce l'adresse de l'équipement est
// retenu jusqu'à la fin de l'exécution. Venu d'une autre adresse que
// celles annoncées ensuite, c'est un intrus : rien n'est gardé, la fin
// le dit. Venu de l'équipement, ou sans annonce, il part si l'exécution
// réussit, jamais si elle échoue.
func TestDepotSansAdresseRetenu(t *testing.T) {
	type verdict struct {
		r      Retenu
		garder bool
	}
	cas := []struct {
		nom     string
		annonce []netip.Addr
		reussie bool
		intrus  bool
		garder  bool
	}{
		{"intrus puis annonce", []netip.Addr{switch1}, true, true, false},
		{"équipement puis annonce", []netip.Addr{autre, switch1}, true, false, true},
		{"sans annonce, réussie", nil, true, false, true},
		{"sans annonce, échouée", nil, false, false, false},
	}
	for _, c := range cas {
		f := Nouvelles()
		var vus []verdict
		f.SurRetenus(func(r Retenu, garder bool) { vus = append(vus, verdict{r, garder}) })
		f.Ouvrir("l-7", "console:console1", t0)
		a, ok := f.AdmettreDepot(autre, t0.Add(time.Second))
		if !ok || a.ID != "l-7" || !a.SansAdresse {
			t.Fatalf("%s : admission %+v %v", c.nom, a, ok)
		}
		f.Retenir("l-7", "sw-running.cfg", autre)
		for _, x := range c.annonce {
			f.Ajouter("l-7", x)
		}
		if a, ok := f.AdmettreDepot(switch1, t0.Add(2*time.Second)); len(c.annonce) > 0 && (!ok || a.SansAdresse) {
			t.Fatalf("%s : équipement annoncé : %+v %v", c.nom, a, ok)
		}
		f.Fermer("l-7")
		intrus := f.Conclure("l-7", c.reussie)
		if intrus.IsValid() != c.intrus || (c.intrus && intrus != autre) {
			t.Errorf("%s : intrus %v", c.nom, intrus)
		}
		if len(vus) != 1 || vus[0].garder != c.garder || vus[0].r != (Retenu{Execution: "l-7", Nom: "sw-running.cfg", Source: autre}) {
			t.Errorf("%s : verdicts %+v", c.nom, vus)
		}
		if f.Conclure("l-7", true).IsValid() || len(vus) != 1 {
			t.Errorf("%s : conclue deux fois", c.nom)
		}
	}
	// Sans dépôt ni fenêtre : rien.
	var nul *Fenetres
	nul.Retenir("x", "y", autre)
	if nul.Conclure("x", true).IsValid() {
		t.Fatal("registre nul")
	}
	// Adresse connue dès l'ouverture (SSH) : jamais sans adresse.
	f := Nouvelles()
	f.Ouvrir("h-8", "ssh:192.168.1.10", t0)
	if a, ok := f.AdmettreDepot(switch1, t0); !ok || a.SansAdresse {
		t.Fatalf("SSH : %+v %v", a, ok)
	}
}

// TestConclureBorne : des fenêtres fermées jamais conclues ne
// s'accumulent pas ; leurs dépôts retenus ne sont jamais gardés.
func TestConclureBorne(t *testing.T) {
	f := Nouvelles()
	var gardes, ecartes int
	f.SurRetenus(func(_ Retenu, garder bool) {
		if garder {
			gardes++
		} else {
			ecartes++
		}
	})
	for i := range 3 * fermeesMax {
		id := "l-" + strconv.Itoa(i)
		f.Ouvrir(id, "", t0)
		f.AdmettreDepot(switch1, t0)
		f.Retenir(id, "d", switch1)
		f.Fermer(id)
	}
	if len(f.fermees) > fermeesMax || gardes != 0 || ecartes != 2*fermeesMax {
		t.Fatalf("%d fermées, %d gardés, %d écartés", len(f.fermees), gardes, ecartes)
	}
}
