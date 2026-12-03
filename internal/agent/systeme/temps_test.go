package systeme

import (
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
