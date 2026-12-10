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

// ErrGereParLeHub: once the box is attached, the management Wi‑Fi can
// only be changed on the hub.
var ErrGereParLeHub = errors.New("Wi‑Fi géré par le hub")

// ErrWifiInvalide: SSID of 1 to 32 bytes, WPA2 password of 8 to 63
// characters, without control characters.
var ErrWifiInvalide = errors.New("Wi‑Fi invalide")

// ErrSansInterfaceWifi: NetworkManager sees no wlan0 Wi‑Fi interface
// (absent, or something other than a Wi‑Fi card): the access point is not
// brought up.
var ErrSansInterfaceWifi = errors.New("pas d'interface Wi‑Fi " + nm.InterfaceWifi + " : point d'accès non monté")

// fichierWifiLocal keeps the Wi‑Fi from before attachment (0600).
const fichierWifiLocal = "wifi_local.json"

// pasRattachement separates two looks at agent.json: a revoked box goes
// back to the local Wi‑Fi without rebooting.
const pasRattachement = 5 * time.Second

type wifiLocal struct {
	SSID       string `json:"ssid"`
	MotDePasse string `json:"mot_de_passe"`
}

// Wifi holds the management Wi‑Fi (WPA2 access point on wlan0,
// 10.42.0.1/24): install.sh's (wifi_local.json) before attachment or
// after revocation, the one from the hub's settings while attached.
type Wifi struct {
	dossier string
	nm      nm.NM
	pas     time.Duration // between two looks at the attachment

	mu     sync.Mutex
	ctx    context.Context
	inst   Installation
	ssid   string
	source string // "local" | "hub", "" as long as nothing is up
	actif  bool
	coupe  bool // turned off by the hub's settings
}

// NouveauWifi returns the management Wi‑Fi, state under dossier.
func NouveauWifi(dossier string, n nm.NM) *Wifi {
	return &Wifi{dossier: dossier, nm: n, ctx: context.Background(), pas: pasRattachement}
}

// Demarrer brings up the access point: inst's local Wi‑Fi as long as the
// hub has not given one. Until the end of ctx, it brings the local Wi‑Fi
// back up if the box, revoked, is no longer attached.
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

// surveiller brings the local Wi‑Fi back up when agent.json disappears
// (agentclient.Revoquer) under the hub's Wi‑Fi.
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

// monterLocal brings up the local Wi‑Fi: wifi_local.json, otherwise the
// installation's, then kept.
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

// Appliquer sets the Wi‑Fi from the hub's settings (r.Version > 0), or
// turns it off (r.WifiDesactive); no effect when not attached (settings
// kept from a revoked box).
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

// ChangerLocal changes the local Wi‑Fi; ErrGereParLeHub once attached.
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

// Etat returns the Wi‑Fi state for etat.wifi; nil if it is not up.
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

// rattache: the box is paired (agent.json present).
func (w *Wifi) rattache() bool {
	_, err := os.Stat(filepath.Join(w.dossier, "agent.json"))
	return err == nil
}

// interfacePresente says whether NetworkManager sees wlan0 as a Wi‑Fi
// interface; unreadable list: presumed there, nmcli will tell the rest.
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

// monter sets up and activates the access point; ErrSansInterfaceWifi
// without wlan0, without calling nmcli to set it up.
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

// couper takes the access point down and removes it from boot
// (autoconnect no) without deleting its connection, then turns off the
// radio if no other Wi‑Fi connection uses it: nmcli radio wifi applies to
// all Wi‑Fi interfaces, and a connection set up outside the agent (the
// administrator's USB Wi‑Fi dongle) must not go down with it.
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
