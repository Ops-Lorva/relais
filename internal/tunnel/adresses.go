package tunnel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// reseauDefaut serves as long as the tunnel_reseau setting is absent.
var reseauDefaut = netip.MustParsePrefix("10.77.0.0/24")

// ErrReseauPlein is returned when the tunnel network has no free address left.
var ErrReseauPlein = errors.New("tunnel: réseau plein")

// requeteur is *sql.DB or *sql.Tx.
type requeteur interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// ValiderReseau checks that a network suits the tunnel: private IPv4,
// given by its network address, from /16 to /28.
func ValiderReseau(p netip.Prefix) error {
	switch {
	case !p.IsValid() || !p.Addr().Is4():
		return fmt.Errorf("réseau %s : IPv4 attendu", p)
	case !p.Addr().IsPrivate():
		return fmt.Errorf("réseau %s : réseau privé attendu", p)
	case p.Masked() != p:
		return fmt.Errorf("réseau %s : adresse de réseau attendue (%s)", p, p.Masked())
	case p.Bits() < 16 || p.Bits() > 28:
		return fmt.Errorf("réseau %s : de /16 à /28", p)
	}
	return nil
}

// adresseHub returns the hub's address in network p: the first.
func adresseHub(p netip.Prefix) netip.Addr {
	return p.Masked().Addr().Next()
}

// diffusion returns the last address of network p.
func diffusion(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	n |= 1<<(32-p.Bits()) - 1
	return netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)})
}

// Reseaux returns the tunnel's current network and, during a
// renumbering, the old one.
func (t *Tunnel) Reseaux(ctx context.Context) (courant netip.Prefix, ancien *netip.Prefix, err error) {
	return lireReseaux(ctx, t.d.DB)
}

func lireReseaux(ctx context.Context, q requeteur) (courant netip.Prefix, ancien *netip.Prefix, err error) {
	texte, err := lireTexte(ctx, q, cleReseau)
	if err != nil {
		return netip.Prefix{}, nil, err
	}
	courant = reseauDefaut
	if texte != "" {
		if courant, err = netip.ParsePrefix(texte); err != nil {
			return netip.Prefix{}, nil, fmt.Errorf("tunnel: %s=%q : %w", cleReseau, texte, err)
		}
	}
	texte, err = lireTexte(ctx, q, cleReseauAncien)
	if err != nil || texte == "" {
		return courant, nil, err
	}
	a, err := netip.ParsePrefix(texte)
	if err != nil {
		return netip.Prefix{}, nil, fmt.Errorf("tunnel: %s=%q : %w", cleReseauAncien, texte, err)
	}
	return courant, &a, nil
}

// lireTexte reads a setting in clear; absent → "".
func lireTexte(ctx context.Context, q requeteur, cle string) (string, error) {
	var v []byte
	err := q.QueryRowContext(ctx, `SELECT valeur FROM reglages WHERE cle = ?`, cle).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return strings.TrimSpace(string(v)), err
}

// ecrireTexte writes a setting in clear.
func ecrireTexte(ctx context.Context, q requeteur, cle, valeur string) error {
	_, err := q.ExecContext(ctx,
		`INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 0)
		 ON CONFLICT (cle) DO UPDATE SET valeur = excluded.valeur, chiffre = 0`, cle, valeur)
	return err
}

// lireVersion returns the version of the tunnel configuration.
func lireVersion(ctx context.Context, q requeteur) (int64, error) {
	texte, err := lireTexte(ctx, q, cleVersion)
	if err != nil || texte == "" {
		return 0, err
	}
	return strconv.ParseInt(texte, 10, 64)
}

// incrementerVersion increments the tunnel version and returns it.
func incrementerVersion(ctx context.Context, q requeteur) (int64, error) {
	v, err := lireVersion(ctx, q)
	if err != nil {
		return 0, err
	}
	v++
	return v, ecrireTexte(ctx, q, cleVersion, strconv.FormatInt(v, 10))
}

// AttribuerIP reserves, in tx, the first address of the current network
// from .2 that no box has ever had nor must receive (revoked ones and
// history included: an address is not reused).
func (t *Tunnel) AttribuerIP(ctx context.Context, tx *sql.Tx) (netip.Addr, error) {
	courant, _, err := lireReseaux(ctx, tx)
	if err != nil {
		return netip.Addr{}, err
	}
	return ipLibre(ctx, tx, courant, nil)
}

// ipLibre returns the first free address of reseau, excluding the
// addresses taken in the database and the reservees.
func ipLibre(ctx context.Context, q requeteur, reseau netip.Prefix, reservees map[netip.Addr]bool) (netip.Addr, error) {
	lignes, err := q.QueryContext(ctx, `
		SELECT ip_tunnel FROM boitiers WHERE ip_tunnel IS NOT NULL
		UNION SELECT ip_tunnel_cible FROM boitiers WHERE ip_tunnel_cible IS NOT NULL
		UNION SELECT ip FROM boitier_ips`)
	if err != nil {
		return netip.Addr{}, err
	}
	defer lignes.Close()
	prises := map[netip.Addr]bool{}
	for lignes.Next() {
		var s string
		if err := lignes.Scan(&s); err != nil {
			return netip.Addr{}, err
		}
		if a, err := netip.ParseAddr(s); err == nil {
			prises[a] = true
		}
	}
	if err := lignes.Err(); err != nil {
		return netip.Addr{}, err
	}
	fin := diffusion(reseau)
	for a := adresseHub(reseau).Next(); a.IsValid() && a.Less(fin); a = a.Next() {
		if !prises[a] && !reservees[a] {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w : %s", ErrReseauPlein, reseau)
}
