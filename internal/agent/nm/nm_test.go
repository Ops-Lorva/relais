package nm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

func TestConnexions(t *testing.T) {
	x := &faux{repondre: func(string, []string) ([]byte, error) {
		return []byte("Wired connection 1:802-3-ethernet:eth0:yes\n" +
			`relais-Clinique Nord-eth0:802-3-ethernet:eth0:yes` + "\n" +
			`relais-a\:b-vlan20:vlan::no` + "\n" +
			"relais-wifi:802-11-wireless:wlan0:yes\n"), nil
	}}
	l, err := Nmcli(x).Connexions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	attendu := []Connexion{
		{Nom: "relais-Clinique Nord-eth0", Type: "802-3-ethernet", Interface: "eth0", Active: true},
		{Nom: "relais-a:b-vlan20", Type: "vlan"},
		{Nom: "relais-wifi", Type: "802-11-wireless", Interface: "wlan0", Active: true},
	}
	if !reflect.DeepEqual(l, attendu) {
		t.Fatalf("%+v", l)
	}
	if got := strings.Join(x.appels[0], " "); got != "nmcli -t -f NAME,TYPE,DEVICE,ACTIVE connection show" {
		t.Fatal(got)
	}
}

// TestEtrangeres: the active connections outside relais-* (set by the
// installer) are read with their UUID, to be restored as is after a
// profile trial.
func TestEtrangeres(t *testing.T) {
	x := &faux{repondre: func(string, []string) ([]byte, error) {
		return []byte("galleria-static:2b1c0e5e-7a52-4c4a-9d1e-0f0e6c1a2b3c:802-3-ethernet:eth0\n" +
			"relais-wifi:9f9e0d6c-1111-4222-8333-944455566677:802-11-wireless:wlan0\n" +
			"lo:c0ffee00-0000-4000-8000-000000000001:loopback:lo\n"), nil
	}}
	l, err := Nmcli(x).Etrangeres(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	attendu := []Connexion{
		{Nom: "galleria-static", UUID: "2b1c0e5e-7a52-4c4a-9d1e-0f0e6c1a2b3c", Type: "802-3-ethernet", Interface: "eth0", Active: true},
		{Nom: "lo", UUID: "c0ffee00-0000-4000-8000-000000000001", Type: "loopback", Interface: "lo", Active: true},
	}
	if !reflect.DeepEqual(l, attendu) {
		t.Fatalf("%+v", l)
	}
	if got := strings.Join(x.appels[0], " "); got != "nmcli -t -f NAME,UUID,TYPE,DEVICE connection show --active" {
		t.Fatal(got)
	}
}

// TestReprendre: a foreign connection is reactivated by its UUID, without
// any other command (neither modify nor delete).
func TestReprendre(t *testing.T) {
	x := &faux{}
	if err := Nmcli(x).Reprendre(context.Background(), "2b1c0e5e-7a52-4c4a-9d1e-0f0e6c1a2b3c"); err != nil {
		t.Fatal(err)
	}
	if got := x.lignes(); got != `"nmcli" "--wait" "15" "connection" "up" "uuid" "2b1c0e5e-7a52-4c4a-9d1e-0f0e6c1a2b3c"`+"\n" {
		t.Fatal(got)
	}
	if err := Nmcli(x).Reprendre(context.Background(), ""); err == nil {
		t.Fatal("UUID vide accepté")
	}
}

func TestLiens(t *testing.T) {
	x := &faux{repondre: func(string, []string) ([]byte, error) {
		return []byte(`GENERAL.DEVICE:eth0
GENERAL.TYPE:ethernet
GENERAL.STATE:100 (connecté)
IP4.ADDRESS[1]:192.0.2.3/24
IP4.ADDRESS[2]:198.51.100.3/24

GENERAL.DEVICE:eth1
GENERAL.TYPE:ethernet
GENERAL.STATE:20 (unavailable)

GENERAL.DEVICE:wlan0
GENERAL.TYPE:wifi
GENERAL.STATE:100 (connected)
IP4.ADDRESS[1]:10.42.0.1/24

GENERAL.DEVICE:lo
GENERAL.TYPE:loopback
GENERAL.STATE:100 (connected (externally))
IP4.ADDRESS[1]:127.0.0.1/8

GENERAL.DEVICE:relais0
GENERAL.TYPE:wireguard
GENERAL.STATE:10 (unmanaged)
`), nil
	}}
	l, err := Nmcli(x).Liens(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	attendu := []Lien{
		{Interface: "eth0", Type: "ethernet", Porteuse: true, Adresses: []string{"192.0.2.3/24", "198.51.100.3/24"}},
		{Interface: "eth1", Type: "ethernet"},
		{Interface: "wlan0", Type: "wifi", Porteuse: true, Adresses: []string{"10.42.0.1/24"}},
	}
	if !reflect.DeepEqual(l, attendu) {
		t.Fatalf("%+v", l)
	}
}

func TestActiverDesactiver(t *testing.T) {
	x := &faux{}
	n := Nmcli(x)
	if err := n.Activer(context.Background(), "relais-a-eth0"); err != nil {
		t.Fatal(err)
	}
	if err := n.Desactiver(context.Background(), "relais-a-eth0"); err != nil {
		t.Fatal(err)
	}
	if got := x.lignes(); got != `"nmcli" "--wait" "15" "connection" "up" "relais-a-eth0"`+"\n"+`"nmcli" "connection" "down" "relais-a-eth0"`+"\n" {
		t.Fatal(got)
	}
}

// TestPointDAccesAllumeLeWifi: the Wi‑Fi radio switched off in
// NetworkManager (nmcli radio wifi off, fresh image) prevents the access
// point from coming up; the agent switches it back on and waits for wlan0
// to leave the "unavailable" state before activating it.
func TestPointDAccesAllumeLeWifi(t *testing.T) {
	avant := pasRadio
	pasRadio = time.Millisecond
	t.Cleanup(func() { pasRadio = avant })
	disponible := 0
	x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
		if strings.Join(args, " ") == "-g GENERAL.STATE device show wlan0" {
			if disponible++; disponible < 3 {
				return []byte("20 (indisponible)\n"), nil
			}
			return []byte("30 (déconnecté)\n"), nil
		}
		return nil, nil
	}}
	n := Nmcli(x)
	if err := n.Poser(context.Background(), PointDAcces("Relais", "motdepasse-wpa2")); err != nil {
		t.Fatal(err)
	}
	if err := n.Activer(context.Background(), NomWifi); err != nil {
		t.Fatal(err)
	}
	var appels []string
	for _, a := range x.appels[2:] {
		if a[0] != "nmcli" {
			continue
		}
		if slices.Contains(a, "up") {
			appels = append(appels, "up")
			continue
		}
		appels = append(appels, strings.Join(a[1:], " "))
	}
	etat := "-g GENERAL.STATE device show wlan0"
	if attendu := []string{"radio wifi on", etat, etat, etat, "up"}; !slices.Equal(appels, attendu) {
		t.Fatalf("%q", appels)
	}
}

