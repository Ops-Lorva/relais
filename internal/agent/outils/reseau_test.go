package outils

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPingSuivi(t *testing.T) {
	o, _, f := essai(t)
	f.lignes["ping"] = []string{
		"PING 192.0.2.1 (192.0.2.1) 56(84) bytes of data.",
		"64 bytes from 192.0.2.1: icmp_seq=1 ttl=255 time=0.512 ms",
		"64 bytes from 192.0.2.1: icmp_seq=2 ttl=255 time=0.498 ms",
	}
	id, err := o.Ping(context.Background(), "192.0.2.1", 2)
	if err != nil {
		t.Fatal(err)
	}
	vues, r := attendre(t, o, id)
	if !reflect.DeepEqual(f.dernier(), []string{"ping", "-n", "-c", "2", "192.0.2.1"}) {
		t.Fatalf("%q", f.dernier())
	}
	if !reflect.DeepEqual(vues, f.lignes["ping"]) || !reflect.DeepEqual(r.Lignes, vues) || r.Type != "ping" || r.Fin == 0 {
		t.Fatalf("%q %+v", vues, r)
	}
	// A second subscriber, arriving after the end, rereads everything.
	if encore, _ := attendre(t, o, id); !reflect.DeepEqual(encore, vues) {
		t.Fatalf("%q", encore)
	}
	for _, n := range []int{-1, 21} {
		if _, err := o.Ping(context.Background(), "192.0.2.1", n); !errors.Is(err, ErrInvalide) {
			t.Fatalf("n=%d : %v", n, err)
		}
	}
	// n = 0: four packets; a host name is accepted.
	id, err = o.Ping(context.Background(), "routeur.example", 0)
	if err != nil {
		t.Fatal(err)
	}
	attendre(t, o, id)
	if strings.Join(f.dernier(), " ") != "ping -n -c 4 routeur.example" {
		t.Fatalf("%q", f.dernier())
	}
}

func TestPingSuiviPendantLExecution(t *testing.T) {
	o, _, f := essai(t)
	f.lignes["ping"] = []string{"PING 192.0.2.1", "64 bytes from 192.0.2.1"}
	f.bloquer = true
	id, err := o.Ping(context.Background(), "192.0.2.1", 20)
	if err != nil {
		t.Fatal(err)
	}
	lignes, resultat, err := o.Suivre(id)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-lignes:
		case <-time.After(5 * time.Second):
			t.Fatal("lignes non reçues au fil de l'eau")
		}
	}
	if r := resultat(); r.Fin != 0 {
		t.Fatalf("fini trop tôt : %+v", r)
	}
	if err := o.Arreter(id); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-lignes; ok {
		t.Fatal("canal non fermé")
	}
	if r := resultat(); r.Fin == 0 {
		t.Fatalf("%+v", r)
	}
}

func TestTraceroute(t *testing.T) {
	o, _, f := essai(t)
	id, err := o.Traceroute(context.Background(), "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	_, r := attendre(t, o, id)
	if strings.Join(f.dernier(), " ") != "traceroute -n -w 2 -q 1 -m 20 192.0.2.1" || r.Type != "traceroute" {
		t.Fatalf("%q %+v", f.dernier(), r)
	}
}

func TestResoudreServeurImpose(t *testing.T) {
	o, _, _ := essai(t)
	for _, s := range []string{"198.51.100.53", "192.0.2.53:5353", "dns.example"} {
		if _, err := o.Resoudre(context.Background(), "routeur.example", s); !errors.Is(err, ErrInvalide) {
			t.Fatalf("%s : %v", s, err)
		}
	}
}

func TestArgumentsJamaisInterpretes(t *testing.T) {
	o, x, f := essai(t)
	ctx := context.Background()
	hostiles := []string{
		"; rm -rf /", "$(reboot)", "`reboot`", "-oN /etc/x", "192.0.2.1 -oN /etc/x",
		"192.0.2.1\n", "192.0.2.1;id", "--script=x", "-", "", "a b", "192.0.2.1|id",
		strings.Repeat("a", 64) + ".example",
	}
	for _, h := range hostiles {
		if _, err := o.Scanner(ctx, Scan{Profil: "decouverte", Cible: h}); !errors.Is(err, ErrInvalide) {
			t.Errorf("scan %q : %v", h, err)
		}
		if _, err := o.Ping(ctx, h, 1); !errors.Is(err, ErrInvalide) {
			t.Errorf("ping %q : %v", h, err)
		}
		if _, err := o.Traceroute(ctx, h); !errors.Is(err, ErrInvalide) {
			t.Errorf("traceroute %q : %v", h, err)
		}
		if _, err := o.Resoudre(ctx, h, ""); !errors.Is(err, ErrInvalide) {
			t.Errorf("dns %q : %v", h, err)
		}
		if h != "" { // empty server: the system's
			if _, err := o.Resoudre(ctx, "routeur.example", h); !errors.Is(err, ErrInvalide) {
				t.Errorf("serveur dns %q : %v", h, err)
			}
		}
		if _, err := o.Capturer(ctx, Capture{Interface: h, Duree: time.Minute}); !errors.Is(err, ErrInvalide) {
			t.Errorf("interface %q : %v", h, err)
		}
	}
	if x.nombre() != 0 || f.nombre() != 0 {
		t.Fatalf("commandes lancées : %v %v", x.appels, f.appels)
	}
}
