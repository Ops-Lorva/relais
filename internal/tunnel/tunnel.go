// Package tunnel sert le tunnel WireGuard du hub, en espace utilisateur :
// wireguard-go sur une pile réseau gVisor, dans le processus, sans
// privilège. Les boîtiers joignent /agent/v1 par le tunnel, à l'adresse .1
// du réseau du tunnel. Sans RELAIS_WG_ENDPOINT, le tunnel reste inactif,
// n'ouvre aucune socket et les boîtiers passent par l'URL publique.
package tunnel

import (
	"bufio"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/store"
)

// ErrInactif est rendue par les opérations d'un tunnel inactif.
var ErrInactif = errors.New("tunnel: inactif")

// Clés de la table reglages.
const (
	cleReseau       = "tunnel_reseau"
	cleReseauAncien = "tunnel_reseau_ancien"
	cleVersion      = "tunnel_version"
	cleClePrivee    = "wg_cle_privee" // scellée
)

// Tunnel est le serveur WireGuard du hub ; il implémente app.Tunnel.
type Tunnel struct {
	d *app.Deps

	mu       sync.Mutex
	actif    bool
	dev      *device.Device
	pile     *pile
	cle      *ecdh.PrivateKey
	port     int                 // port UDP d'écoute effectif
	pairs    map[int64]pairDuHub // boîtier → pair déclaré
	fini     chan struct{}       // fermé quand le tunnel démarré est arrêté
	crochets sync.Once
	renum    sync.Mutex // une renumérotation à la fois
}

var _ app.Tunnel = (*Tunnel)(nil)

// New rend le tunnel du hub, configuré d'après d.Cfg et les réglages.
func New(d *app.Deps) (*Tunnel, error) {
	return &Tunnel{d: d, pairs: map[int64]pairDuHub{}}, nil
}

type cleViaTunnel struct{}

// ViaTunnel dit si la requête dont ctx est le contexte est arrivée par le
// tunnel. Sa RemoteAddr est alors l'IP de tunnel du pair, jamais un
// X-Forwarded-For.
func ViaTunnel(ctx context.Context) bool {
	v, _ := ctx.Value(cleViaTunnel{}).(bool)
	return v
}

// SourceAdmise lit l'adresse de distante (RemoteAddr) et dit si elle est
// admise pour le boîtier d'IP de tunnel ip, ou cible pendant une
// renumérotation. Hors tunnel, toute adresse l'est ; par le tunnel,
// RemoteAddr est l'IP de tunnel du pair, qui doit être celle du boîtier.
func SourceAdmise(ctx context.Context, distante, ip, cible string) (netip.Addr, bool) {
	var adresse netip.Addr
	if ap, err := netip.ParseAddrPort(distante); err == nil {
		adresse = ap.Addr().Unmap()
	}
	if !ViaTunnel(ctx) {
		return adresse, true
	}
	return adresse, adresse.IsValid() && (adresse.String() == ip || adresse.String() == cible)
}

// AvecViaTunnel marque ctx comme celui d'une requête arrivée par le tunnel.
func AvecViaTunnel(ctx context.Context) context.Context {
	return context.WithValue(ctx, cleViaTunnel{}, true)
}

// Demarrer monte le tunnel et y sert agents (le gestionnaire de /agent/v1)
// en arrière-plan jusqu'à la fin de ctx. Sans tunnel configuré, ne fait
// rien ; une erreur dit que le tunnel configuré n'a pas pu monter.
func (t *Tunnel) Demarrer(ctx context.Context, agents http.Handler) error {
	if t.d.Cfg.WGEndpoint == "" {
		return nil
	}
	_, portTexte, err := net.SplitHostPort(t.d.Cfg.EcouteAgents)
	if err != nil {
		return fmt.Errorf("RELAIS_AGENT_LISTEN=%q : %w", t.d.Cfg.EcouteAgents, err)
	}
	portAgents, err := strconv.ParseUint(portTexte, 10, 16)
	if err != nil {
		return fmt.Errorf("RELAIS_AGENT_LISTEN=%q : port invalide", t.d.Cfg.EcouteAgents)
	}
	cle, err := t.cleHub(ctx)
	if err != nil {
		return err
	}
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil {
		return err
	}

	p, err := nouvellePile()
	if err != nil {
		return err
	}
	for _, r := range []*netip.Prefix{&courant, ancien} {
		if r == nil {
			continue
		}
		if err := p.ajouterAdresse(adresseHub(*r)); err != nil {
			p.Close()
			return err
		}
	}
	dev := device.NewDevice(p, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "tunnel: "))
	if err := dev.IpcSet(fmt.Sprintf("private_key=%x\nlisten_port=%d\n", cle.Bytes(), t.d.Cfg.WGPort)); err != nil {
		dev.Close()
		return err
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return err
	}
	port, err := portEcoute(dev)
	if err != nil {
		dev.Close()
		return err
	}
	ecoute, err := p.ecouter(uint16(portAgents))
	if err != nil {
		dev.Close()
		return fmt.Errorf("tunnel: écoute %d : %w", portAgents, err)
	}

	t.mu.Lock()
	t.actif, t.dev, t.pile, t.cle, t.port = true, dev, p, cle, port
	t.pairs = map[int64]pairDuHub{}
	t.fini = make(chan struct{})
	fini := t.fini
	t.mu.Unlock()

	if err := t.chargerPairs(ctx); err != nil {
		t.arreter()
		ecoute.Close()
		close(fini)
		return err
	}

	srv := &http.Server{
		Handler:           agents,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return AvecViaTunnel(ctx)
		},
	}
	go srv.Serve(ecoute)
	go func() {
		<-ctx.Done()
		srv.Close()
		t.arreter()
		close(fini)
	}()
	t.brancherCrochets()
	log.Printf("tunnel: WireGuard sur UDP %d, agents sur %s:%d", port, adresseHub(courant), portAgents)
	return nil
}

