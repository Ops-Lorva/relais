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

// reglages rows of the listening port and the published address, chosen
// in Settings → Network; missing or empty, the environment
// (RELAIS_SSH_LISTEN, RELAIS_SSH_HOST) applies.
const (
	reglagePort    = "ssh_port"
	reglageAdresse = "ssh_adresse"
)

// Input errors of EnregistrerPublication.
var (
	ErrPort    = errors.New("bastion: port invalide")
	ErrAdresse = errors.New("bastion: adresse publiée invalide")
)

// Publication says where the SSH jump listens and how to reach it.
type Publication struct {
	Coupe  bool   // RELAIS_SSH_LISTEN=off: neither listening nor setting
	Ecoute string // listening address, [host]:port
	Port   string // listening port
	// Adresse is the address published in the database, host[:port]; empty,
	// the environment's, AdresseDefaut.
	Adresse, AdresseDefaut string
	Hote                   string // published host, empty if it is not known
	PortPublie             string // published port: the address's, otherwise Port
}

// LirePublication returns the jump's listening and published address:
// the values in the database go before those of the environment.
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

// EnregistrerPublication writes the listening port and the published
// address (empty: the environment's), after checking them; nothing is
// written if either is refused.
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

// portValide says whether v is a TCP port, in digits only.
func portValide(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= 1 && n <= 65535 && strconv.Itoa(n) == v
}

// decouperAdresse splits a published address like RELAIS_SSH_HOST, only
// accepting for the host an IP or a name made of letters, digits, dots,
// hyphens and underscores, without a leading hyphen: nothing that could
// break an ssh_config line or pass for an ssh option.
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

// HoteSur says whether h can be written as is in ssh_config and on an ssh
// command line: an IP without a zone (an IPv6 zone accepts any text), or
// a name of ASCII letters and digits, dots, hyphens and underscores, that
// does not start with a hyphen.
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

// joindre returns host[:port], the IPv6 in brackets if a port follows.
func joindre(hote, port string) string {
	if port == "" {
		return hote
	}
	return net.JoinHostPort(hote, port)
}
