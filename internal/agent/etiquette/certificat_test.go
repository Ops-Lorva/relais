package etiquette

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCertificatNonReecrit(t *testing.T) {
	dossier := t.TempDir()
	maintenant := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	adresses := []netip.Addr{netip.MustParseAddr("10.42.0.1"), netip.MustParseAddr("192.0.2.3")}
	cree, err := Certificat(dossier, []string{"relais-04", "relais-04.local"}, adresses, false, maintenant)
	if err != nil || !cree {
		t.Fatalf("%v %v", cree, err)
	}
	cert := filepath.Join(dossier, "web", "cert.pem")
	cle := filepath.Join(dossier, "web", "cle.pem")
	for _, f := range []string{cert, cle} {
		info, err := os.Stat(f)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s : %v %v", f, info.Mode(), err)
		}
	}
	avant, _ := os.ReadFile(cert)
	blocs, _ := pem.Decode(avant)
	c, err := x509.ParseCertificate(blocs.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		t.Fatalf("clé %T", c.PublicKey)
	}
	if c.NotAfter.Before(maintenant.AddDate(10, 0, -1)) || len(c.DNSNames) != 2 || len(c.IPAddresses) != 2 || c.IPAddresses[1].String() != "192.0.2.3" {
		t.Fatalf("%v %v %v", c.NotAfter, c.DNSNames, c.IPAddresses)
	}
	empreinte, err := EmpreinteCertificat(dossier)
	if err != nil || empreinte != GroupesEmpreinte(blocs.Bytes) {
		t.Fatalf("%q %v", empreinte, err)
	}

	// Déjà là : rien n'est réécrit.
	cree, err = Certificat(dossier, []string{"autre"}, nil, false, maintenant)
	if err != nil || cree {
		t.Fatalf("%v %v", cree, err)
	}
	if apres, _ := os.ReadFile(cert); !bytes.Equal(avant, apres) {
		t.Fatal("certificat réécrit")
	}
	// Une clé seule (certificat perdu) n'est pas écrasée non plus.
	if err := os.Rename(cert, cert+".perdu"); err != nil {
		t.Fatal(err)
	}
	if _, err := Certificat(dossier, []string{"relais-04"}, nil, false, maintenant); err == nil {
		t.Fatal("clé écrasée")
	}
	if err := os.Rename(cert+".perdu", cert); err != nil {
		t.Fatal(err)
	}

	// Renouveler : nouveaux fichiers, anciens gardés sous un autre nom.
	cree, err = Certificat(dossier, []string{"relais-04"}, nil, true, maintenant.Add(time.Hour))
	if err != nil || !cree {
		t.Fatalf("%v %v", cree, err)
	}
	if apres, _ := os.ReadFile(cert); bytes.Equal(avant, apres) {
		t.Fatal("certificat non renouvelé")
	}
	archive := filepath.Join(dossier, "web", "cert.pem.avant-20261203-160000")
	if garde, err := os.ReadFile(archive); err != nil || !bytes.Equal(garde, avant) {
		t.Fatalf("ancien certificat perdu : %v", err)
	}
	if _, err := os.Stat(filepath.Join(dossier, "web", "cle.pem.avant-20261203-160000")); err != nil {
		t.Fatal(err)
	}
}
