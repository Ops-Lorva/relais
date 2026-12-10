package maj

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// construireDeb builds with dpkg-deb a relais-agent package of version v
// that only installs /usr/share/relais-test-maj/version, without a
// script.
func construireDeb(t *testing.T, dossier, v string) []byte {
	t.Helper()
	r := filepath.Join(dossier, "src-"+v)
	for _, d := range []string{"DEBIAN", "usr/share/relais-test-maj"} {
		if err := os.MkdirAll(filepath.Join(r, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	control := "Package: relais-agent\nVersion: " + v + "\nArchitecture: all\nMaintainer: test <test@example.invalid>\nDescription: paquet de test de relais-agent maj\n"
	if err := os.WriteFile(filepath.Join(r, "DEBIAN", "control"), []byte(control), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r, "usr/share/relais-test-maj/version"), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deb := filepath.Join(dossier, "relais-agent-"+v+".deb")
	if out, err := exec.Command("dpkg-deb", "--root-owner-group", "--build", r, deb).CombinedOutput(); err != nil {
		t.Fatalf("dpkg-deb : %v\n%s", err, out)
	}
	c, err := os.ReadFile(deb)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestRetourVersionPrecedente installs a version that never becomes
// healthy with the real dpkg, then observes the rollback to the previous
// one. The system's dpkg is not touched: separate root and dpkg database.
func TestRetourVersionPrecedente(t *testing.T) {
	if os.Getenv("RELAIS_TEST_PI") != "1" {
		t.Skip("vrai dpkg : RELAIS_TEST_PI=1 (sur le Pi)")
	}
	for _, o := range []string{"dpkg", "dpkg-deb", "dpkg-query"} {
		if _, err := exec.LookPath(o); err != nil {
			t.Skipf("%s absent", o)
		}
	}
	b := nouveauBanc(t)
	racine := filepath.Join(b.racine, "racine")
	admin := filepath.Join(racine, "var/lib/dpkg")
	for _, d := range []string{"info", "updates", "triggers"} {
		if err := os.MkdirAll(filepath.Join(admin, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(admin, "status"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dpkgReel := filepath.Join(b.racine, "dpkg-racine")
	script := "#!/bin/sh\nPATH=/usr/local/sbin:/usr/sbin:/sbin:$PATH exec dpkg --force-not-root --force-script-chrootless --root=" + racine +
		" --admindir=" + admin + " --log=/dev/null \"$@\"\n"
	if err := os.WriteFile(dpkgReel, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	remplacer(t, &cheminDpkg, dpkgReel)

	ancien := construireDeb(t, b.racine, "0.5.0")
	nouveau := construireDeb(t, b.racine, "0.5.1")
	installee := func() string {
		out, err := exec.Command("dpkg-query", "--admindir="+admin, "-W", "-f=${Version}", "relais-agent").CombinedOutput()
		if err != nil {
			t.Fatalf("dpkg-query : %v\n%s", err, out)
		}
		return string(out)
	}
	// 0.5.0 installed by apt: in the cache.
	if err := os.WriteFile(filepath.Join(b.apt, nomPaquet("0.5.0", "arm64")), ancien, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dpkg(filepath.Join(b.apt, nomPaquet("0.5.0", "arm64"))); err != nil {
		t.Fatal(err)
	}
	if v := installee(); v != "0.5.0" {
		t.Fatalf("installée : %q", v)
	}

	// 0.5.1 never starts: no healthy file.
	remplacer(t, &delaiSain, 3*time.Second)
	b.deposer(b.maj(9, "0.5.1", nouveau), nouveau)
	if err := Appliquer(b.dossier); err == nil {
		t.Fatal("Appliquer rend nil")
	}
	if e := b.etat(); e.Etat != agentproto.MajRetour || e.Version != "0.5.0" {
		t.Errorf("état = %+v, retour en 0.5.0 attendu", e)
	}
	if v := installee(); v != "0.5.0" {
		t.Errorf("installée après le retour : %q", v)
	}
	if f, _ := os.ReadFile(filepath.Join(racine, "usr/share/relais-test-maj/version")); strings.TrimSpace(string(f)) != "0.5.0" {
		t.Errorf("fichier du paquet : %q", f)
	}
}
