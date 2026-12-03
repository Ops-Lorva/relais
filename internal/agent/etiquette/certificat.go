package etiquette

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// Fichiers du certificat de la page web, sous le dossier d'état.
const (
	FichierCertificat = "web/cert.pem"
	FichierCle        = "web/cle.pem"
)

// dureeCertificat : dix ans, la vie d'un boîtier.
const dureeCertificat = 10

// Certificat tire le certificat auto-signé de la page web (ECDSA P-256,
// dix ans, noms et adresses en SAN) dans dossier/web, en 0600. Jamais
// réécrit s'il existe : rend faux. renouveler en tire un nouveau ; les
// anciens fichiers sont renommés en .avant-<date>, jamais supprimés.
func Certificat(dossier string, noms []string, adresses []netip.Addr, renouveler bool, maintenant time.Time) (bool, error) {
	cert, cle := filepath.Join(dossier, FichierCertificat), filepath.Join(dossier, FichierCle)
	if err := os.MkdirAll(filepath.Dir(cert), 0o700); err != nil {
		return false, err
	}
	certLa, cleLa := existe(cert), existe(cle)
	if !renouveler {
		if certLa && cleLa {
			return false, nil
		}
		if certLa || cleLa {
			return false, fmt.Errorf("etiquette : %s ou %s manque ; --renouveler pour en tirer un nouveau", FichierCertificat, FichierCle)
		}
	} else {
		suffixe := ".avant-" + maintenant.Format("20060102-150405")
		for _, f := range []string{cert, cle} {
			if existe(f) {
				if existe(f + suffixe) {
					return false, fmt.Errorf("etiquette : %s existe déjà", f+suffixe)
				}
				if err := os.Rename(f, f+suffixe); err != nil {
					return false, err
				}
			}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return false, err
	}
	serie, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return false, err
	}
	modele := &x509.Certificate{
		SerialNumber:          serie,
		NotBefore:             maintenant.Add(-time.Hour),
		NotAfter:              maintenant.AddDate(dureeCertificat, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              noms,
	}
	if len(noms) > 0 {
		modele.Subject = pkix.Name{CommonName: noms[0]}
	}
	for _, a := range adresses {
		modele.IPAddresses = append(modele.IPAddresses, net.IP(a.AsSlice()))
	}
	der, err := x509.CreateCertificate(rand.Reader, modele, modele, &priv.PublicKey, priv)
	if err != nil {
		return false, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return false, err
	}
	// La clé d'abord : un certificat sans clé ne sert à rien.
	if err := ecrireNeuf(cle, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})); err != nil {
		return false, err
	}
	if err := ecrireNeuf(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return false, err
	}
	return true, nil
}

// EmpreinteCertificat rend GroupesEmpreinte du certificat de la page web.
func EmpreinteCertificat(dossier string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dossier, FichierCertificat))
	if err != nil {
		return "", err
	}
	bloc, _ := pem.Decode(b)
	if bloc == nil || bloc.Type != "CERTIFICATE" {
		return "", errors.New("etiquette : certificat illisible")
	}
	return GroupesEmpreinte(bloc.Bytes), nil
}

func existe(chemin string) bool {
	_, err := os.Lstat(chemin)
	return err == nil
}

// ecrireNeuf crée chemin en 0600, sans jamais écraser ni suivre un lien.
func ecrireNeuf(chemin string, b []byte) error {
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
