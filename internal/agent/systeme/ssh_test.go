package systeme

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const fichierSSH = "etc/ssh/sshd_config.d/40-relais-mot-de-passe.conf"

func TestSSHMotDePasse(t *testing.T) {
	racine := nouvelleRacine(t)
	x := &fauxExecuteur{}
	d := demandeType()
	d.SSHMotDePasse = true
	r, err := Appliquer(deposerDemande(t, d), x, racine)
	if err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	b, _ := os.ReadFile(filepath.Join(racine, fichierSSH))
	if string(b) != "# Relais : écrit par l'aide système de l'agent, selon les réglages du hub.\nPasswordAuthentication yes\n" {
		t.Fatalf("%q", b)
	}
	if !x.a("sshd -t") || !x.a("systemctl reload ssh") {
		t.Fatalf("%v", x.lances())
	}

	// Retour à non : même fichier, valeur inverse, rechargé.
	x = &fauxExecuteur{}
	d.SSHMotDePasse = false
	d.Version++
	Appliquer(deposerDemande(t, d), x, racine)
	b, _ = os.ReadFile(filepath.Join(racine, fichierSSH))
	if string(b) != "# Relais : écrit par l'aide système de l'agent, selon les réglages du hub.\nPasswordAuthentication no\n" {
		t.Fatalf("%q", b)
	}
	if !x.a("systemctl reload ssh") {
		t.Fatalf("%v", x.lances())
	}
}

// TestSSHRefuse : si sshd -t refuse la configuration, l'ancien fichier est
// remis, ssh n'est pas rechargé et l'erreur est remontée.
func TestSSHRefuse(t *testing.T) {
	racine := nouvelleRacine(t)
	Appliquer(deposerDemande(t, demandeType()), &fauxExecuteur{}, racine)
	avant, _ := os.ReadFile(filepath.Join(racine, fichierSSH))

	x := &fauxExecuteur{echouer: map[string]error{"sshd -t": errors.New("ligne 3 : mot-clé inconnu")}}
	d := demandeType()
	d.SSHMotDePasse = true
	r, _ := Appliquer(deposerDemande(t, d), x, racine)
	if r.OK || r.Erreur == "" {
		t.Fatalf("%+v", r)
	}
	if apres, _ := os.ReadFile(filepath.Join(racine, fichierSSH)); string(apres) != string(avant) {
		t.Fatalf("ancien fichier pas remis : %q", apres)
	}
	if x.a("systemctl reload ssh") {
		t.Fatal("ssh rechargé malgré le refus")
	}
}
