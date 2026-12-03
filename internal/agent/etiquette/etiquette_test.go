package etiquette

import (
	"strings"
	"testing"
)

func TestCaracteresSpeciaux(t *testing.T) {
	got := TexteQRWifi(`Relais;04:"a"`, `m\d,p;a:s`)
	attendu := `WIFI:T:WPA;S:Relais\;04\:\"a\";P:m\\d\,p\;a\:s;;`
	if got != attendu {
		t.Fatalf("%s\n%s", got, attendu)
	}
	if got := TexteQRWifi("Relais-04", "x7Kp-29qa"); got != "WIFI:T:WPA;S:Relais-04;P:x7Kp-29qa;;" {
		t.Fatal(got)
	}
}

func TestGroupesEmpreinte(t *testing.T) {
	g := GroupesEmpreinte([]byte("certificat"))
	l := strings.Split(g, " ")
	if len(l) != 4 {
		t.Fatalf("%q", g)
	}
	for _, x := range l {
		if len(x) != 16 || strings.ToUpper(x) != x {
			t.Fatalf("%q", g)
		}
	}
}

func TestLangues(t *testing.T) {
	for _, l := range []string{"fr", "en", "es"} {
		tx, ok := textes[l]
		if !ok {
			t.Fatalf("%s absente", l)
		}
		for _, s := range []string{tx.wifi, tx.motDePasse, tx.scanner, tx.page, tx.empreinte} {
			if s == "" {
				t.Fatalf("%s : texte vide %+v", l, tx)
			}
		}
	}
	if _, err := PDF(exemple(), "a4", "de"); err == nil {
		t.Fatal("langue inconnue acceptée")
	}
	if _, err := PDF(exemple(), "lettre", "fr"); err == nil {
		t.Fatal("format inconnu accepté")
	}
}

func exemple() Etiquette {
	return Etiquette{
		Nom: "relais-04", SSID: "Relais-04", MotDePasse: "x7Kp-29qa-Lm3e",
		Adresse:   AdresseWifi,
		Empreinte: "0123456789ABCDEF 0123456789ABCDEF 0123456789ABCDEF 0123456789ABCDEF",
	}
}
