package tunnel

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// pairDuHub is a peer declared on the hub's device.
type pairDuHub struct {
	cle string // public key, hexadecimal (uapi format)
	ips []netip.Addr
}

// EtatPair is the WireGuard state of a box's peer.
type EtatPair struct {
	DernierHandshake time.Time // zero: never
	Recus, Emis      uint64    // bytes
}

// cleHex converts a base64 WireGuard public key to hexadecimal.
func cleHex(cle string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(cle)
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("tunnel: clé WireGuard invalide %q", cle)
	}
	return hex.EncodeToString(b), nil
}

// AjouterPair declares the box's WireGuard public key and its IP; a peer
// already declared for this box is replaced.
func (t *Tunnel) AjouterPair(ctx context.Context, boitierID int64, cle string, ip netip.Addr) error {
	if !t.Actif() {
		return ErrInactif
	}
	h, err := cleHex(cle)
	if err != nil {
		return err
	}
	return t.poserPair(boitierID, h, []netip.Addr{ip})
}

// poserPair declares (or replaces) the box's peer with the given IPs.
func (t *Tunnel) poserPair(boitierID int64, h string, ips []netip.Addr) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev == nil {
		return ErrInactif
	}
	var b strings.Builder
	if ancien, ok := t.pairs[boitierID]; ok && ancien.cle != h {
		fmt.Fprintf(&b, "public_key=%s\nremove=true\n", ancien.cle)
	}
	fmt.Fprintf(&b, "public_key=%s\nreplace_allowed_ips=true\n", h)
	for _, ip := range ips {
		fmt.Fprintf(&b, "allowed_ip=%s/32\n", ip)
	}
	if err := t.dev.IpcSet(b.String()); err != nil {
		return fmt.Errorf("tunnel: pair du boîtier %d : %w", boitierID, err)
	}
	t.pairs[boitierID] = pairDuHub{cle: h, ips: ips}
	return nil
}

// RetirerPair removes the box's peer; no effect if it has none. A revoked
// box is no longer awaited by a renumbering in progress, which ends if it
// was the last one.
func (t *Tunnel) RetirerPair(ctx context.Context, boitierID int64) error {
	if err := t.retirerPair(boitierID); err != nil {
		return err
	}
	t.terminerSiFini(ctx)
	return nil
}

func (t *Tunnel) retirerPair(boitierID int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dev == nil {
		return ErrInactif
	}
	p, ok := t.pairs[boitierID]
	if !ok {
		return nil
	}
	if err := t.dev.IpcSet("public_key=" + p.cle + "\nremove=true\n"); err != nil {
		return fmt.Errorf("tunnel: retrait du pair du boîtier %d : %w", boitierID, err)
	}
	delete(t.pairs, boitierID)
	return nil
}

// chargerPairs declares the non-revoked boxes that have a WireGuard key,
// with their IP and, during a renumbering, their target IP.
func (t *Tunnel) chargerPairs(ctx context.Context) error {
	lignes, err := t.d.DB.QueryContext(ctx, `
		SELECT id, cle_wg, IFNULL(ip_tunnel, ''), IFNULL(ip_tunnel_cible, '') FROM boitiers
		WHERE revoque_le IS NULL AND cle_wg IS NOT NULL AND cle_wg <> ''`)
	if err != nil {
		return err
	}
	type ligne struct {
		id        int64
		cle       string
		ip, cible string
	}
	var tous []ligne
	for lignes.Next() {
		var l ligne
		if err := lignes.Scan(&l.id, &l.cle, &l.ip, &l.cible); err != nil {
			lignes.Close()
			return err
		}
		tous = append(tous, l)
	}
	lignes.Close()
	if err := lignes.Err(); err != nil {
		return err
	}
	for _, l := range tous {
		h, err := cleHex(l.cle)
		if err != nil {
			log.Printf("tunnel: boîtier %d ignoré : %v", l.id, err)
			continue
		}
		if err := t.poserPair(l.id, h, adresses(l.ip, l.cible)); err != nil {
			return err
		}
	}
	return nil
}

// adresses returns the valid addresses among the given texts.
func adresses(textes ...string) []netip.Addr {
	var r []netip.Addr
	for _, s := range textes {
		if a, err := netip.ParseAddr(s); err == nil {
			r = append(r, a)
		}
	}
	return r
}

// EtatPairs returns, per box, the last handshake and the bytes received
// and sent by its peer; empty if the tunnel is inactive.
func (t *Tunnel) EtatPairs() map[int64]EtatPair {
	t.mu.Lock()
	dev := t.dev
	parCle := make(map[string]int64, len(t.pairs))
	for id, p := range t.pairs {
		parCle[p.cle] = id
	}
	t.mu.Unlock()
	etats := map[int64]EtatPair{}
	if dev == nil {
		return etats
	}
	conf, err := dev.IpcGet()
	if err != nil {
		return etats
	}
	var id int64
	var e EtatPair
	courant := false
	fin := func() {
		if courant {
			etats[id] = e
		}
	}
	s := bufio.NewScanner(strings.NewReader(conf))
	for s.Scan() {
		cle, valeur, _ := strings.Cut(s.Text(), "=")
		switch cle {
		case "public_key":
			fin()
			id, courant = parCle[valeur]
			e = EtatPair{}
		case "last_handshake_time_sec":
			if n, _ := strconv.ParseInt(valeur, 10, 64); n > 0 {
				e.DernierHandshake = time.Unix(n, 0)
			}
		case "rx_bytes":
			e.Recus, _ = strconv.ParseUint(valeur, 10, 64)
		case "tx_bytes":
			e.Emis, _ = strconv.ParseUint(valeur, 10, 64)
		}
	}
	fin()
	return etats
}
