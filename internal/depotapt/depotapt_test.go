package depotapt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCleOfficielle: the key frozen in the binary is the repository's
// (deploy/apt/relais.asc), with fingerprint EMPREINTE_APT of
// deploy/install.sh.
func TestCleOfficielle(t *testing.T) {
	asc, err := os.ReadFile("../../deploy/apt/relais.asc")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(asc, CleOfficielle) {
		t.Fatal("internal/depotapt/relais.asc diffère de deploy/apt/relais.asc")
	}
	install, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^EMPREINTE_APT=([0-9A-F]{40})$`).FindSubmatch(install)
	if m == nil {
		t.Fatal("EMPREINTE_APT introuvable dans deploy/install.sh")
	}
	cles, err := Cles(CleOfficielle)
	if err != nil {
		t.Fatal(err)
	}
	if len(cles) != 1 || strings.ToUpper(hex.EncodeToString(cles[0].PrimaryKey.Fingerprint)) != string(m[1]) {
		t.Fatalf("empreinte de la clé officielle différente de %s", m[1])
	}
}

func lecteur(fichiers map[string][]byte, base string) Lecteur {
	return func(_ context.Context, url string, max int64) ([]byte, error) {
		b, ok := fichiers[strings.TrimPrefix(url, base+"/")]
		if !ok {
			return nil, errors.New("404 " + url)
		}
		if int64(len(b)) > max {
			return nil, errors.New("trop gros")
		}
		return b, nil
	}
}

func TestPaquet(t *testing.T) {
	ctx := context.Background()
	deb := []byte("paquet arm64")
	f := NouveauFaux(t)
	f.Ajouter("relais-agent", "0.5.0", "arm64", []byte("ancien"))
	f.Ajouter("relais-agent", "0.5.1", "arm64", deb)
	f.Ajouter("relais-agent", "0.5.1", "amd64", []byte("paquet amd64"))
	depot := func(f *Faux) Depot {
		cles, err := Cles(f.Cle())
		if err != nil {
			t.Fatal(err)
		}
		return Depot{URL: "https://depot.test/apt", Cles: cles, Lire: lecteur(f.Fichiers(), "https://depot.test/apt")}
	}

	t.Run("nominal", func(t *testing.T) {
		e, err := depot(f).Paquet(ctx, "relais-agent", "0.5.1", "arm64")
		h := sha256.Sum256(deb)
		if err != nil || e.SHA256 != hex.EncodeToString(h[:]) || e.Taille != int64(len(deb)) ||
			e.Fichier != "pool/main/r/relais-agent/relais-agent_0.5.1_arm64.deb" {
			t.Fatalf("%+v, %v", e, err)
		}
		if err := e.Verifier(deb); err != nil {
			t.Fatal(err)
		}
		if err := e.Verifier([]byte("paquet arm64 altéré")); !errors.Is(err, ErrEmpreinte) {
			t.Fatalf("paquet altéré : %v", err)
		}
	})
	t.Run("absent", func(t *testing.T) {
		if _, err := depot(f).Paquet(ctx, "relais-agent", "0.5.2", "arm64"); !errors.Is(err, ErrAbsent) {
			t.Fatalf("version absente : %v", err)
		}
		if _, err := depot(f).Paquet(ctx, "relais-agent", "0.5.0", "armhf"); !errors.Is(err, ErrAbsent) {
			t.Fatalf("architecture absente : %v", err)
		}
	})
	t.Run("signé par une autre clé", func(t *testing.T) {
		autre := NouveauFaux(t)
		d := depot(f)
		cles, _ := Cles(autre.Cle())
		d.Cles = cles
		if _, err := d.Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("autre clé : %v", err)
		}
	})
	t.Run("InRelease altéré", func(t *testing.T) {
		d := depot(f)
		fichiers := f.Fichiers()
		fichiers["dists/stable/InRelease"] = bytes.Replace(fichiers["dists/stable/InRelease"], []byte("Suite: stable"), []byte("Suite: stablE"), 1)
		d.Lire = lecteur(fichiers, d.URL)
		if _, err := d.Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("InRelease altéré : %v", err)
		}
	})
	t.Run("Packages remplacé", func(t *testing.T) {
		d := depot(f)
		fichiers := f.Fichiers()
		autre := NouveauFaux(t)
		autre.Ajouter("relais-agent", "0.5.1", "arm64", []byte("paquet piégé"))
		fichiers["dists/stable/main/binary-arm64/Packages"] = autre.Fichiers()["dists/stable/main/binary-arm64/Packages"]
		d.Lire = lecteur(fichiers, d.URL)
		if _, err := d.Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("Packages remplacé : %v", err)
		}
	})
	t.Run("texte hors de la partie signée ignoré", func(t *testing.T) {
		d := depot(f)
		fichiers := f.Fichiers()
		autre := NouveauFaux(t)
		autre.Ajouter("relais-agent", "0.5.1", "arm64", []byte("paquet piégé"))
		piege := autre.Fichiers()
		fichiers["dists/stable/InRelease"] = append(append([]byte{}, fichiers["dists/stable/InRelease"]...), piege["dists/stable/InRelease"]...)
		fichiers["dists/stable/main/binary-arm64/Packages"] = piege["dists/stable/main/binary-arm64/Packages"]
		d.Lire = lecteur(fichiers, d.URL)
		if _, err := d.Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("InRelease avec un second bloc : %v", err)
		}
	})
	t.Run("non signé", func(t *testing.T) {
		d := depot(f)
		fichiers := f.Fichiers()
		fichiers["dists/stable/InRelease"] = f.Release()
		d.Lire = lecteur(fichiers, d.URL)
		if _, err := d.Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("Release sans signature : %v", err)
		}
	})
	t.Run("nom de fichier hors du pool refusé", func(t *testing.T) {
		g := NouveauFaux(t)
		g.AjouterFichier("relais-agent", "0.5.1", "arm64", deb, "../../etc/passwd")
		if _, err := depot(g).Paquet(ctx, "relais-agent", "0.5.1", "arm64"); !errors.Is(err, ErrIndex) {
			t.Fatalf("Filename hors pool : %v", err)
		}
	})
}

func TestCles(t *testing.T) {
	if _, err := Cles([]byte("pas une clé")); err == nil {
		t.Fatal("clé illisible acceptée")
	}
	if _, err := Cles(nil); err == nil {
		t.Fatal("clé vide acceptée")
	}
}
