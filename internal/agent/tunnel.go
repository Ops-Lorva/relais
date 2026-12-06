package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Interface WireGuard du boîtier.
const (
	NomInterface    = "relais0"
	MTUTunnel       = 1380
	KeepaliveTunnel = 25 * time.Second

	// delaiHandshake : sans handshake depuis ce délai, l'UDP ne passe pas.
	delaiHandshake = 3 * time.Minute
	// periodeRessai : après un échec de configuration, délai avant de
	// réessayer le tunnel.
	periodeRessai = 5 * time.Minute
	periodeVerif  = 30 * time.Second
)

// Causes d'un tunnel inactif, remontées dans etat.tunnel.cause.
const (
	CauseUDPBloque = "udp_bloque"
	CauseNoyau     = "noyau"
	CauseConfig    = "config"
)

// ErrNoyau : le noyau n'a pas WireGuard (module absent).
var ErrNoyau = errors.New("agent: WireGuard absent du noyau")

// ErrPointAcces : le point d'accès du hub ne se résout pas (DNS du site
// muet) ; rien n'a été touché sur l'interface.
var ErrPointAcces = errors.New("point d'accès")

// ConfigInterface est la configuration complète de l'interface WireGuard.
type ConfigInterface struct {
	Nom       string
	ClePrivee string       // base64
	Adresse   netip.Prefix // IP du boîtier, longueur du réseau du tunnel
	MTU       int
	Pair      ConfigPair
}

// ConfigPair est le pair unique de l'interface : le hub.
type ConfigPair struct {
	ClePublique   string
	PointAcces    string // hôte:port, résolu à chaque configuration
	IPsAutorisees []netip.Prefix
	Keepalive     time.Duration
}

// LienWG configure et lit l'interface WireGuard : le noyau en production,
// un faux dans les tests.
type LienWG interface {
	// Configurer pose cfg en entier (interface créée au besoin) ; idempotent.
	Configurer(cfg ConfigInterface) error
	Etat() (agentproto.EtatTunnel, error)
}

// Tunnel suit le tunnel du boîtier vers le hub : configuration reçue,
// interface, cause d'un tunnel inactif, URL du hub à essayer.
type Tunnel struct {
	dossier string
	lien    LienWG
	e       *agentclient.EtatLocal

	maintenant func() time.Time

	mu          sync.Mutex
	pose        bool   // dernière configuration posée sans erreur
	cause       string // "" | CauseUDPBloque | CauseNoyau | CauseConfig
	configureLe time.Time
	// aAcquitter est le dernier accusé tunnel.ok, renvoyé à la connexion
	// suivante : la nouvelle adresse peut couper la connexion avant qu'il
	// parte.
	aAcquitter *agentproto.TunnelOK
}

// NouveauTunnel rend le tunnel décrit par e.Tunnel, sans rien configurer :
// voir Monter. dossier contient agent.json.
func NouveauTunnel(dossier string, lien LienWG, e *agentclient.EtatLocal) *Tunnel {
	return &Tunnel{dossier: dossier, lien: lien, e: e, maintenant: time.Now}
}

// configuration valide m et en tire la configuration de l'interface.
func (t *Tunnel) configuration(m agentproto.Tunnel) (ConfigInterface, error) {
	ip, err := netip.ParseAddr(m.IP)
	if err != nil {
		return ConfigInterface{}, fmt.Errorf("tunnel : ip %q : %w", m.IP, err)
	}
	reseau, err := netip.ParsePrefix(m.Reseau)
	if err != nil || reseau.Masked() != reseau || !reseau.Contains(ip) {
		return ConfigInterface{}, fmt.Errorf("tunnel : réseau %q invalide pour %s", m.Reseau, ip)
	}
	wg := m.WireGuard
	if wg.ClePublique == "" || wg.PointAcces == "" || wg.Port <= 0 || wg.Port > 65535 {
		return ConfigInterface{}, errors.New("tunnel : pair WireGuard incomplet")
	}
	if m.URLAgent == "" {
		return ConfigInterface{}, errors.New("tunnel : url_agent manquante")
	}
	agentclient.VerrouEtat.Lock()
	cle := t.e.CleWGPrivee
	agentclient.VerrouEtat.Unlock()
	return ConfigInterface{
		Nom: NomInterface, ClePrivee: cle, Adresse: netip.PrefixFrom(ip, reseau.Bits()), MTU: MTUTunnel,
		Pair: ConfigPair{
			ClePublique: wg.ClePublique, PointAcces: net.JoinHostPort(wg.PointAcces, strconv.Itoa(wg.Port)),
			IPsAutorisees: []netip.Prefix{reseau}, Keepalive: KeepaliveTunnel,
		},
	}, nil
}

