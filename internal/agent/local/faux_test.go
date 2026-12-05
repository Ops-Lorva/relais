package local

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func TestFauxTechnicien(t *testing.T) {
	f := &Faux{
		ListeTechniciens: []agentproto.Technicien{{UtilisateurID: 7, Identifiant: "jdupont", Nom: "Jeanne Dupont", Empreinte: "secret"}},
		PINs:             map[string]string{"jdupont": "4821"},
	}
	if l := f.Techniciens(); len(l) != 1 || l[0].Empreinte != "" {
		t.Fatalf("liste %+v", l)
	}
	id, err := f.EntrerTechnicien("jdupont", "4821", "web", "")
	if err != nil || id.UtilisateurID != 7 || id.Nom != "Jeanne Dupont" || id.Origine != "web" {
		t.Fatalf("%+v %v", id, err)
	}
	_, e1 := f.EntrerTechnicien("jdupont", "0000", "web", "")
	_, e2 := f.EntrerTechnicien("inconnu", "4821", "web", "")
	if !errors.Is(e1, ErrRefuse) || !errors.Is(e2, ErrRefuse) || e1.Error() != e2.Error() {
		t.Fatalf("refus discernables : %v / %v", e1, e2)
	}
}

func TestFauxWifiEtProfils(t *testing.T) {
	f := &Faux{EtatWifi: agentproto.EtatWifi{SSID: "Relais-04", Source: "hub"}}
	id := Identite{UtilisateurID: 7, Identifiant: "jdupont", Origine: "web"}
	if err := f.ChangerWifiLocal(id, "autre", "mot-de-passe"); !errors.Is(err, ErrGereParLeHub) {
		t.Fatalf("%v", err)
	}
	f.EtatWifi.Source = "local"
	if err := f.ChangerWifiLocal(id, "autre", "mot-de-passe"); err != nil || f.Wifi().SSID != "autre" {
		t.Fatalf("%v %+v", err, f.Wifi())
	}
	if err := f.EnregistrerProfil(id, agentproto.Profil{Nom: "atelier"}); err != nil {
		t.Fatal(err)
	}
	if err := f.ActiverProfil(id, "atelier"); err != nil {
		t.Fatal(err)
	}
	if p, e := f.Profils(); len(p.Liste) != 1 || e.Etat != "essai" || e.Nom != "atelier" {
		t.Fatalf("%+v %+v", p, e)
	}
	if err := f.ConfirmerProfil(id); err != nil {
		t.Fatal(err)
	}
	if _, e := f.Profils(); e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	if err := f.ActiverProfil(id, "inconnu"); err == nil {
		t.Fatal("profil inconnu activé")
	}
	if j := strings.Join(f.Journaux(), "\n"); !strings.Contains(j, "jdupont profil.activer atelier") {
		t.Fatalf("journal : %s", j)
	}
}

func TestFauxFichiers(t *testing.T) {
	f := &Faux{}
	id := Identite{Identifiant: "jdupont"}
	if _, err := f.DeposerFichier(id, "show-run.txt", strings.NewReader("hostname SW1")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DeposerFichier(id, "show-run.txt", strings.NewReader("x")); err == nil {
		t.Fatal("écrasement accepté")
	}
	l, err := f.Fichiers("echange")
	if err != nil || len(l) != 1 || l[0].Nom != "show-run.txt" || l[0].Taille != 12 {
		t.Fatalf("%+v %v", l, err)
	}
	r, _, err := f.OuvrirFichier("echange", "show-run.txt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r)
	r.Close()
	if string(b) != "hostname SW1" {
		t.Fatalf("%q", b)
	}
	if _, err := f.Fichiers("ailleurs"); err == nil {
		t.Fatal("dossier inconnu accepté")
	}
}

func TestFauxAppairer(t *testing.T) {
	f := &Faux{CodeAppairage: "K7Q49MZT"}
	if err := f.Appairer(context.Background(), "https://relais.example.test", "k7q4-9mzt"); err != nil || !f.Hub().Provisionne {
		t.Fatalf("%v %+v", err, f.Hub())
	}
	if err := (&Faux{CodeAppairage: "K7Q49MZT"}).Appairer(context.Background(), "https://relais.example.test", "AAAA-BBBB"); err == nil {
		t.Fatal("mauvais code accepté")
	}
}
