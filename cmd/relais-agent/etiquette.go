package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent"
	etiq "github.com/Ops-Lorva/relais/internal/agent/etiquette"
	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// adresseWifiGestion est l'adresse du boîtier sur son Wi‑Fi de gestion.
var adresseWifiGestion = netip.MustParseAddr("10.42.0.1")

// etiquette tire le certificat de la page web (--certificat : web/cert.pem
// et web/cle.pem) ou écrit l'étiquette PDF du boîtier (--pdf <chemin>).
// Appelée par install.sh sous l'utilisateur relais.
func etiquette(args []string, sortie io.Writer, dossier string) error {
	fs := flag.NewFlagSet("etiquette", flag.ContinueOnError)
	fs.SetOutput(sortie)
	certificat := fs.Bool("certificat", false, "tirer le certificat de la page web s'il n'existe pas")
	renouveler := fs.Bool("renouveler", false, "avec --certificat : en tirer un nouveau (les anciens fichiers sont renommés)")
	pdf := fs.String("pdf", "", "écrire l'étiquette PDF dans ce fichier (- : sortie standard)")
	langue := fs.String("langue", "fr", "langue de l'étiquette ("+strings.Join(etiq.Langues(), ", ")+")")
	format := fs.String("format", "a4", "format ("+strings.Join(etiq.Formats(), ", ")+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *certificat:
		return tirerCertificat(sortie, dossier, *renouveler)
	case *pdf != "":
		return ecrireEtiquette(sortie, dossier, *pdf, *format, *langue)
	}
	return errors.New("etiquette : --certificat ou --pdf <chemin>")
}

// tirerCertificat écrit le certificat s'il manque et imprime son empreinte.
func tirerCertificat(sortie io.Writer, dossier string, renouveler bool) error {
	nom, err := os.Hostname()
	if err != nil {
		return err
	}
	adresses := []netip.Addr{adresseWifiGestion}
	if i, err := net.InterfaceByName("eth0"); err == nil {
		if l, err := i.Addrs(); err == nil {
			for _, a := range l {
				if n, ok := a.(*net.IPNet); ok {
					if x, ok := netip.AddrFromSlice(n.IP); ok && x.Unmap().IsGlobalUnicast() {
						adresses = append(adresses, x.Unmap())
					}
				}
			}
		}
	}
	if _, err := etiq.Certificat(dossier, []string{nom, nom + ".local"}, adresses, renouveler, time.Now()); err != nil {
		return err
	}
	empreinte, err := etiq.EmpreinteCertificat(dossier)
	if err != nil {
		return err
	}
	fmt.Fprintf(sortie, "SHA-256 %s\n", empreinte)
	return nil
}

// ecrireEtiquette écrit le PDF : Wi‑Fi du hub une fois rattaché, sinon
// celui de l'installation. Un fichier existant n'est jamais écrasé.
func ecrireEtiquette(sortie io.Writer, dossier, chemin, format, langue string) error {
	e := etiq.Etiquette{Adresse: etiq.AdresseWifi}
	if r, err := agent.LireReglages(dossier); err == nil && r.Version > 0 && r.WifiNom != "" {
		e.SSID, e.MotDePasse = r.WifiNom, r.WifiMotDePasse
	} else if inst, err := agent.LireInstallation(cheminInstallation); err == nil {
		e.SSID, e.MotDePasse = inst.WifiSSID, inst.WifiMdp
	}
	if e.SSID == "" {
		return fmt.Errorf("etiquette : Wi‑Fi de gestion inconnu (%s)", cheminInstallation)
	}
	if l, ok, _ := agentclient.LireEtat(cheminEtat(dossier)); ok && l.Nom != "" {
		e.Nom = l.Nom
	} else if e.Nom, _ = os.Hostname(); e.Nom == "" {
		e.Nom = e.SSID
	}
	e.Empreinte, _ = etiq.EmpreinteCertificat(dossier) // sans certificat : ligne omise

	b, err := etiq.PDF(e, format, langue)
	if err != nil {
		return err
	}
	if chemin == "-" {
		_, err := sortie.Write(b)
		return err
	}
	f, err := os.OpenFile(chemin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("etiquette : %w", err)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
