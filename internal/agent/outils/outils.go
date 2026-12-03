// Package outils porte les outils locaux du boîtier : capture (tshark,
// dumpcap), scan (nmap), ping, traceroute, résolution DNS. Chaque commande
// passe par un systeme.Executeur, arguments séparés. Captures et scans
// sont gardés sur disque (captures/, scans/). Tâche 5 pour le corps.
package outils

import (
	"context"
	"errors"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/systeme"
)

// Capture demande une capture de paquets. Le filtre est vérifié par
// dumpcap -f … -d avant de lancer quoi que ce soit.
type Capture struct {
	Interface, Filtre string
	Duree             time.Duration
	TailleMax         int64 // octets
}

// Scan demande un scan nmap.
type Scan struct {
	Profil string // "decouverte" | "ports-courants" | "ssh-telnet"
	Cible  string // CIDR ou IP
}

// Hote est un hôte trouvé par un scan.
type Hote struct {
	IP, MAC, Fabricant, Nom string
	Ports                   []int
	Banniere                string
}

// Resultat est le résultat d'un outil, en cours ou fini.
type Resultat struct {
	ID, Type   string // Type : "capture" | "scan" | "ping" | "traceroute" | "dns"
	Debut, Fin int64  // Fin = 0 : en cours
	Lignes     []string
	Fichier    string // capture : fichier pcapng dans captures/
	Hotes      []Hote
	Erreur     string
}

// Outils lance et suit les outils du boîtier.
type Outils interface {
	Capturer(ctx context.Context, c Capture) (id string, err error)
	Scanner(ctx context.Context, s Scan) (id string, err error)
	Ping(ctx context.Context, cible string, n int) (id string, err error)
	Traceroute(ctx context.Context, cible string) (id string, err error)
	Resoudre(ctx context.Context, nom, serveur string) (Resultat, error)
	// Suivre rend les lignes au fil de l'eau (canal fermé à la fin), puis
	// le résultat.
	Suivre(id string) (<-chan string, func() Resultat, error)
	Arreter(id string) error
	// Liste rend les derniers résultats (captures et scans gardés sur disque).
	Liste() []Resultat
}

// Nouveau rend les outils, qui écrivent sous dossier (état de l'agent).
func Nouveau(dossier string, x systeme.Executeur) Outils { return bouchon{} }

type bouchon struct{}

func (bouchon) Capturer(context.Context, Capture) (string, error)  { return "", errors.ErrUnsupported }
func (bouchon) Scanner(context.Context, Scan) (string, error)      { return "", errors.ErrUnsupported }
func (bouchon) Ping(context.Context, string, int) (string, error)  { return "", errors.ErrUnsupported }
func (bouchon) Traceroute(context.Context, string) (string, error) { return "", errors.ErrUnsupported }
func (bouchon) Resoudre(context.Context, string, string) (Resultat, error) {
	return Resultat{}, errors.ErrUnsupported
}
func (bouchon) Suivre(string) (<-chan string, func() Resultat, error) {
	return nil, nil, errors.ErrUnsupported
}
func (bouchon) Arreter(string) error { return errors.ErrUnsupported }
func (bouchon) Liste() []Resultat    { return nil }
