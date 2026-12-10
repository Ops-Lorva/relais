package profils

import (
	"errors"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// profilDeBase is the valid profile of the agent's cases (nm.Traduire).
func profilDeBase() agentproto.Profil {
	return agentproto.Profil{
		Nom:        "p",
		Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24"}}},
		VLANs:      []agentproto.VLANProfil{{ID: 20, Parent: "eth0", Mode: "dhcp"}},
		Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
	}
}

// TestValidationCroisee passes each case to Valider (hub) and to
// nm.Traduire (agent): the hub refuses exactly what the agent would
// refuse. The hub does not import internal/agent/nm, which pulls in
// internal/agent/systeme: the rules are copied, this test keeps them in
// agreement.
func TestValidationCroisee(t *testing.T) {
	if err := Valider(profilDeBase()); err != nil {
		t.Fatalf("profil de base refusé : %v", err)
	}
	if _, err := nm.Traduire(profilDeBase(), nil); err != nil {
		t.Fatalf("profil de base refusé par l'agent : %v", err)
	}
	valides := map[string]func(p *agentproto.Profil){
		"cahier : trois adresses": func(p *agentproto.Profil) {
			p.Nom = "Clinique Nord"
			p.Interfaces[0].Adresses = []string{"192.0.2.3/24", "198.51.100.3/24", "203.0.113.3/16"}
			p.DNS = []string{"192.0.2.53"}
		},
		"VLAN multiples": func(p *agentproto.Profil) {
			p.Interfaces = []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "aucun"}, {Nom: "eth1", Mode: "dhcp"}}
			p.VLANs = []agentproto.VLANProfil{
				{ID: 20, Parent: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24", "192.0.2.11/24"}, MTU: 1496},
				{ID: 30, Parent: "eth0", Mode: "dhcp"},
				{ID: 30, Parent: "eth1", Mode: "fixe", Adresses: []string{"198.51.100.10/24"}},
			}
			p.Passerelle = nil
		},
		"routes et DNS": func(p *agentproto.Profil) {
			p.Interfaces = []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "dhcp"}, {Nom: "eth1", Mode: "fixe", Adresses: []string{"192.0.2.10/24"}}}
			p.VLANs = nil
			p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "192.0.2.254", Interface: "eth1"}, {Reseau: "203.0.113.0/24", Via: "192.0.2.253"}}
			p.Passerelle = &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth1"}
			p.DNS = []string{"192.0.2.53"}
		},
		"vitesse et duplex": func(p *agentproto.Profil) {
			p.Interfaces[0] = agentproto.InterfaceProfil{Nom: "eth0", Mode: "dhcp", Adresses: []string{"192.0.2.20/24"}, MTU: 1400, Vitesse: 100, Duplex: "full"}
			p.Passerelle.Interface = "eth0"
		},
	}
	for nom, modifier := range valides {
		p := profilDeBase()
		modifier(&p)
		if err := Valider(p); err != nil {
			t.Errorf("%s : refusé : %v", nom, err)
		}
		if _, err := nm.Traduire(p, nil); err != nil {
			t.Errorf("%s : refusé par l'agent : %v", nom, err)
		}
	}
	cas := map[string]func(p *agentproto.Profil){
		"nom vide":               func(p *agentproto.Profil) { p.Nom = "" },
		"nom avec retour":        func(p *agentproto.Profil) { p.Nom = "a\nb" },
		"nom trop long":          func(p *agentproto.Profil) { p.Nom = strings.Repeat("a", 49) },
		"sans interface":         func(p *agentproto.Profil) { p.Interfaces = nil; p.VLANs = nil; p.Passerelle = nil },
		"interface mal nommée":   func(p *agentproto.Profil) { p.Interfaces[0].Nom = "eth0;reboot" },
		"interface en double":    func(p *agentproto.Profil) { p.Interfaces = append(p.Interfaces, p.Interfaces[0]) },
		"mode inconnu":           func(p *agentproto.Profil) { p.Interfaces[0].Mode = "statique" },
		"fixe sans adresse":      func(p *agentproto.Profil) { p.Interfaces[0].Adresses = nil },
		"aucun avec adresse":     func(p *agentproto.Profil) { p.Interfaces[0].Mode = "aucun"; p.Passerelle = nil },
		"CIDR invalide":          func(p *agentproto.Profil) { p.Interfaces[0].Adresses = []string{"192.0.2.300/24"} },
		"adresse sans masque":    func(p *agentproto.Profil) { p.Interfaces[0].Adresses = []string{"192.0.2.10"} },
		"adresse IPv6":           func(p *agentproto.Profil) { p.Interfaces[0].Adresses = []string{"2001:db8::1/64"} },
		"adresse en double":      func(p *agentproto.Profil) { p.Interfaces[0].Adresses = []string{"192.0.2.10/24", "192.0.2.10/24"} },
		"MTU trop petit":         func(p *agentproto.Profil) { p.Interfaces[0].MTU = 575 },
		"MTU trop grand":         func(p *agentproto.Profil) { p.VLANs[0].MTU = 9001 },
		"vitesse inconnue":       func(p *agentproto.Profil) { p.Interfaces[0].Vitesse = 42; p.Interfaces[0].Duplex = "full" },
		"vitesse sans duplex":    func(p *agentproto.Profil) { p.Interfaces[0].Vitesse = 100 },
		"duplex sans vitesse":    func(p *agentproto.Profil) { p.Interfaces[0].Duplex = "half" },
		"VLAN 0":                 func(p *agentproto.Profil) { p.VLANs[0].ID = 0 },
		"VLAN 4095":              func(p *agentproto.Profil) { p.VLANs[0].ID = 4095 },
		"VLAN en double":         func(p *agentproto.Profil) { p.VLANs = append(p.VLANs, p.VLANs[0]) },
		"VLAN sans parent connu": func(p *agentproto.Profil) { p.VLANs[0].Parent = "eth9" },
		"passerelle invalide":    func(p *agentproto.Profil) { p.Passerelle.Adresse = "192.0.2" },
		"passerelle hors réseau": func(p *agentproto.Profil) { p.Passerelle.Adresse = "198.51.100.1" },
		"passerelle sur interface inconnue": func(p *agentproto.Profil) {
			p.Passerelle.Interface = "eth9"
		},
		"passerelle sur interface sans IP": func(p *agentproto.Profil) {
			p.Interfaces = append(p.Interfaces, agentproto.InterfaceProfil{Nom: "eth1", Mode: "aucun"})
			p.Passerelle.Interface = "eth1"
		},
		"route invalide": func(p *agentproto.Profil) {
			p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/33", Via: "192.0.2.254"}}
		},
		"route via invalide": func(p *agentproto.Profil) { p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "x"}} },
		"route sans interface": func(p *agentproto.Profil) {
			p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "203.0.113.1"}}
		},
		"route interface inconnue": func(p *agentproto.Profil) {
			p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "192.0.2.254", Interface: "eth9"}}
		},
		"DNS invalide":          func(p *agentproto.Profil) { p.DNS = []string{"192.0.2.53;reboot"} },
		"DNS avec option nmcli": func(p *agentproto.Profil) { p.DNS = []string{"192.0.2.53,192.0.2.54"} },
	}
	for nom, modifier := range cas {
		t.Run(nom, func(t *testing.T) {
			p := profilDeBase()
			modifier(&p)
			if err := Valider(p); !errors.Is(err, ErrInvalide) {
				t.Errorf("accepté : %v", err)
			}
			if _, err := nm.Traduire(p, nil); !errors.Is(err, nm.ErrProfilInvalide) {
				t.Errorf("accepté par l'agent : %v", err)
			}
		})
	}
}