// Appliquer enregistre la configuration m dans agent.json puis configure
// l'interface. Une configuration valide reste enregistrée même si
// l'interface ne monte pas : elle sera réessayée. Idempotent.
func (t *Tunnel) Appliquer(m agentproto.Tunnel) error {
	cfg, err := t.configuration(m)
	if err != nil {
		return err
	}
	agentclient.VerrouEtat.Lock()
	t.e.Tunnel = &m
	if m.URLSecours != "" {
		t.e.URLSecours = m.URLSecours
	}
	err = agentclient.EcrireEtat(filepath.Join(t.dossier, "agent.json"), *t.e)
	agentclient.VerrouEtat.Unlock()
	if err != nil {
		return err
	}
	return t.configurer(cfg)
}

// Monter configure l'interface d'après agent.json, au démarrage du
// service (l'interface ne survit pas à un redémarrage du boîtier).
func (t *Tunnel) Monter() error {
	agentclient.VerrouEtat.Lock()
	m := t.e.Tunnel
	agentclient.VerrouEtat.Unlock()
	if m == nil {
		return nil
	}
	cfg, err := t.configuration(*m)
	if err != nil {
		t.mu.Lock()
		t.pose, t.cause = false, CauseConfig
		t.mu.Unlock()
		return err
	}
	return t.configurer(cfg)
}

func (t *Tunnel) configurer(cfg ConfigInterface) error {
	err := t.lien.Configurer(cfg)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.configureLe = t.maintenant()
	switch {
	case err == nil:
		t.pose, t.cause = true, ""
	case errors.Is(err, ErrNoyau):
		t.pose, t.cause = false, CauseNoyau
	default:
		t.pose, t.cause = false, CauseConfig
	}
	return err
}

// Gerer traite le message tunnel du hub : applique la configuration,
// l'acquitte par envoyer et demande la reconnexion par la nouvelle URL.
// Appliquer une nouvelle adresse coupe la connexion : l'accusé peut se
// perdre, il est donc renvoyé à la connexion suivante (Reacquitter).
func (t *Tunnel) Gerer(m agentproto.Message, envoyer func(agentproto.Message) error) error {
	var tm agentproto.Tunnel
	if err := m.Lire(&tm); err != nil {
		return err
	}
	if err := t.Appliquer(tm); err != nil {
		return err
	}
	t.mu.Lock()
	t.aAcquitter = &agentproto.TunnelOK{Version: tm.Version, IP: tm.IP}
	t.mu.Unlock()
	if ok, err := agentproto.Nouveau(agentproto.TTunnelOK, agentproto.TunnelOK{Version: tm.Version, IP: tm.IP}); err == nil {
		envoyer(ok)
	}
	return agentclient.ErrReconnecter
}

// Reacquitter renvoie, à la connexion qui suit une configuration, son
// accusé tunnel.ok ; à brancher sur agentclient.Client.SurConnecte. Le
// hub ignore un accusé déjà reçu.
func (t *Tunnel) Reacquitter(envoyer func(agentproto.Message) error) {
	t.mu.Lock()
	a := t.aAcquitter
	t.mu.Unlock()
	if a == nil {
		return
	}
	m, err := agentproto.Nouveau(agentproto.TTunnelOK, *a)
	if err != nil || envoyer(m) != nil {
		return
	}
	t.mu.Lock()
	if t.aAcquitter == a {
		t.aAcquitter = nil
	}
	t.mu.Unlock()
}