// TestPointDAccesCleChangee: NetworkManager keeps the already recorded
// key of a connection modified without a secret and then ignores the
// passwd-file; when the key changes, the connection is deleted then
// recreated. Same key: simple modification, the access point is not
// recreated.
func TestPointDAccesCleChangee(t *testing.T) {
	enregistree := `ancienne\:cle\\1`
	x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "-t -f NAME connection show":
			return []byte("relais-wifi\n"), nil
		case "-s -g 802-11-wireless-security.psk connection show relais-wifi":
			return []byte(enregistree + "\n"), nil
		}
		return nil, nil
	}}
	n := Nmcli(x)
	verbes := func() []string {
		var l []string
		for _, a := range x.appels {
			if len(a) > 2 && a[1] == "connection" && a[2] != "show" {
				l = append(l, a[2])
			}
		}
		x.appels = nil
		return l
	}
	if err := n.Poser(context.Background(), PointDAcces("Relais", "nouvelle-cle-wpa2")); err != nil {
		t.Fatal(err)
	}
	if got := verbes(); !slices.Equal(got, []string{"delete", "add"}) {
		t.Fatalf("clé changée : %v", got)
	}
	if err := n.Poser(context.Background(), PointDAcces("Relais", `ancienne:cle\1`)); err != nil {
		t.Fatal(err)
	}
	if got := verbes(); !slices.Equal(got, []string{"modify"}) {
		t.Fatalf("même clé : %v", got)
	}
}

