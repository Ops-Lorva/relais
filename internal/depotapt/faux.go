package depotapt

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// Faux is an APT repository signed by a throwaway key, for the tests of
// the packages that authenticate agent packages: same files as
// scripts/depot-apt.sh (dists/stable/InRelease, Packages per
// architecture, pool/).
type Faux struct {
	t       echec
	entite  *openpgp.Entity
	paquets []fauxPaquet
}

type fauxPaquet struct {
	nom, version, arch, fichier string
	deb                         []byte
}

// echec is the part of testing.TB that Faux needs.
type echec interface {
	Helper()
	Fatal(args ...any)
}

// archsFaux: architectures of the repository (scripts/depot-apt.sh).
var archsFaux = []string{"amd64", "arm64", "armhf"}

// NouveauFaux returns an empty repository signed by a new ed25519 key.
func NouveauFaux(t echec) *Faux {
	t.Helper()
	e, err := openpgp.NewEntity("Relais APT test", "", "apt@relais.invalid",
		&packet.Config{Algorithm: packet.PubKeyAlgoEdDSA})
	if err != nil {
		t.Fatal(err)
	}
	return &Faux{t: t, entite: e}
}

// Ajouter publishes deb as package nom of the given version and
// architecture.
func (f *Faux) Ajouter(nom, version, arch string, deb []byte) {
	f.AjouterFichier(nom, version, arch, deb,
		"pool/main/"+nom[:1]+"/"+nom+"/"+nom+"_"+version+"_"+arch+".deb")
}

// AjouterFichier is Ajouter with a given Filename field.
func (f *Faux) AjouterFichier(nom, version, arch string, deb []byte, fichier string) {
	f.paquets = append(f.paquets, fauxPaquet{nom, version, arch, fichier, deb})
}

// Cle returns the repository's public key, armoured.
func (f *Faux) Cle() []byte {
	f.t.Helper()
	var b bytes.Buffer
	w, err := armor.Encode(&b, openpgp.PublicKeyType, nil)
	if err == nil {
		err = f.entite.Serialize(w)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return b.Bytes()
}

func somme(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// packages returns the Packages index of an architecture.
func (f *Faux) packages(arch string) []byte {
	var b strings.Builder
	for _, p := range f.paquets {
		if p.arch != arch {
			continue
		}
		fmt.Fprintf(&b, "Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: Relais\nFilename: %s\nSize: %d\nSHA256: %s\nDescription: agent\n paquet de test\n\n",
			p.nom, p.version, p.arch, p.fichier, len(p.deb), somme(p.deb))
	}
	return []byte(b.String())
}

// Release returns the Release file, unsigned.
func (f *Faux) Release() []byte {
	var b strings.Builder
	b.WriteString("Origin: Relais\nLabel: Relais\nSuite: stable\nCodename: stable\nArchitectures: amd64 arm64 armhf\nComponents: main\nSHA256:\n")
	for _, a := range archsFaux {
		p := f.packages(a)
		fmt.Fprintf(&b, " %s %d main/binary-%s/Packages\n", somme(p), len(p), a)
	}
	return []byte(b.String())
}

// Fichiers returns the repository's files, relative path → content,
// InRelease freshly signed.
func (f *Faux) Fichiers() map[string][]byte {
	f.t.Helper()
	m := map[string][]byte{}
	for _, a := range archsFaux {
		m["dists/stable/main/binary-"+a+"/Packages"] = f.packages(a)
	}
	for _, p := range f.paquets {
		m[p.fichier] = p.deb
	}
	var b bytes.Buffer
	w, err := clearsign.Encode(&b, f.entite.PrivateKey, nil)
	if err == nil {
		_, err = w.Write(f.Release())
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		f.t.Fatal(err)
	}
	m["dists/stable/InRelease"] = b.Bytes()
	return m
}
