package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrGereParLeHub : une fois le boîtier rattaché, le Wi‑Fi de gestion ne
// se change que sur le hub.
var ErrGereParLeHub = errors.New("Wi‑Fi géré par le hub")

// ErrWifiInvalide : SSID de 1 à 32 octets, mot de passe WPA2 de 8 à 63
// caractères, sans caractère de contrôle.
var ErrWifiInvalide = errors.New("Wi‑Fi invalide")

// ErrSansInterfaceWifi : NetworkManager ne voit pas d'interface Wi‑Fi
// wlan0 (absente, ou autre chose qu'une carte Wi‑Fi) : le point d'accès
// n'est pas monté.
var ErrSansInterfaceWifi = errors.New("pas d'interface Wi‑Fi " + nm.InterfaceWifi + " : point d'accès non monté")

// fichierWifiLocal garde le Wi‑Fi d'avant rattachement (0600).
const fichierWifiLocal = "wifi_local.json"

// pasRattachement sépare deux regards sur agent.json : un boîtier révoqué
// repasse au Wi‑Fi local sans redémarrer.
const pasRattachement = 5 * time.Second

type wifiLocal struct {
	SSID       string `json:"ssid"`
	MotDePasse string `json:"mot_de_passe"`
}

// Wifi tient le Wi‑Fi de gestion (point d'accès WPA2 sur wlan0,
// 10.42.0.1/24) : celui d'install.sh (wifi_local.json) avant rattachement
// ou après révocation, celui des réglages du hub tant qu'il est rattaché.
type Wifi struct {
	dossier string
	nm      nm.NM
	pas     time.Duration // entre deux regards sur le rattachement

	mu     sync.Mutex
	ctx    context.Context
	inst   Installation
	ssid   string
	source string // "local" | "hub", "" tant que rien n'est monté
	actif  bool
	coupe  bool // coupé par les réglages du hub
}

// NouveauWifi rend le Wi‑Fi de gestion, état sous dossier.
func NouveauWifi(dossier string, n nm.NM) *Wifi {
	return &Wifi{dossier: dossier, nm: n, ctx: context.Background(), pas: pasRattachement}
}

// Demarrer monte le point d'accès : Wi‑Fi local d'inst tant que le hub
// n'en a pas donné. Jusqu'à la fin de ctx, il remonte le Wi‑Fi local si
// le boîtier, révoqué, n'est plus rattaché.
func (w *Wifi) Demarrer(ctx context.Context, inst Installation) error {
	w.mu.Lock()
	w.ctx, w.inst = ctx, inst
	w.mu.Unlock()
	go w.surveiller(ctx)
	if r, err := LireReglages(w.dossier); err == nil && r.Version > 0 && r.WifiNom != "" && w.rattache() {
		return w.Appliquer(r)
	}
	return w.monterLocal()
}

// surveiller remonte le Wi‑Fi local quand agent.json disparaît
// (agentclient.Revoquer) sous le Wi‑Fi du hub.
func (w *Wifi) surveiller(ctx context.Context) {
	tic := time.NewTicker(w.pas)
	defer tic.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tic.C:
		}
		w.mu.Lock()
		hub := w.source == "hub"
		w.mu.Unlock()
		if hub && !w.rattache() {
			if err := w.monterLocal(); err != nil {
				log.Printf("Wi‑Fi local après révocation : %v", err)
			}
		}
	}
}

// monterLocal monte le Wi‑Fi local : wifi_local.json, sinon celui de
// l'installation, alors gardé.
func (w *Wifi) monterLocal() error {
	w.mu.Lock()
	inst := w.inst
	w.mu.Unlock()
	l, err := w.lireLocal()
	if errors.Is(err, fs.ErrNotExist) {
		l = wifiLocal{SSID: inst.WifiSSID, MotDePasse: inst.WifiMdp}
		if err := validerWifi(l.SSID, l.MotDePasse); err != nil {
			return fmt.Errorf("Wi‑Fi d'installation : %w", err)
		}
		err = w.ecrireLocal(l)
	}
	if err != nil {
		return err
	}
	return w.monter(l.SSID, l.MotDePasse, "local")
}

// Appliquer pose le Wi‑Fi des réglages du hub (r.Version > 0), ou le
// coupe (r.WifiDesactive) ; sans effet hors rattachement (réglages gardés
// d'un boîtier révoqué).
func (w *Wifi) Appliquer(r agentproto.Reglages) error {
	if r.Version == 0 || !w.rattache() {
		return nil
	}
	if r.WifiDesactive {
		return w.couper(r.WifiNom)
	}
	if err := validerWifi(r.WifiNom, r.WifiMotDePasse); err != nil {
		return err
	}
	return w.monter(r.WifiNom, r.WifiMotDePasse, "hub")
}