// TestPointDAccesWPA2Seul: after activation, wpa_supplicant's network is
// brought back to WPA-PSK key management only then resumed; already
// right, nothing is touched; a D-Bus refusal does not make the activation
// fail.
func TestPointDAccesWPA2Seul(t *testing.T) {
	const iface, reseau = "/fi/w1/wpa_supplicant1/Interfaces/0", "/fi/w1/wpa_supplicant1/Interfaces/0/Networks/0"
	for cas, c := range map[string]struct {
		gestion string
		refus   bool
		attendu []string
	}{
		"à corriger": {gestion: "WPA-PSK WPA-PSK-SHA256", attendu: []string{"GetInterface", "CurrentNetwork", "Properties", "Properties", "Disconnect", "SelectNetwork"}},
		"déjà bon":   {gestion: "WPA-PSK", attendu: []string{"GetInterface", "CurrentNetwork", "Properties"}},
		"refusé":     {refus: true, attendu: []string{"GetInterface"}},
	} {
		x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
			if nom != "busctl" {
				return nil, nil
			}
			if c.refus {
				return nil, errors.New("Access denied")
			}
			switch {
			case slices.Contains(args, "GetInterface"):
				return []byte(`o "` + iface + `"` + "\n"), nil
			case slices.Contains(args, "CurrentNetwork"):
				return []byte(`o "` + reseau + `"` + "\n"), nil
			case args[0] == "get-property":
				return []byte(`a{sv} 3 "ssid" s "\"Relais\"" "key_mgmt" s "` + c.gestion + `" "mode" s "2"` + "\n"), nil
			}
			return nil, nil
		}}
		n := Nmcli(x)
		if err := n.Poser(context.Background(), PointDAcces("Relais", "motdepasse-wpa2")); err != nil {
			t.Fatal(err)
		}
		if err := n.Activer(context.Background(), NomWifi); err != nil {
			t.Fatalf("%s : %v", cas, err)
		}
		var vus []string
		for _, a := range x.appels {
			if a[0] != "busctl" {
				continue
			}
			for _, m := range []string{"GetInterface", "CurrentNetwork", "Properties", "Disconnect", "SelectNetwork"} {
				if slices.Contains(a, m) {
					vus = append(vus, m)
				}
			}
			if slices.Contains(a, "set-property") && strings.Join(a[len(a)-5:], " ") != "a{sv} 1 key_mgmt s WPA-PSK" {
				t.Errorf("%s : %q", cas, a)
			}
		}
		if !slices.Equal(vus, c.attendu) {
			t.Errorf("%s : %q", cas, vus)
		}
	}
}

// TestEteindreRadio: management Wi‑Fi off, the radio is switched off by
// nmcli radio wifi off, without touching the connections.
func TestEteindreRadio(t *testing.T) {
	x := &faux{}
	if err := Nmcli(x).EteindreRadio(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := x.lignes(); got != `"nmcli" "radio" "wifi" "off"`+"\n" {
		t.Fatal(got)
	}
}

func TestJoindre(t *testing.T) {
	cas := []struct {
		nom     string
		ping    error
		voisin  string
		attendu bool
	}{
		{"ping", nil, "", true},
		{"ARP seul", errors.New("ping : exit status 1"), "192.0.2.1 lladdr 02:00:00:00:00:01 REACHABLE\n", true},
		{"ARP échoué", errors.New("ping : exit status 1"), "192.0.2.1 FAILED\n", false},
		{"rien", errors.New("ping : exit status 1"), "", false},
	}
	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
				if nom == "ping" {
					return nil, c.ping
				}
				return []byte(c.voisin), nil
			}}
			ok, err := Nmcli(x).Joindre(context.Background(), "eth0", "192.0.2.1")
			if err != nil || ok != c.attendu {
				t.Fatalf("%v %v ; appels %q", ok, err, x.appels)
			}
			if got := strings.Join(x.appels[0], " "); got != "ping -n -q -c 1 -W 1 -I eth0 192.0.2.1" {
				t.Fatal(got)
			}
		})
	}
}

func TestClients(t *testing.T) {
	x := &faux{repondre: func(string, []string) ([]byte, error) {
		return []byte("Station 02:00:00:00:00:01 (on wlan0)\n\tinactive time:\t10 ms\nStation 02:00:00:00:00:02 (on wlan0)\n"), nil
	}}
	c, err := Nmcli(x).Clients(context.Background(), "wlan0")
	if err != nil || c != 2 {
		t.Fatalf("%d %v", c, err)
	}
	if got := strings.Join(x.appels[0], " "); got != "iw dev wlan0 station dump" {
		t.Fatal(got)
	}
}

