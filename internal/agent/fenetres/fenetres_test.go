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

// TestHorsFenetre: without an action in progress, no drop.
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

// TestAdresseConnue: an SSH execution admits its target only, as many
// drops as needed, until its end.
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

// TestAdresseDonneeParLeScript: on a console, the address read from the
// device and passed to relais_ip_vers opens the window for it.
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

// TestConsoleSansAdresse: unknown address, short window, a single drop.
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

// TestRendre: a drop without a known address refused afterwards (quota)
// is given back to its window, which admits another one, only one.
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

// TestBorne: the addresses added by an execution are bounded.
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

// TestDepotSansAdresseRetenu (v1 acceptance test): on a console, a drop
// admitted before the script announces the device's address is held
// until the end of the execution. Coming from an address other than
// those announced afterwards, it is an intruder: nothing is kept, the
// end says so. Coming from the device, or without an announcement, it
// goes out if the execution succeeds, never if it fails.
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
	// Without a drop or a window: nothing.
	var nul *Fenetres
	nul.Retenir("x", "y", autre)
	if nul.Conclure("x", true).IsValid() {
		t.Fatal("registre nul")
	}
	// Address known from the opening (SSH): never without an address.
	f := Nouvelles()
	f.Ouvrir("h-8", "ssh:192.168.1.10", t0)
	if a, ok := f.AdmettreDepot(switch1, t0); !ok || a.SansAdresse {
		t.Fatalf("SSH : %+v %v", a, ok)
	}
}

// TestConclureBorne: closed windows never concluded do not pile up;
// their held drops are never kept.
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

// TestTransfertFiniApresConclure: the script returns as soon as the
// device displays the end of the copy, sometimes before the TFTP server
// has recorded the drop (Retenir); the drop then follows the outcome of
// the execution, never discarded by default, and nothing stays pending.
func TestTransfertFiniApresConclure(t *testing.T) {
	cas := []struct {
		nom      string
		annonce  []netip.Addr
		reussie  bool
		garder   bool
		finAvant bool // Fermer before Conclure (the launcher forgets the execution)
	}{
		{"réussie", nil, true, true, false},
		{"réussie, fenêtre fermée", nil, true, true, true},
		{"échouée", nil, false, false, false},
		{"intrus", []netip.Addr{switch1}, true, false, false},
	}
	type verdict struct {
		r      Retenu
		garder bool
	}
	for _, c := range cas {
		f := Nouvelles()
		var vus []verdict
		f.SurRetenus(func(r Retenu, garder bool) { vus = append(vus, verdict{r, garder}) })
		f.Ouvrir("l-12", "console:console1", t0)
		if a, ok := f.AdmettreDepot(autre, t0.Add(time.Second)); !ok || !a.SansAdresse {
			t.Fatalf("%s : admission %+v %v", c.nom, a, ok)
		}
		for _, x := range c.annonce {
			f.Ajouter("l-12", x)
		}
		if c.finAvant {
			f.Fermer("l-12")
		}
		if intrus := f.Conclure("l-12", c.reussie); intrus.IsValid() != (len(c.annonce) > 0) {
			t.Errorf("%s : intrus %v", c.nom, intrus)
		}
		if len(vus) != 0 {
			t.Fatalf("%s : verdict avant la fin du transfert %+v", c.nom, vus)
		}
		f.Retenir("l-12", "sw-confg.retenu", autre)
		if len(vus) != 1 || vus[0].garder != c.garder || vus[0].r != (Retenu{Execution: "l-12", Nom: "sw-confg.retenu", Source: autre}) {
			t.Errorf("%s : verdicts %+v", c.nom, vus)
		}
		if len(f.conclues) != 0 {
			t.Errorf("%s : exécution gardée après le transfert", c.nom)
		}
	}
	// Transfer interrupted, or refused by a quota, after the conclusion:
	// nothing to upload, nothing left behind.
	for _, fin := range []func(*Fenetres){
		func(f *Fenetres) { f.Abandonner("l-13") },
		func(f *Fenetres) { f.Rendre("l-13") },
	} {
		f := Nouvelles()
		appels := 0
		f.SurRetenus(func(Retenu, bool) { appels++ })
		f.Ouvrir("l-13", "", t0)
		f.AdmettreDepot(autre, t0)
		f.Conclure("l-13", true)
		fin(f)
		if appels != 0 || len(f.conclues) != 0 {
			t.Errorf("%d verdicts, %d exécutions gardées", appels, len(f.conclues))
		}
	}
	// Transfer finished before the conclusion: nothing expected afterwards.
	f := Nouvelles()
	f.Ouvrir("l-14", "", t0)
	f.AdmettreDepot(autre, t0)
	f.Retenir("l-14", "sw-confg.retenu", autre)
	f.Conclure("l-14", true)
	if len(f.conclues) != 0 {
		t.Error("exécution gardée sans transfert en cours")
	}
}