// ChangerLocal change le Wi‑Fi local ; ErrGereParLeHub une fois rattaché.
func (w *Wifi) ChangerLocal(ssid, mdp string) error {
	if w.rattache() {
		return ErrGereParLeHub
	}
	if err := validerWifi(ssid, mdp); err != nil {
		return err
	}
	if err := w.ecrireLocal(wifiLocal{SSID: ssid, MotDePasse: mdp}); err != nil {
		return err
	}
	return w.monter(ssid, mdp, "local")
}

// Etat rend l'état du Wi‑Fi pour etat.wifi ; nil s'il n'est pas monté.
func (w *Wifi) Etat() *agentproto.EtatWifi {
	w.mu.Lock()
	e := agentproto.EtatWifi{SSID: w.ssid, Source: w.source, Actif: w.actif, Desactive: w.coupe}
	ctx := w.ctx
	w.mu.Unlock()
	if e.Source == "" {
		return nil
	}
	if e.Actif {
		e.Clients, _ = w.nm.Clients(ctx, nm.InterfaceWifi)
	}
	return &e
}

// rattache : le boîtier est appairé (agent.json présent).
func (w *Wifi) rattache() bool {
	_, err := os.Stat(filepath.Join(w.dossier, "agent.json"))
	return err == nil
}

// interfacePresente dit si NetworkManager voit wlan0 comme interface
// Wi‑Fi ; liste illisible : présumée là, nmcli dira la suite.
func (w *Wifi) interfacePresente() bool {
	liens, err := w.nm.Liens(w.ctx)
	if err != nil {
		return true
	}
	for _, l := range liens {
		if l.Interface == nm.InterfaceWifi && l.Type == "wifi" {
			return true
		}
	}
	return false
}

// monter pose et active le point d'accès ; ErrSansInterfaceWifi sans
// wlan0, sans appeler nmcli pour le poser.
func (w *Wifi) monter(ssid, mdp, source string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ssid, w.source, w.actif, w.coupe = ssid, source, false, false
	if !w.interfacePresente() {
		return ErrSansInterfaceWifi
	}
	if err := w.nm.Poser(w.ctx, nm.PointDAcces(ssid, mdp)); err != nil {
		return err
	}
	if err := w.nm.Activer(w.ctx, nm.NomWifi); err != nil {
		return err
	}
	w.actif = true
	return nil
}

// couper descend le point d'accès et le retire du démarrage
// (autoconnect no) sans supprimer sa connexion, puis éteint la radio si
// aucune autre connexion Wi‑Fi ne l'utilise : nmcli radio wifi vaut pour
// toutes les interfaces Wi‑Fi, et une connexion posée hors de l'agent
// (clé USB Wi‑Fi de l'administrateur) ne doit pas tomber avec lui.
func (w *Wifi) couper(ssid string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ssid, w.source, w.actif, w.coupe = ssid, "hub", false, true
	cs, err := w.nm.Connexions(w.ctx)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if c.Nom != nm.NomWifi {
			continue
		}
		if err := w.nm.Automatique(w.ctx, nm.NomWifi, false); err != nil {
			return err
		}
		if c.Active {
			if err := w.nm.Desactiver(w.ctx, nm.NomWifi); err != nil {
				return err
			}
		}
	}
	autres, err := w.nm.Etrangeres(w.ctx)
	if err != nil {
		return err
	}
	for _, c := range autres {
		if c.Type == "802-11-wireless" || c.Interface == nm.InterfaceWifi {
			return nil
		}
	}
	return w.nm.EteindreRadio(w.ctx)
}

func (w *Wifi) lireLocal() (wifiLocal, error) {
	var l wifiLocal
	b, err := agentclient.LireFichier(filepath.Join(w.dossier, fichierWifiLocal))
	if err != nil {
		return l, err
	}
	return l, json.Unmarshal(b, &l)
}

func (w *Wifi) ecrireLocal(l wifiLocal) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return agentclient.EcrireFichier(filepath.Join(w.dossier, fichierWifiLocal), append(b, '\n'))
}

func validerWifi(ssid, mdp string) error {
	if len(ssid) < 1 || len(ssid) > 32 || len([]rune(mdp)) < 8 || len([]rune(mdp)) > 63 {
		return ErrWifiInvalide
	}
	for _, r := range ssid + mdp {
		if !unicode.IsPrint(r) {
			return ErrWifiInvalide
		}
	}
	return nil
}