// arreter ferme le device et la pile.
func (t *Tunnel) arreter() {
	t.mu.Lock()
	dev := t.dev
	t.actif, t.dev, t.pile, t.port = false, nil, nil, 0
	t.mu.Unlock()
	if dev != nil {
		dev.Close()
	}
}

// attendreArret attend la fin d'un tunnel démarré dont le contexte est fini.
func (t *Tunnel) attendreArret() {
	t.mu.Lock()
	fini := t.fini
	t.mu.Unlock()
	if fini != nil {
		<-fini
	}
}

// Actif dit si le tunnel est configuré et démarré.
func (t *Tunnel) Actif() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.actif
}

// ClePublique rend la clé publique WireGuard du hub (base64), vide tant
// que le tunnel n'est pas démarré.
func (t *Tunnel) ClePublique() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cle == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(t.cle.PublicKey().Bytes())
}

// portUDP rend le port UDP d'écoute effectif, 0 si le tunnel est inactif.
func (t *Tunnel) portUDP() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.port
}

// portEcoute lit le port UDP effectif du device (RELAIS_WG_PORT, ou celui
// tiré par le système pour 0).
func portEcoute(dev *device.Device) (int, error) {
	conf, err := dev.IpcGet()
	if err != nil {
		return 0, err
	}
	s := bufio.NewScanner(strings.NewReader(conf))
	for s.Scan() {
		if v, ok := strings.CutPrefix(s.Text(), "listen_port="); ok {
			return strconv.Atoi(v)
		}
	}
	return 0, errors.New("tunnel: port d'écoute inconnu")
}

// cleHub lit la clé privée du hub, ou la crée, scellée, au premier
// démarrage. Créer la clé change la configuration des boîtiers : la
// version du tunnel est incrémentée.
func (t *Tunnel) cleHub(ctx context.Context) (*ecdh.PrivateKey, error) {
	scellee, _, err := store.LireReglage(ctx, t.d.DB, cleClePrivee)
	if err != nil {
		return nil, err
	}
	if scellee == nil {
		cle, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		s, err := t.d.Cles.Sceller(cle.Bytes())
		if err != nil {
			return nil, err
		}
		tx, err := t.d.DB.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		res, err := tx.ExecContext(ctx, `INSERT INTO reglages (cle, valeur, chiffre) VALUES (?, ?, 1) ON CONFLICT (cle) DO NOTHING`, cleClePrivee, s)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			if _, err := incrementerVersion(ctx, tx); err != nil {
				return nil, err
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		if scellee, _, err = store.LireReglage(ctx, t.d.DB, cleClePrivee); err != nil {
			return nil, err
		}
	}
	brute, err := t.d.Cles.Ouvrir(scellee)
	if err != nil {
		return nil, fmt.Errorf("tunnel: clé privée du hub : %w", err)
	}
	return ecdh.X25519().NewPrivateKey(brute)
}

// ConfigBoitier rend la configuration de tunnel à remettre au boîtier :
// son adresse cible pendant une renumérotation, sinon son adresse.
func (t *Tunnel) ConfigBoitier(ctx context.Context, boitierID int64) (agentproto.Tunnel, error) {
	if !t.Actif() {
		return agentproto.Tunnel{}, ErrInactif
	}
	var ip, cible *string
	err := t.d.DB.QueryRowContext(ctx, `SELECT ip_tunnel, ip_tunnel_cible FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&ip, &cible)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	texte := ""
	switch {
	case cible != nil && *cible != "":
		texte = *cible
	case ip != nil:
		texte = *ip
	}
	a, err := netip.ParseAddr(texte)
	if err != nil {
		return agentproto.Tunnel{}, fmt.Errorf("tunnel: boîtier %d sans adresse de tunnel", boitierID)
	}
	courant, ancien, err := t.Reseaux(ctx)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	reseau := courant
	if !courant.Contains(a) && ancien != nil && ancien.Contains(a) {
		reseau = *ancien
	}
	version, err := lireVersion(ctx, t.d.DB)
	if err != nil {
		return agentproto.Tunnel{}, err
	}
	hote, portTexte, _ := net.SplitHostPort(t.d.Cfg.WGEndpoint)
	port, _ := strconv.Atoi(portTexte)
	_, portAgents, _ := net.SplitHostPort(t.d.Cfg.EcouteAgents)
	return agentproto.Tunnel{
		Version: version,
		IP:      a.String(),
		Reseau:  reseau.String(),
		WireGuard: agentproto.ConfigWG{
			ClePublique:   t.ClePublique(),
			PointAcces:    hote,
			Port:          port,
			IPsAutorisees: []string{reseau.String()},
		},
		URLAgent:   "http://" + net.JoinHostPort(adresseHub(reseau).String(), portAgents) + "/agent/v1",
		URLSecours: t.d.Cfg.URLAgent,
	}, nil
}
