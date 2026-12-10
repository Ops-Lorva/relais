package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestProfilsRecus(t *testing.T) {
	b := nouveauBancProfils(t)
	invalide := profilFixe("faux", "192.0.2.10/24", "198.51.100.1") // gateway outside the network
	b.recevoir(agentproto.Profils{Version: 4, Prevu: "bureau", Liste: []agentproto.Profil{
		profilFixe("bureau", "192.0.2.10/24", "192.0.2.1"), invalide,
	}})
	// Acknowledged, kept, and reread at restart.
	b.mu.Lock()
	envoyes := slices.Clone(b.envoyes)
	b.mu.Unlock()
	if len(envoyes) != 1 || envoyes[0].Type != agentproto.TProfilsOK || !strings.Contains(string(envoyes[0].Data), `"version":4`) {
		t.Fatalf("envoyés %+v", envoyes)
	}
	b.redemarrer()
	l, _ := b.p.Liste()
	if l.Version != 4 || l.Prevu != "bureau" || len(l.Liste) != 2 {
		t.Fatalf("relu %+v", l)
	}
	// Only the valid profile is applied, without coming up at boot.
	if _, ok := b.nm.specs["relais-bureau-eth0"]; !ok || b.nm.auto("relais-bureau-eth0") {
		t.Fatalf("connexions %v", b.nm.specs)
	}
	for nom := range b.nm.specs {
		if strings.HasPrefix(nom, "relais-faux") {
			t.Fatalf("profil invalide posé : %s", nom)
		}
	}
	if err := b.p.Activer("faux", ""); !errors.Is(err, nm.ErrProfilInvalide) {
		t.Fatalf("activation d'un profil invalide : %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.dossier, fichierEssai)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("essai noté pour un profil invalide")
	}
}

func TestDNSSecoursApresCeuxDuProfil(t *testing.T) {
	b := nouveauBancProfils(t)
	if err := StockerReglages(b.dossier, agentproto.Reglages{Version: 3, DNSSecours: []string{"198.51.100.53"}}); err != nil {
		t.Fatal(err)
	}
	pr := profilFixe("bureau", "192.0.2.10/24", "192.0.2.1")
	pr.DNS = []string{"192.0.2.53"}
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{pr}})
	if got := strings.Join(b.nm.specs["relais-bureau-eth0"].DNS, ","); got != "192.0.2.53,198.51.100.53" {
		t.Fatalf("DNS %s", got)
	}
}

func TestEnregistrerLocal(t *testing.T) {
	b := bancActif(t)
	b.mu.Lock()
	b.envoyes = nil
	b.mu.Unlock()
	pr := profilFixe("bureau", "192.0.2.20/24", "192.0.2.1")
	pr.Version = 99 // ignored: it is the replaced version that goes out
	if err := b.p.Enregistrer(pr); err != nil {
		t.Fatal(err)
	}
	neuf := profilFixe("atelier", "203.0.113.10/24", "203.0.113.1")
	if err := b.p.Enregistrer(neuf); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	envoyes := slices.Clone(b.envoyes)
	b.mu.Unlock()
	if len(envoyes) != 2 {
		t.Fatalf("envoyés %+v", envoyes)
	}
	var p1, p2 agentproto.Profil
	envoyes[0].Lire(&p1)
	envoyes[1].Lire(&p2)
	if envoyes[0].Type != agentproto.TProfilLocal || p1.Nom != "bureau" || p1.Version != 1 || p1.Interfaces[0].Adresses[0] != "192.0.2.20/24" {
		t.Fatalf("profil.local %+v", p1)
	}
	if p2.Nom != "atelier" || p2.Version != 0 {
		t.Fatalf("profil.local %+v", p2)
	}
	// The active profile applied again stays up at boot.
	if s := b.nm.specs["relais-bureau-eth0"]; !s.Auto || s.Adresses[0] != "192.0.2.20/24" {
		t.Fatalf("spec %+v", s)
	}
	lu, _ := os.ReadFile(filepath.Join(b.dossier, fichierProfils))
	var e etatProfils
	if json.Unmarshal(lu, &e) != nil || len(e.Liste) != 3 || e.Actif != "bureau" {
		t.Fatalf("profils.json %s", lu)
	}
	// Invalid: neither kept, nor applied, nor reported.
	mauvais := profilFixe("mauvais", "192.0.2.10/33", "192.0.2.1")
	if err := b.p.Enregistrer(mauvais); !errors.Is(err, nm.ErrProfilInvalide) {
		t.Fatal(err)
	}
	if l, _ := b.p.Liste(); len(l.Liste) != 3 {
		t.Fatalf("liste %+v", l)
	}
}

func TestInterfacesEtVLANs(t *testing.T) {
	b := nouveauBancProfils(t)
	pr := profilFixe("bureau", "192.0.2.10/24", "192.0.2.1")
	pr.VLANs = append(pr.VLANs, agentproto.VLANProfil{ID: 5, Parent: "eth0", Mode: "dhcp"})
	b.recevoir(agentproto.Profils{Version: 1, Liste: []agentproto.Profil{pr, profilFixe("site", "198.51.100.10/24", "198.51.100.1")}})
	if got := b.p.Interfaces(); !slices.Equal(got, []string{"eth0", "eth1"}) {
		t.Fatalf("interfaces %v", got)
	}
	if got := b.p.VLANs(); !slices.Equal(got, []int{5, 20}) {
		t.Fatalf("VLAN %v", got)
	}
}
