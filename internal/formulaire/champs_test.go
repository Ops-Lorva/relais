package formulaire

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/manifeste"
)

// lire reads a test relais.yaml.
func lire(t *testing.T, y string) manifeste.Manifeste {
	t.Helper()
	m, err := manifeste.Lire([]byte("nom: Essai\npublic: technicien\nexecutable: run.sh\n" + y))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// champ returns field id, or fails.
func champ(t *testing.T, champs []Champ, id string) Champ {
	t.Helper()
	for _, c := range champs {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("champ %s absent de %+v", id, champs)
	return Champ{}
}

// absent fails if field id is present.
func absent(t *testing.T, champs []Champ, id string) {
	t.Helper()
	for _, c := range champs {
		if c.ID == id {
			t.Fatalf("champ %s présent : %+v", id, c)
		}
	}
}

func TestConstruireRecopieLeManifeste(t *testing.T) {
	m := lire(t, `parametres:
  - id: nom
    type: texte
    libelle: Nom de l'équipement
    aide: Une ligne
    requis: true
    motif: "[a-z]+"
    defaut: sw1
  - id: mode
    type: choix
    options: [acces, trunk]
  - id: sans_libelle
    type: nombre
    min: 1
    max: 10
`)
	champs := Construire(m, Contexte{})
	if len(champs) != 3 {
		t.Fatalf("%d champs, 3 attendus : %+v", len(champs), champs)
	}
	n := champ(t, champs, "nom")
	if n.Type != "texte" || n.Libelle != "Nom de l'équipement" || n.Aide != "Une ligne" || !n.Requis || n.Motif != "[a-z]+" || n.Defaut != "sw1" {
		t.Errorf("nom : %+v", n)
	}
	mode := champ(t, champs, "mode")
	if len(mode.Options) != 2 || mode.Options[0] != (Option{Valeur: "acces", Libelle: "acces"}) {
		t.Errorf("options : %+v", mode.Options)
	}
	s := champ(t, champs, "sans_libelle")
	if s.Libelle != "sans_libelle" || s.Min == nil || *s.Min != 1 || s.Max == nil || *s.Max != 10 {
		t.Errorf("sans libellé : %+v", s)
	}
}

func TestListesDuContexte(t *testing.T) {
	m := lire(t, `parametres:
  - id: acces
    type: identifiant
  - id: image
    type: fichier
    filtre: ios
  - id: ports
    type: choix
    source: script
    multiple: true
`)
	idts := []Option{{Valeur: "7", Libelle: "Port 1"}, {Valeur: "3", Libelle: "Global"}}
	fics := []Option{{Valeur: "12", Libelle: "c2960.bin"}}
	ports := []Option{{Valeur: "Gi0/1", Libelle: "Gi0/1"}}
	champs := Construire(m, Contexte{Identifiants: idts, Fichiers: fics, Listes: map[string][]Option{"ports": ports}})
	a := champ(t, champs, "acces")
	if len(a.Options) != 2 || a.Defaut != "7" {
		t.Errorf("identifiant : le plus précis (premier) proposé par défaut : %+v", a)
	}
	if f := champ(t, champs, "image"); len(f.Options) != 1 || f.Filtre != "ios" {
		t.Errorf("fichier : %+v", f)
	}
	if p := champ(t, champs, "ports"); len(p.Options) != 1 || p.Source != "script" || !p.Multiple {
		t.Errorf("source script : %+v", p)
	}
}

func TestPortUnique(t *testing.T) {
	m := lire(t, "parametres:\n  - id: port\n    type: port_console\n")
	un := []Option{{Valeur: "console1", Libelle: "Console 1"}}
	if c := champ(t, Construire(m, Contexte{Ports: un}), "port"); c.Defaut != "console1" || len(c.Options) != 1 {
		t.Errorf("un seul port : choisi d'office : %+v", c)
	}
	// Posted without a value (field hidden on screen), the only port is
	// taken.
	v, errs := Valider(Construire(m, Contexte{Ports: un}), nil)
	if len(errs) != 0 || v["port"] != "console1" {
		t.Errorf("port unique non pris : %v %v", v, errs)
	}
	deux := append(un, Option{Valeur: "console2", Libelle: "Console 2"})
	if c := champ(t, Construire(m, Contexte{Ports: deux}), "port"); c.Defaut != nil {
		t.Errorf("deux ports : aucun choisi d'office : %+v", c)
	}
}

func TestConnexionSelonBesoin(t *testing.T) {
	ports := []Option{{Valeur: "console1", Libelle: "Console 1"}}
	adresses := []Option{{Valeur: "ssh:192.0.2.1", Libelle: "sw1", Groupe: "Équipements"}}
	c := Contexte{Ports: ports, Connexions: adresses}

	// equipement: ports and addresses.
	eq := champ(t, Construire(lire(t, "besoin: [equipement]\n"), c), ChampConnexion)
	if !eq.Requis || len(eq.Options) != 2 || eq.Options[0].Valeur != "console:console1" || eq.Options[1].Valeur != "ssh:192.0.2.1" {
		t.Errorf("equipement : %+v", eq)
	}
	// console: ports only.
	co := champ(t, Construire(lire(t, "besoin: [console]\n"), c), ChampConnexion)
	if len(co.Options) != 1 || co.Options[0].Valeur != "console:console1" || co.Defaut != "console:console1" {
		t.Errorf("console : %+v", co)
	}
	// reseau, aucun: no field.
	absent(t, Construire(lire(t, "besoin: [reseau]\n"), c), ChampConnexion)
	absent(t, Construire(lire(t, "besoin: [aucun]\n"), c), ChampConnexion)

	// equipement: a new address is allowed, checked.
	v, errs := Valider([]Champ{eq}, map[string][]string{ChampConnexion: {"telnet:198.51.100.7"}})
	if len(errs) != 0 || v[ChampConnexion] != "telnet:198.51.100.7" {
		t.Errorf("adresse nouvelle : %v %v", v, errs)
	}
	v, errs = Valider([]Champ{eq}, map[string][]string{ChampConnexion: {"198.51.100.7"}})
	if len(errs) != 0 || v[ChampConnexion] != "ssh:198.51.100.7" {
		t.Errorf("adresse seule : SSH attendu : %v %v", v, errs)
	}
	for _, faux := range []string{"ssh:pas une adresse", "console:console9", "ftp:192.0.2.1"} {
		if _, errs := Valider([]Champ{eq}, map[string][]string{ChampConnexion: {faux}}); errs[ChampConnexion] == "" {
			t.Errorf("connexion %q acceptée", faux)
		}
	}
	// console: no address.
	if _, errs := Valider([]Champ{co}, map[string][]string{ChampConnexion: {"ssh:192.0.2.1"}}); errs[ChampConnexion] == "" {
		t.Error("adresse acceptée pour un script console")
	}
}

func TestDestinationSiDepose(t *testing.T) {
	dest := []Option{{Valeur: "site", Libelle: "Dossier du site"}, {Valeur: "bibliotheque", Libelle: "Bibliothèque"}}
	c := Contexte{Destinations: dest, DestinationDefaut: "site"}
	// Without depose: true, no field (sober interfaces).
	absent(t, Construire(lire(t, ""), c), ChampDestination)
	m := lire(t, "depose: true\n")
	// depose: true but no known destination: no field.
	absent(t, Construire(m, Contexte{}), ChampDestination)

	d := champ(t, Construire(m, c), ChampDestination)
	if len(d.Options) != 2 || d.Defaut != "site" {
		t.Fatalf("destination : %+v", d)
	}
	v, errs := Valider([]Champ{d}, map[string][]string{ChampDestination: {"bibliotheque"}})
	if len(errs) != 0 || v[ChampDestination] != "bibliotheque" {
		t.Errorf("destination choisie : %v %v", v, errs)
	}
	v, errs = Valider([]Champ{d}, nil)
	if len(errs) != 0 || v[ChampDestination] != "site" {
		t.Errorf("destination par défaut : %v %v", v, errs)
	}
	if _, errs := Valider([]Champ{d}, map[string][]string{ChampDestination: {"dossier:99"}}); errs[ChampDestination] == "" {
		t.Error("destination hors liste acceptée")
	}
}

// TestListeVide: an empty list without free entry (outside technician
// mode) makes the form invalid; in technician mode, free entry is
// allowed.
func TestListeVide(t *testing.T) {
	m := lire(t, "parametres:\n  - id: vlan\n    type: choix\n    source: script\n")
	champs := Construire(m, Contexte{})
	if _, errs := Valider(champs, map[string][]string{"vlan": {"30"}}); errs["vlan"] != ErreurListeVide {
		t.Errorf("liste vide hors mode technicien : %v", errs)
	}
	champs = Construire(m, Contexte{ModeTechnicien: true})
	if v, errs := Valider(champs, map[string][]string{"vlan": {"30"}}); len(errs) != 0 || v["vlan"] != "30" {
		t.Errorf("saisie libre en mode technicien : %v %v", v, errs)
	}
}

// TestInterfaceDuBoitier: a "box interface" parameter becomes a list of
// the interfaces read on the box (name — addresses), validated against
// it; empty allowed if it is not required. Unknown interfaces (box
// offline, old agent): the free entry of before.
func TestInterfaceDuBoitier(t *testing.T) {
	m := lire(t, `parametres:
  - id: iface
    type: interface
    boitier: true
    multiple: true
`)
	l := []Option{OptionInterface("eth0", []string{"192.168.1.20/24", "10.0.0.2/8"}), OptionInterface("wlan0", nil)}
	if l[0] != (Option{Valeur: "eth0", Libelle: "eth0 — 192.168.1.20/24, 10.0.0.2/8"}) || l[1] != (Option{Valeur: "wlan0", Libelle: "wlan0"}) {
		t.Fatalf("options : %+v", l)
	}
	champs := Construire(m, Contexte{InterfacesBoitier: l})
	c := champ(t, champs, "iface")
	if c.Source != SourceBoitier || len(c.Options) != 2 || !c.Multiple || c.Libre {
		t.Fatalf("champ : %+v", c)
	}
	if ok, errs := Valider(champs, map[string][]string{"iface": {"eth0", "wlan0"}}); len(errs) > 0 || ok["iface"] != "eth0 wlan0" {
		t.Errorf("deux interfaces : %v %v", ok, errs)
	}
	if _, errs := Valider(champs, map[string][]string{"iface": {"eth9"}}); errs["iface"] != ErreurChoix {
		t.Errorf("interface inconnue : %v", errs)
	}
	if ok, errs := Valider(champs, map[string][]string{}); len(errs) > 0 || ok["iface"] != "" {
		t.Errorf("vide : %v %v", ok, errs)
	}
	// Unknown interfaces: text field validated as before.
	c = champ(t, Construire(m, Contexte{}), "iface")
	if c.Source != "" || c.Options != nil || c.Type != "interface" {
		t.Errorf("repli : %+v", c)
	}
}
