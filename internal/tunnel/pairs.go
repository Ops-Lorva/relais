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

// pairDuHub est un pair déclaré sur le device du hub.
type pairDuHub struct {
	cle string // clé publique, hexadécimal (format uapi)
	ips []netip.Addr
}

// EtatPair est l'état WireGuard du pair d'un boîtier.
type EtatPair struct {
	DernierHandshake time.Time // zéro : jamais
	Recus, Emis      uint64    // octets
}

// cleHex convertit une clé publique WireGuard base64 en hexadécimal.
func cleHex(cle string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(cle)
	if err != nil || len(b) != 32 {
		return "", fmt.Errorf("tunnel: clé WireGuard invalide %q", cle)
	}
	return hex.EncodeToString(b), nil
}

// AjouterPair déclare la clé publique WireGuard du boîtier et son IP ; un
// pair déjà déclaré pour ce boîtier est remplacé.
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

// poserPair déclare (ou remplace) le pair du boîtier avec les IP données.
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

// RetirerPair retire le pair du boîtier ; sans effet s'il n'en a pas. Un
// boîtier révoqué n'est plus attendu par une renumérotation en cours, qui
// se termine s'il était le dernier.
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

// chargerPairs déclare les boîtiers non révoqués qui ont une clé
// WireGuard, avec leur IP et, pendant une renumérotation, leur IP cible.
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

// adresses rend les adresses valides parmi les textes donnés.
func adresses(textes ...string) []netip.Addr {
	var r []netip.Addr
	for _, s := range textes {
		if a, err := netip.ParseAddr(s); err == nil {
			r = append(r, a)
		}
	}
	return r
}

// EtatPairs rend, par boîtier, le dernier handshake et les octets reçus et
// émis de son pair ; vide si le tunnel est inactif.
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
