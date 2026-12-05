package systeme

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTemps(t *testing.T) {
	racine := nouvelleRacine(t)
	os.MkdirAll(filepath.Join(racine, "etc"), 0o755)
	os.Symlink("/usr/share/zoneinfo/Etc/UTC", filepath.Join(racine, "etc/localtime"))
	os.WriteFile(filepath.Join(racine, "etc/timezone"), []byte("Etc/UTC\n"), 0o644)
	x := &fauxExecuteur{}
	r, err := Appliquer(deposerDemande(t, demandeType()), x, racine)
	if err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	f := fichiers(t, racine)
	attendus := map[string]string{
		"etc/localtime":                            "-> /usr/share/zoneinfo/Europe/Paris",
		"etc/localtime.avant-relais":               "-> /usr/share/zoneinfo/Etc/UTC",
		"etc/timezone":                             "Europe/Paris\n (-rw-r--r--)",
		"etc/timezone.avant-relais":                "Etc/UTC\n (-rw-r--r--)",
		"etc/systemd/timesyncd.conf.d/relais.conf": "# Relais : écrit par l'aide système de l'agent, selon les réglages du hub.\n[Time]\nNTP=ntp.example.test 192.0.2.123\n (-rw-r--r--)",
	}
	for k, v := range attendus {
		if f[k] != v {
			t.Errorf("%s : %q, attendu %q", k, f[k], v)
		}
	}
	if !x.a("systemctl restart systemd-timesyncd") {
		t.Fatalf("%v", x.lances())
	}

	// Sans serveur : ceux de Debian (pas de ligne NTP=).
	d := demandeType()
	d.NTP = nil
	d.Version++
	Appliquer(deposerDemande(t, d), &fauxExecuteur{}, racine)
	b, _ := os.ReadFile(filepath.Join(racine, "etc/systemd/timesyncd.conf.d/relais.conf"))
	if string(b) != "# Relais : écrit par l'aide système de l'agent, selon les réglages du hub.\n[Time]\n" {
		t.Fatalf("%q", b)
	}
	// .avant-relais gardé du premier passage seulement.
	d.Fuseau = "UTC"
	d.Version++
	Appliquer(deposerDemande(t, d), &fauxExecuteur{}, racine)
	f = fichiers(t, racine)
	if f["etc/localtime"] != "-> /usr/share/zoneinfo/UTC" || f["etc/localtime.avant-relais"] != "-> /usr/share/zoneinfo/Etc/UTC" {
		t.Fatalf("%v", f)
	}
}

// timedated imite timedatectl set-timezone : lien relatif, comme systemd.
type timedated struct {
	fauxExecuteur
	racine string
}

func (f *timedated) Lancer(ctx context.Context, nom string, args ...string) ([]byte, error) {
	if _, err := f.fauxExecuteur.Lancer(ctx, nom, args...); err != nil {
		return nil, err
	}
	if nom == "timedatectl" && len(args) == 2 && args[0] == "set-timezone" {
		chemin := filepath.Join(f.racine, "etc/localtime")
		os.Remove(chemin)
		return nil, os.Symlink("../usr/share/zoneinfo/"+args[1], chemin)
	}
	return nil, nil
}

// TestFuseauParTimedatectl : le fuseau passe par timedatectl, qui prévient
// timedated ; l'ancien lien est gardé avant. Un nouveau passage ne relance
// rien.
func TestFuseauParTimedatectl(t *testing.T) {
	racine := nouvelleRacine(t)
	os.MkdirAll(filepath.Join(racine, "etc"), 0o755)
	os.Symlink("/usr/share/zoneinfo/Etc/UTC", filepath.Join(racine, "etc/localtime"))
	x := &timedated{racine: racine}
	if r, err := Appliquer(deposerDemande(t, demandeType()), x, racine); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	if !x.a("timedatectl set-timezone Europe/Paris") {
		t.Fatalf("%v", x.lances())
	}
	f := fichiers(t, racine)
	if f["etc/localtime"] != "-> ../usr/share/zoneinfo/Europe/Paris" || f["etc/localtime.avant-relais"] != "-> /usr/share/zoneinfo/Etc/UTC" {
		t.Fatalf("%v", f)
	}
	x2 := &timedated{racine: racine}
	Appliquer(deposerDemande(t, demandeType()), x2, racine)
	if x2.a("timedatectl") {
		t.Fatalf("fuseau reposé : %v", x2.lances())
	}
}

// TestFuseauSansTimedatectl : timedatectl absent ou en échec, le lien est
// posé directement.
func TestFuseauSansTimedatectl(t *testing.T) {
	racine := nouvelleRacine(t)
	x := &fauxExecuteur{echouer: map[string]error{"timedatectl": errors.New("absent")}}
	if r, err := Appliquer(deposerDemande(t, demandeType()), x, racine); err != nil || !r.OK {
		t.Fatalf("%+v %v", r, err)
	}
	if f := fichiers(t, racine); f["etc/localtime"] != "-> /usr/share/zoneinfo/Europe/Paris" {
		t.Fatalf("%v", f)
	}
}

// TestTempsSansTimesyncd : sur une Debian minimale sans systemd-timesyncd,
// l'étape NTP ne bloque rien : pare-feu, SSH et fuseau sont appliqués, le
// résultat est OK et porte « NTP : service absent », à chaque passage.
func TestTempsSansTimesyncd(t *testing.T) {
	racine := nouvelleRacineSansTimesyncd(t)
	x := &fauxExecuteur{echouer: map[string]error{"systemctl restart systemd-timesyncd": errors.New("Unit systemd-timesyncd.service not found.")}}
	dossier := deposerDemande(t, demandeType())
	r, err := Appliquer(dossier, x, racine)
	if err != nil || !r.OK || r.Erreur != ErreurNTPAbsent {
		t.Fatalf("%+v %v", r, err)
	}
	if x.a("systemctl restart systemd-timesyncd") {
		t.Fatalf("timesyncd relancé : %v", x.lances())
	}
	if !x.a("nft") {
		t.Fatalf("pare-feu non appliqué : %v", x.lances())
	}
	if f := fichiers(t, racine); f["etc/localtime"] != "-> /usr/share/zoneinfo/Europe/Paris" {
		t.Fatalf("fuseau non posé : %v", f)
	}
	if lu, ok, _ := LireResultat(dossier); !ok || !lu.OK || lu.Erreur != "NTP : service absent" {
		t.Fatalf("%+v", lu)
	}
	// Deuxième passage, rien ne change : l'absence est toujours signalée.
	r, _ = Appliquer(deposerDemande(t, demandeType()), &fauxExecuteur{}, racine)
	if !r.OK || r.Erreur != ErreurNTPAbsent {
		t.Fatalf("%+v", r)
	}
}