// TestNMReel sets, activates and reads back a connection on a real
// NetworkManager (Pi, root or relais user with the polkit rule).
func TestNMReel(t *testing.T) {
	if os.Getenv("RELAIS_TEST_SYSTEME") != "1" {
		t.Skip("RELAIS_TEST_SYSTEME=1 pour toucher le vrai NetworkManager")
	}
	ctx := context.Background()
	n := Nmcli(systeme.ExecuteurSysteme{})
	liens, err := n.Liens(ctx)
	if err != nil || len(liens) == 0 {
		t.Fatalf("liens %v %v", liens, err)
	}
	s := DHCP("eth0")
	s.Nom = Prefixe + "essai-test"
	if err := n.Poser(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := n.Poser(ctx, s); err != nil { // modify
		t.Fatal(err)
	}
	l, err := n.Connexions(ctx)
	if err != nil || !strings.Contains(strings.Join(func() (noms []string) {
		for _, c := range l {
			noms = append(noms, c.Nom)
		}
		return
	}(), ","), s.Nom) {
		t.Fatalf("connexions %+v %v", l, err)
	}
	t.Logf("connexion %s posée et laissée en place (jamais supprimée) ; liens %+v", s.Nom, liens)
}

func TestAutomatique(t *testing.T) {
	x := &faux{}
	n := Nmcli(x)
	if err := n.Automatique(context.Background(), "relais-a-eth0", true); err != nil {
		t.Fatal(err)
	}
	if err := n.Automatique(context.Background(), "relais-a-eth0", false); err != nil {
		t.Fatal(err)
	}
	if err := n.Automatique(context.Background(), "Wired connection 1", false); !errors.Is(err, ErrHorsPrefixe) {
		t.Fatal(err)
	}
	// Brought up at boot, a relais-* profile goes before a foreign connection
	// (installer) left automatic on the same interface.
	attendu := `"nmcli" "connection" "modify" "relais-a-eth0" "connection.autoconnect" "yes" "connection.autoconnect-priority" "999"` + "\n" +
		`"nmcli" "connection" "modify" "relais-a-eth0" "connection.autoconnect" "no"` + "\n"
	if got := x.lignes(); got != attendu {
		t.Fatal(got)
	}
}

// TestCleWifiHorsDesArguments: the access point's key appears in no
// argument (visible by all in /proc); it goes through a private
// passwd-file, erased after nmcli connection up.
func TestCleWifiHorsDesArguments(t *testing.T) {
	const cle = ` cle\secrete:du hub `
	for _, existe := range []bool{false, true} {
		var fichier string
		x := &faux{repondre: func(nom string, args []string) ([]byte, error) {
			if strings.Join(args, " ") == "-t -f NAME connection show" && existe {
				return []byte("relais-wifi\n"), nil
			}
			i := slices.Index(args, "passwd-file")
			if i < 0 {
				return nil, nil
			}
			fichier = args[i+1]
			info, err := os.Stat(fichier)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("passwd-file %v %v", info, err)
			}
			if info, err := os.Stat(filepath.Dir(fichier)); err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("dossier du passwd-file %v %v", info, err)
			}
			b, _ := os.ReadFile(fichier)
			if string(b) != `802-11-wireless-security.psk:\ cle\\secrete:du\ hub\ `+"\n" {
				t.Errorf("passwd-file %q", b)
			}
			return nil, nil
		}}
		n := Nmcli(x)
		if err := n.Poser(context.Background(), PointDAcces("Relais", cle)); err != nil {
			t.Fatal(err)
		}
		if err := n.Activer(context.Background(), NomWifi); err != nil {
			t.Fatal(err)
		}
		for _, a := range x.appels {
			for _, arg := range a {
				if strings.Contains(arg, "secrete") {
					t.Fatalf("clé en argument : %q", a)
				}
			}
		}
		var poser []string
		for _, a := range x.appels {
			if slices.Contains(a, "wifi-sec.psk") {
				poser = a
			}
		}
		if i := slices.Index(poser, "wifi-sec.psk"); i < 0 || poser[i+1] != "" {
			t.Fatalf("ancienne clé non effacée : %q", poser)
		}
		// The Pi's driver (brcmfmac) refuses the management key (PMF) in access
		// point mode: "key setting validation failed".
		if i := slices.Index(poser, "wifi-sec.pmf"); i < 0 || poser[i+1] != "disable" {
			t.Fatalf("PMF non désactivé : %q", poser)
		}
		var dernier []string
		for _, a := range x.appels {
			if a[0] == "nmcli" {
				dernier = a
			}
		}
		if got := strings.Join(dernier, " "); got != "nmcli --wait 15 connection up relais-wifi passwd-file "+fichier {
			t.Fatal(got)
		}
		if _, err := os.Stat(filepath.Dir(fichier)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("passwd-file laissé : %v", err)
		}
	}
}
