package nm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// faux est un Executeur qui note les commandes et répond par repondre.
type faux struct {
	appels   [][]string
	repondre func(nom string, args []string) ([]byte, error)
}

func (f *faux) Lancer(_ context.Context, nom string, args ...string) ([]byte, error) {
	f.appels = append(f.appels, append([]string{nom}, args...))
	if f.repondre != nil {
		return f.repondre(nom, args)
	}
	return nil, nil
}

// lignes rend les appels, un par ligne, arguments entre guillemets.
func (f *faux) lignes() string {
	var b strings.Builder
	for _, a := range f.appels {
		for i, x := range a {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(strconv.Quote(x))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// poserTout pose les specs par nmcli, aucune connexion n'existant encore.
func poserTout(t *testing.T, specs []Spec) *faux {
	t.Helper()
	x := &faux{}
	n := Nmcli(x)
	for _, s := range specs {
		if err := n.Poser(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	return x
}

func comparerAvec(t *testing.T, fichier, obtenu string) {
	t.Helper()
	attendu, err := os.ReadFile(filepath.Join("testdata", fichier))
	if err != nil {
		t.Fatal(err)
	}
	if obtenu != string(attendu) {
		t.Fatalf("arguments nmcli :\n%s\nattendus (%s) :\n%s", obtenu, fichier, attendu)
	}
}

// profilCahier est le profil du cahier §5.1 : trois adresses sur eth0 et
// une passerelle.
func profilCahier() agentproto.Profil {
	return agentproto.Profil{
		Nom: "Clinique Nord", Version: 3,
		Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe",
			Adresses: []string{"192.0.2.3/24", "198.51.100.3/24", "203.0.113.3/16"}}},
		Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
		DNS:        []string{"192.0.2.53"},
	}
}

func TestTraductionProfilTroisAdresses(t *testing.T) {
	specs, err := Traduire(profilCahier(), []string{"198.51.100.53"})
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Nom != "relais-Clinique Nord-eth0" {
		t.Fatalf("specs %+v", specs)
	}
	comparerAvec(t, "trois-adresses.txt", poserTout(t, specs).lignes())
}

func TestPoserModifieUneConnexionExistante(t *testing.T) {
	x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
		if strings.Join(args, " ") == "-t -f NAME connection show" {
			return []byte("relais-Clinique Nord-eth0\nWired connection 1\n"), nil
		}
		return nil, nil
	}}
	specs, _ := Traduire(profilCahier(), nil)
	if err := Nmcli(x).Poser(context.Background(), specs[0]); err != nil {
		t.Fatal(err)
	}
	if len(x.appels) != 2 || strings.Join(x.appels[1][:4], " ") != "nmcli connection modify relais-Clinique Nord-eth0" {
		t.Fatalf("appels %q", x.appels)
	}
	if !strings.Contains(strings.Join(x.appels[1], "|"), "|connection.interface-name|eth0|") {
		t.Fatalf("interface non reposée : %q", x.appels[1])
	}
}

func TestVLANMultiples(t *testing.T) {
	p := agentproto.Profil{
		Nom: "atelier",
		Interfaces: []agentproto.InterfaceProfil{
			{Nom: "eth0", Mode: "aucun"},
			{Nom: "eth1", Mode: "dhcp"},
		},
		VLANs: []agentproto.VLANProfil{
			{ID: 20, Parent: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24", "192.0.2.11/24"}, MTU: 1496},
			{ID: 30, Parent: "eth0", Mode: "dhcp"},
			{ID: 30, Parent: "eth1", Mode: "fixe", Adresses: []string{"198.51.100.10/24"}},
		},
	}
	specs, err := Traduire(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	var noms []string
	for _, s := range specs {
		noms = append(noms, s.Nom+"="+s.Type+":"+s.Interface+"<"+s.Parent+":"+strconv.Itoa(s.VLAN))
	}
	attendu := "relais-atelier-eth0=ethernet:eth0<:0 relais-atelier-eth1=ethernet:eth1<:0 " +
		"relais-atelier-vlan20=vlan:eth0.20<eth0:20 relais-atelier-eth0-vlan30=vlan:eth0.30<eth0:30 " +
		"relais-atelier-eth1-vlan30=vlan:eth1.30<eth1:30"
	if got := strings.Join(noms, " "); got != attendu {
		t.Fatalf("specs\n%s\nattendues\n%s", got, attendu)
	}
	comparerAvec(t, "vlans.txt", poserTout(t, specs).lignes())
}

func TestRoutesEtDNS(t *testing.T) {
	p := agentproto.Profil{
		Nom: "routes",
		Interfaces: []agentproto.InterfaceProfil{
			{Nom: "eth0", Mode: "dhcp"},
			{Nom: "eth1", Mode: "fixe", Adresses: []string{"192.0.2.10/24"}},
		},
		Routes: []agentproto.Route{
			{Reseau: "198.51.100.0/24", Via: "192.0.2.254", Interface: "eth1"},
			{Reseau: "203.0.113.0/24", Via: "192.0.2.253"}, // interface déduite du réseau de via
		},
		Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth1"},
		DNS:        []string{"192.0.2.53"},
	}
	specs, err := Traduire(p, []string{"198.51.100.53", "192.0.2.53"})
	if err != nil {
		t.Fatal(err)
	}
	eth0, eth1 := specs[0], specs[1]
	if len(eth0.Routes) != 0 || len(eth0.DNS) != 0 || !eth0.SansDefaut || eth0.Passerelle != "" {
		t.Fatalf("eth0 %+v", eth0)
	}
	if len(eth1.Routes) != 2 || eth1.SansDefaut || eth1.Passerelle != "192.0.2.1" {
		t.Fatalf("eth1 %+v", eth1)
	}
	// DNS du profil d'abord, secours ensuite, sans doublon.
	if strings.Join(eth1.DNS, ",") != "192.0.2.53,198.51.100.53" {
		t.Fatalf("DNS %v", eth1.DNS)
	}
	comparerAvec(t, "routes.txt", poserTout(t, specs).lignes())
}

func TestVitesseDuplex(t *testing.T) {
	p := agentproto.Profil{Nom: "lent", Interfaces: []agentproto.InterfaceProfil{
		{Nom: "eth0", Mode: "dhcp", Adresses: []string{"192.0.2.20/24"}, MTU: 1400, Vitesse: 100, Duplex: "full"},
	}}
	specs, err := Traduire(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if specs[0].Vitesse != 100 || specs[0].Duplex != "full" || specs[0].MTU != 1400 {
		t.Fatalf("spec %+v", specs[0])
	}
	comparerAvec(t, "vitesse.txt", poserTout(t, specs).lignes())
}

func TestProfilInvalide(t *testing.T) {
	ok := func() agentproto.Profil {
		return agentproto.Profil{
			Nom:        "p",
			Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24"}}},
			VLANs:      []agentproto.VLANProfil{{ID: 20, Parent: "eth0", Mode: "dhcp"}},
			Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
		}
	}
	if _, err := Traduire(ok(), nil); err != nil {
		t.Fatalf("profil de base refusé : %v", err)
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
		"route invalide":         func(p *agentproto.Profil) { p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/33", Via: "192.0.2.254"}} },
		"route via invalide":     func(p *agentproto.Profil) { p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "x"}} },
		"route sans interface":   func(p *agentproto.Profil) { p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "203.0.113.1"}} },
		"route interface inconnue": func(p *agentproto.Profil) {
			p.Routes = []agentproto.Route{{Reseau: "198.51.100.0/24", Via: "192.0.2.254", Interface: "eth9"}}
		},
		"DNS invalide":           func(p *agentproto.Profil) { p.DNS = []string{"192.0.2.53;reboot"} },
		"DNS avec option nmcli":  func(p *agentproto.Profil) { p.DNS = []string{"192.0.2.53,192.0.2.54"} },
	}
	for nom, modifier := range cas {
		t.Run(nom, func(t *testing.T) {
			p := ok()
			modifier(&p)
			if _, err := Traduire(p, nil); !errors.Is(err, ErrProfilInvalide) {
				t.Fatalf("accepté : %v", err)
			}
		})
	}
	// DNS de secours invalides : écartés, pas d'erreur (réglage du hub).
	if s, err := Traduire(ok(), []string{"x", "198.51.100.53"}); err != nil || strings.Join(s[0].DNS, ",") != "198.51.100.53" {
		t.Fatalf("secours %v %v", s, err)
	}
}

func TestNomsPrefixes(t *testing.T) {
	specs, err := Traduire(profilCahier(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(specs, PointDAcces("Relais-07", "mot-de-passe"), DHCP("eth0")) {
		if !strings.HasPrefix(s.Nom, Prefixe) {
			t.Errorf("%q hors préfixe", s.Nom)
		}
	}
	// Aucune connexion hors relais- n'est jamais touchée.
	x := &faux{}
	n := Nmcli(x)
	ctx := context.Background()
	if err := n.Poser(ctx, Spec{Nom: "Wired connection 1", Type: "ethernet", Interface: "eth0", Mode: "dhcp"}); !errors.Is(err, ErrHorsPrefixe) {
		t.Fatalf("Poser : %v", err)
	}
	if err := n.Activer(ctx, "Wired connection 1"); !errors.Is(err, ErrHorsPrefixe) {
		t.Fatalf("Activer : %v", err)
	}
	if err := n.Desactiver(ctx, "Wired connection 1"); !errors.Is(err, ErrHorsPrefixe) {
		t.Fatalf("Desactiver : %v", err)
	}
	if len(x.appels) != 0 {
		t.Fatalf("nmcli lancé : %q", x.appels)
	}
}

func TestPointDAcces(t *testing.T) {
	s := PointDAcces("Relais-07", "mot-de-passe")
	if s.Nom != "relais-wifi" || s.Type != "wifi-ap" || s.Interface != "wlan0" || s.Mode != "partage" ||
		strings.Join(s.Adresses, ",") != "10.42.0.1/24" || !s.Auto {
		t.Fatalf("spec %+v", s)
	}
	comparerAvec(t, "point-d-acces.txt", poserTout(t, []Spec{s}).lignes())
}

func TestDHCP(t *testing.T) {
	s := DHCP("eth0")
	if s.Nom != "relais-dhcp-eth0" || s.Mode != "dhcp" || s.Interface != "eth0" {
		t.Fatalf("spec %+v", s)
	}
}
