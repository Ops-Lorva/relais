package bastion

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Lignes de reglages du port d'écoute et de l'adresse publiée, choisis
// dans Réglages → Réseau ; absentes ou vides, l'environnement
// (RELAIS_SSH_LISTEN, RELAIS_SSH_HOST) vaut.
const (
	reglagePort    = "ssh_port"
	reglageAdresse = "ssh_adresse"
)

// Erreurs de saisie de EnregistrerPublication.
var (
	ErrPort    = errors.New("bastion: port invalide")
	ErrAdresse = errors.New("bastion: adresse publiée invalide")
)

// Publication dit où le rebond SSH écoute et comment le joindre.
type Publication struct {
	Coupe  bool   // RELAIS_SSH_LISTEN=off : ni écoute, ni réglage
	Ecoute string // adresse d'écoute, [hôte]:port
	Port   string // port d'écoute
	// Adresse est l'adresse publiée en base, hôte[:port] ; vide, celle
	// de l'environnement, AdresseDefaut.
	Adresse, AdresseDefaut string
	Hote                   string // hôte publié, vide s'il n'est pas connu
	PortPublie             string // port publié : celui de l'adresse, sinon Port
}

// LirePublication rend l'écoute et l'adresse publiée du rebond : les
// valeurs en base passent devant celles de l'environnement.
func LirePublication(ctx context.Context, d *app.Deps) (Publication, error) {
	p := Publication{Coupe: d.Cfg.SSHListen == ""}
	if p.Coupe {
		return p, nil
	}
	hoteEcoute, port, err := net.SplitHostPort(d.Cfg.SSHListen)
	if err != nil {
		return p, err
	}
	enBase, err := lireTexte(ctx, d, reglagePort)
	if err != nil {
		return p, err
	}
	if enBase != "" {
		port = enBase
	}
	p.Port, p.Ecoute = port, net.JoinHostPort(hoteEcoute, port)

	if u, err := url.Parse(d.Cfg.URLPublique); err == nil {
		p.Hote = u.Hostname()
	}
	portPublie := ""
	if d.Cfg.SSHHote != "" {
		p.Hote, portPublie = d.Cfg.SSHHote, d.Cfg.SSHPort
		p.AdresseDefaut = joindre(d.Cfg.SSHHote, d.Cfg.SSHPort)
	}
	if p.Adresse, err = lireTexte(ctx, d, reglageAdresse); err != nil {
		return p, err
	}
	if p.Adresse != "" {
		if h, pt, err := decouperAdresse(p.Adresse); err == nil {
			p.Hote, portPublie = h, pt
		}
	}
	p.PortPublie = portPublie
	if p.PortPublie == "" {
		p.PortPublie = p.Port
	}
	return p, nil
}

// EnregistrerPublication écrit le port d'écoute et l'adresse publiée
// (vide : celle de l'environnement), après les avoir vérifiés ; rien
// n'est écrit si l'un des deux est refusé.
func EnregistrerPublication(ctx context.Context, d *app.Deps, port, adresse string) error {
	if !portValide(port) {
		return ErrPort
	}
	if adresse != "" {
		if _, _, err := decouperAdresse(adresse); err != nil {
			return ErrAdresse
		}
	}
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for cle, v := range map[string]string{reglagePort: port, reglageAdresse: adresse} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
			ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cle, []byte(v)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func lireTexte(ctx context.Context, d *app.Deps, cle string) (string, error) {
	v, _, err := store.LireReglage(ctx, d.DB, cle)
	return string(v), err
}

// portValide dit si v est un port TCP, en chiffres seulement.
func portValide(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == v
}

// decouperAdresse découpe une adresse publiée comme RELAIS_SSH_HOST, en
// n'acceptant pour l'hôte qu'une IP ou un nom fait de lettres, chiffres,
// points, tirets et soulignés, sans tiret en tête : rien qui puisse
// casser une ligne de ssh_config ou passer pour une option de ssh.
func decouperAdresse(v string) (hote, port string, err error) {
	hote, port, err = app.HoteSSH(v)
	if err != nil {
		return "", "", err
	}
	if !HoteSur(hote) {
		return "", "", ErrAdresse
	}
	return hote, port, nil
}

// HoteSur dit si h peut s'écrire tel quel dans ssh_config et sur une
// ligne de commande ssh : une IP sans zone (la zone d'une IPv6 accepte
// n'importe quel texte), ou un nom de lettres et chiffres ASCII, points,
// tirets et soulignés, qui ne commence pas par un tiret.
func HoteSur(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Zone() == ""
	}
	if h == "" || len(h) > 253 || h[0] == '-' {
		return false
	}
	for _, c := range h {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// joindre rend hôte[:port], l'IPv6 entre crochets si un port suit.
func joindre(hote, port string) string {
	if port == "" {
		return hote
	}
	return net.JoinHostPort(hote, port)
}
