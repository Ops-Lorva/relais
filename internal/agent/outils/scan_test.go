package outils

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func lignesDe(t *testing.T, fichier string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", fichier))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func TestScanXML(t *testing.T) {
	o, _, f := essai(t)
	f.lignes["nmap"] = lignesDe(t, "nmap-ssh-telnet.xml")
	id, err := o.Scanner(context.Background(), Scan{Profil: "ssh-telnet", Cible: "192.0.2.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	vues, r := attendre(t, o, id)
	attendu := []string{"nmap", "--privileged", "-oX", "-", "--stats-every", "5s", "-T3", "--max-rate", "200",
		"-sS", "-p", "22,23", "-sV", "--version-light", "192.0.2.0/24"}
	if !reflect.DeepEqual(f.dernier(), attendu) {
		t.Fatalf("commande %q", f.dernier())
	}
	hotes := []Hote{
		{IP: "192.0.2.1", MAC: "00:1B:54:AA:BB:01", Fabricant: "Cisco Systems", Nom: "sw-atelier", Ports: []int{22, 23}, Banniere: "22 Cisco SSH 1.25 ; 23 Cisco telnetd"},
		{IP: "192.0.2.20", MAC: "B8:27:EB:00:00:20", Fabricant: "Raspberry Pi Foundation", Ports: []int{22}, Banniere: "22 OpenSSH 9.2p1 Debian 2"},
	}
	if r.Erreur != "" || r.Type != "scan" || !reflect.DeepEqual(r.Hotes, hotes) {
		t.Fatalf("%+v", r)
	}
	// Une ligne par hôte trouvé, jamais le XML brut.
	if len(vues) != 2 || !strings.HasPrefix(vues[0], "192.0.2.1 ") || strings.Contains(strings.Join(vues, ""), "<") {
		t.Fatalf("lignes %q", vues)
	}
	// Gardé dans scans/ : la liste le relit depuis le disque.
	if r.Fichier == "" {
		t.Fatal("scan non gardé")
	}
	if _, err := os.Stat(filepath.Join(o.dossier, "scans", r.Fichier)); err != nil {
		t.Fatal(err)
	}
	relu := nouveau(o.dossier, nil, nil)
	l := relu.Liste()
	if len(l) != 1 || l[0].Type != "scan" || !reflect.DeepEqual(l[0].Hotes, hotes) {
		t.Fatalf("relu %+v", l)
	}
	if d, ok := DernierScan(o.dossier); !ok || !reflect.DeepEqual(d.Hotes, hotes) {
		t.Fatalf("dernier scan %+v", d)
	}
}

func TestScanProgression(t *testing.T) {
	o, _, f := essai(t)
	f.lignes["nmap"] = lignesDe(t, "nmap-decouverte.xml")
	o.reseaux = func() ([]netip.Prefix, error) { return prefixes("198.51.100.0/24"), nil }
	id, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "198.51.100.0/28"})
	if err != nil {
		t.Fatal(err)
	}
	vues, r := attendre(t, o, id)
	if len(r.Hotes) != 1 || r.Hotes[0].Nom != "passerelle.example" || len(vues) != 2 || !strings.HasPrefix(vues[0], "50 %") {
		t.Fatalf("%q %+v", vues, r)
	}
	if a := strings.Join(f.dernier(), " "); !strings.Contains(a, " -sn 198.51.100.0/28") {
		t.Fatalf("%s", a)
	}
}

// TestScanPoli : tous les profils passent au rythme normal de nmap et à
// 200 paquets par seconde au plus, quoi que demande le profil.
func TestScanPoli(t *testing.T) {
	for profil := range profilsScan {
		o, _, f := essai(t)
		f.lignes["nmap"] = lignesDe(t, "nmap-decouverte.xml")
		id, err := o.Scanner(context.Background(), Scan{Profil: profil, Cible: "192.0.2.0/24"})
		if err != nil {
			t.Fatal(err)
		}
		attendre(t, o, id)
		a := strings.Join(f.dernier(), " ")
		if !strings.Contains(a, " -T3 --max-rate 200 ") {
			t.Fatalf("%s : %s", profil, a)
		}
		for _, interdit := range []string{"-T4", "-T5", "--min-rate", "-A"} {
			if strings.Contains(a, " "+interdit+" ") {
				t.Fatalf("%s : %s", profil, a)
			}
		}
	}
}

func TestProfilInconnu(t *testing.T) {
	o, _, f := essai(t)
	if _, err := o.Scanner(context.Background(), Scan{Profil: "-sU", Cible: "192.0.2.1"}); !errors.Is(err, ErrInvalide) {
		t.Fatalf("%v", err)
	}
	if f.nombre() != 0 {
		t.Fatal("scan lancé")
	}
}