// URLs rend les URL du hub dans l'ordre d'essai : celle du tunnel s'il est
// configuré, puis celle de secours. Une URL en http:// n'est rendue
// qu'avec l'option explicite (agentclient.URLHubPermise), sauf celle du
// tunnel quand elle vise une adresse de son réseau : WireGuard la
// chiffre.
func (t *Tunnel) URLs() []string {
	agentclient.VerrouEtat.Lock()
	var tunnel, reseau string
	if t.e.Tunnel != nil {
		tunnel, reseau = t.e.Tunnel.URLAgent, t.e.Tunnel.Reseau
	}
	secours := t.e.URLSecours
	if secours == "" {
		secours = t.e.URLAgent
	}
	httpAutorise := t.e.HTTPAutorise
	agentclient.VerrouEtat.Unlock()
	if tunnel != "" && !agentclient.URLHubPermise(tunnel, httpAutorise || dansReseau(tunnel, reseau)) {
		tunnel = ""
	}
	if secours != "" && !agentclient.URLHubPermise(secours, httpAutorise) {
		secours = ""
	}
	t.mu.Lock()
	pose := t.pose
	t.mu.Unlock()
	var urls []string
	if pose && tunnel != "" {
		urls = append(urls, tunnel)
	}
	if secours != "" && secours != tunnel {
		urls = append(urls, secours)
	}
	return urls
}

// dansReseau dit si l'hôte de u est une adresse IP de reseau.
func dansReseau(u, reseau string) bool {
	p, err := netip.ParsePrefix(reseau)
	if err != nil {
		return false
	}
	h, err := url.Parse(u)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(h.Hostname())
	return err == nil && p.Contains(a.Unmap())
}

// Etat rend l'état du tunnel pour etat.tunnel ; nil sans configuration.
func (t *Tunnel) Etat() *agentproto.EtatTunnel {
	agentclient.VerrouEtat.Lock()
	configure := t.e.Tunnel != nil
	agentclient.VerrouEtat.Unlock()
	if !configure {
		return nil
	}
	t.mu.Lock()
	pose, cause := t.pose, t.cause
	t.mu.Unlock()
	if !pose {
		return &agentproto.EtatTunnel{Cause: cause}
	}
	et, err := t.lien.Etat()
	if err != nil {
		return &agentproto.EtatTunnel{Cause: CauseNoyau}
	}
	if cause != "" {
		et.Actif, et.Cause = false, cause
	}
	return &et
}

// Surveiller vérifie le tunnel toutes les 30 s et signale chaque
// changement de cause sur changements.
func (t *Tunnel) Surveiller(ctx context.Context, changements chan<- struct{}) {
	tic := time.NewTicker(periodeVerif)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic.C:
			if t.verifier() {
				select {
				case changements <- struct{}{}:
				default:
				}
			}
		}
	}
}

// verifier réessaie une configuration en échec toutes les 5 min, et
// reconfigure (nouvelle résolution du point d'accès) un tunnel sans
// handshake depuis 3 min. Rend vrai si la cause a changé.
func (t *Tunnel) verifier() bool {
	agentclient.VerrouEtat.Lock()
	var m *agentproto.Tunnel
	if t.e.Tunnel != nil {
		copie := *t.e.Tunnel
		m = &copie
	}
	agentclient.VerrouEtat.Unlock()
	if m == nil {
		return false
	}
	t.mu.Lock()
	avant, pose, depuis := t.cause, t.pose, t.maintenant().Sub(t.configureLe)
	t.mu.Unlock()

	if !pose {
		if depuis < periodeRessai {
			return false
		}
		if err := t.Monter(); err != nil {
			log.Printf("tunnel : %v", err)
		}
		return t.causeActuelle() != avant
	}

	et, err := t.lien.Etat()
	if err != nil {
		log.Printf("tunnel : %v", err)
		return false
	}
	maintenant := t.maintenant()
	recent := et.Handshake != 0 && maintenant.Sub(time.Unix(et.Handshake, 0)) <= delaiHandshake
	switch {
	case recent:
		t.mu.Lock()
		if t.cause == CauseUDPBloque {
			t.cause = ""
		}
		t.mu.Unlock()
	case depuis > delaiHandshake:
		// Le point d'accès a pu changer d'adresse : on le résout de nouveau.
		// S'il ne se résout pas, l'interface garde sa configuration et
		// reste posée : son URL reste essayée, le tunnel revient avec le
		// réseau du site.
		err := t.Monter()
		if err != nil {
			log.Printf("tunnel : %v", err)
		}
		if err == nil || errors.Is(err, ErrPointAcces) {
			t.mu.Lock()
			t.pose, t.cause = true, CauseUDPBloque
			t.mu.Unlock()
		}
	}
	return t.causeActuelle() != avant
}

func (t *Tunnel) causeActuelle() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cause
}
