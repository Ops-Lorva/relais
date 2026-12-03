package menu

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestReseauAffiche(t *testing.T) {
	f := faux()
	f.EtatBoitier.Reseau.Voisins = []agentproto.Voisin{{Nom: "sw-coeur.example", Port: "Gi0/24", Protocole: "cdp"}}
	f.ListeProfils = agentproto.Profils{Liste: []agentproto.Profil{{Nom: "atelier"}, {Nom: "client"}}}
	f.EtatProfil = agentproto.ProfilEtat{Nom: "atelier", Etat: "actif"}
	ecran, _ := essai(t, f, "1qq")
	for _, s := range []string{"192.0.2.3/24", "192.0.2.1", "sw-coeur.example Gi0/24 (cdp)", "atelier"} {
		if !strings.Contains(ecran, s) {
			t.Errorf("%q absent :\n%s", s, ecran)
		}
	}
}

// TestReseauWifiCoupe : une ligne dit le Wi‑Fi de gestion coupé ; rien
// quand il est actif.
func TestReseauWifiCoupe(t *testing.T) {
	f := faux()
	ecran, _ := essai(t, f, "1qq")
	if strings.Contains(ecran, "Wi‑Fi de gestion") {
		t.Errorf("Wi‑Fi affiché sans être coupé :\n%s", ecran)
	}
	f = faux()
	f.EtatWifi = agentproto.EtatWifi{SSID: "Relais", Source: "hub", Desactive: true}
	if ecran, _ := essai(t, f, "1qq"); !strings.Contains(ecran, "Wi‑Fi de gestion : désactivé") {
		t.Errorf("Wi‑Fi coupé non affiché :\n%s", ecran)
	}
}

func TestActiverEtConfirmer(t *testing.T) {
	f := faux()
	f.ListeProfils = agentproto.Profils{Liste: []agentproto.Profil{{Nom: "atelier"}, {Nom: "client"}}}
	f.EtatProfil = agentproto.ProfilEtat{Nom: "atelier", Etat: "actif"}
	// Réseau, Activer, deuxième profil, une touche, Confirmer, une touche.
	essai(t, f, "112 2 qq")
	if _, e := f.Profils(); e.Nom != "client" || e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
}

func TestProfilParListes(t *testing.T) {
	f := faux()
	// Réseau, Nouveau profil : nom, interface (liste), mode (liste),
	// adresse invalide puis valide, passerelle, DNS.
	essai(t, f, "13chantier\r1"+"2"+"192.0.2.300/24\r192.0.2.10/24\r192.0.2.1\r192.0.2.53 198.51.100.53\r qq")
	p, _ := f.Profils()
	if len(p.Liste) != 1 {
		t.Fatalf("%+v", p)
	}
	attendu := agentproto.Profil{
		Nom:        "chantier",
		Interfaces: []agentproto.InterfaceProfil{{Nom: "eth0", Mode: "fixe", Adresses: []string{"192.0.2.10/24"}}},
		Passerelle: &agentproto.Passerelle{Adresse: "192.0.2.1", Interface: "eth0"},
		DNS:        []string{"192.0.2.53", "198.51.100.53"},
	}
	if !reflect.DeepEqual(p.Liste[0], attendu) {
		t.Fatalf("%+v\n%+v", p.Liste[0], attendu)
	}

	// DHCP : ni adresse ni passerelle demandées.
	f = faux()
	essai(t, f, "13bureau\r21 qq")
	p, _ = f.Profils()
	if len(p.Liste) != 1 || !reflect.DeepEqual(p.Liste[0].Interfaces[0], agentproto.InterfaceProfil{Nom: "wlan0", Mode: "dhcp"}) || p.Liste[0].Passerelle != nil {
		t.Fatalf("%+v", p)
	}
}