func TestCibleTropLarge(t *testing.T) {
	o, _, f := essai(t)
	o.reseaux = func() ([]netip.Prefix, error) { return prefixes("10.0.0.0/8"), nil }
	for _, c := range []string{"10.0.0.0/21", "10.0.0.0/16", "0.0.0.0/0"} {
		_, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: c})
		if !errors.Is(err, ErrCibleTropLarge) {
			t.Fatalf("%s : %v", c, err)
		}
		// Le message dit la limite et quoi faire.
		if m := err.Error(); !strings.Contains(m, "/22") || !strings.Contains(m, "1024 adresses") || !strings.Contains(m, "découper") {
			t.Fatalf("message %q", m)
		}
	}
	if f.nombre() != 0 {
		t.Fatal("scan lancé")
	}
	if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "10.0.4.0/22"}); err != nil {
		t.Fatalf("/22 : %v", err)
	}
}

func TestCibleHorsReseau(t *testing.T) {
	o, _, f := essai(t)
	for _, c := range []string{"198.51.100.0/24", "198.51.100.7", "192.0.2.0/23", "2001:db8::1"} {
		if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: c}); !errors.Is(err, ErrHorsReseau) {
			t.Fatalf("%s : %v", c, err)
		}
	}
	if f.nombre() != 0 {
		t.Fatal("scan lancé")
	}
	// Dans un réseau connecté ou routé : accepté, réseau normalisé.
	id, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "203.0.113.77/24"})
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, o, id)
	if a := f.dernier(); a[len(a)-1] != "203.0.113.0/24" {
		t.Fatalf("%q", a)
	}
}

// TestCibleParLaPasserelle : un réseau privé hors des réseaux du boîtier
// passe quand il y a une route par défaut, sauf s'il part dans un tunnel.
func TestCibleParLaPasserelle(t *testing.T) {
	o, _, f := essai(t)
	if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.168.1.0/24"}); !errors.Is(err, ErrHorsReseau) {
		t.Fatalf("sans route par défaut : %v", err)
	}
	o.routes = func() (bool, []netip.Prefix) { return true, prefixes("10.99.0.0/24", "10.77.0.0/16") }
	for _, c := range []string{"10.99.0.0/24", "10.99.0.5", "10.77.4.0/22", "198.51.101.0/24", "8.8.8.8", "169.254.1.0/24", "fd00::1"} {
		if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: c}); !errors.Is(err, ErrHorsReseau) {
			t.Fatalf("%s : %v", c, err)
		}
	}
	if f.nombre() != 0 {
		t.Fatal("scan lancé")
	}
	id, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.168.1.7/24"})
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, o, id)
	if a := f.dernier(); a[len(a)-1] != "192.168.1.0/24" {
		t.Fatalf("%q", a)
	}
}

func TestRoutesHorsScan(t *testing.T) {
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\t010200C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"eth0\t000200C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n" +
		"relais0\t0000000A\t00000000\t0001\t0\t0\t0\t000000FF\t0\t0\t0\n" +
		"wg0\t0000640A\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n"
	defaut, interdits := routesHorsScan(strings.NewReader(route))
	if !defaut || !reflect.DeepEqual(interdits, prefixes("10.0.0.0/8", "10.100.0.0/16")) {
		t.Fatalf("%v %v", defaut, interdits)
	}
	// Une route par défaut dans un tunnel ne compte pas.
	if defaut, _ := routesHorsScan(strings.NewReader("en-tête\nwg0\t00000000\t010200C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n")); defaut {
		t.Fatal("route par défaut d'un tunnel acceptée")
	}
}

func TestUnScanALaFois(t *testing.T) {
	o, _, f := essai(t)
	f.bloquer = true
	id, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Scanner(context.Background(), Scan{Profil: "decouverte", Cible: "192.0.2.2"}); !errors.Is(err, ErrOccupe) {
		t.Fatalf("%v", err)
	}
	o.Arreter(id)
	attendre(t, o, id)
}

func TestReseauxDuNoyau(t *testing.T) {
	route := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\t010200C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"eth0\t000200C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n" +
		"eth0\t007000CB\t010200C0\t0003\t0\t0\t100\t00FCFFFF\t0\t0\t0\n" +
		"relais0\t0000000A\t00000000\t0001\t0\t0\t0\t000000FF\t0\t0\t0\n" +
		"wg0\t0000640A\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"tun0\t0000650A\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"wlan0\t00002A0A\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n"
	got := routesNoyau(strings.NewReader(route))
	if !reflect.DeepEqual(got, prefixes("192.0.2.0/24", "203.0.112.0/22")) {
		t.Fatalf("%v", got)
	}
}

// TestReseauxScannables : ni la boucle locale, ni un tunnel (relais0, wg*,
// tun*, tap*), ni le Wi‑Fi de gestion ne sont des réseaux à scanner.
func TestReseauxScannables(t *testing.T) {
	for nom, veut := range map[string]bool{
		"eth0": true, "eth0.20": true, "eth1": true,
		"lo": false, "relais0": false, "wg0": false, "wg-admin": false, "tun0": false, "tap1": false, "wlan0": false,
	} {
		if got := scannable(nom); got != veut {
			t.Errorf("scannable(%q) = %v", nom, got)
		}
	}
}

func prefixes(l ...string) []netip.Prefix {
	var r []netip.Prefix
	for _, s := range l {
		r = append(r, netip.MustParsePrefix(s))
	}
	return r
}
