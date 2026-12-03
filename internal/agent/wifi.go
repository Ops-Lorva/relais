package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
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

// fichierWifiLocal garde le Wi‑Fi d'avant rattachement (0600).
const fichierWifiLocal = "wifi_local.json"

type wifiLocal struct {
	SSID       string `json:"ssid"`
	MotDePasse string `json:"mot_de_passe"`
}

// Wifi tient le Wi‑Fi de gestion (point d'accès WPA2 sur wlan0,
// 10.42.0.1/24) : celui d'install.sh (wifi_local.json) avant rattachement,
// celui des réglages du hub ensuite.
type Wifi struct {
	dossier string
	nm      nm.NM

	mu     sync.Mutex
	ctx    context.Context
	ssid   string
	source string // "local" | "hub", "" tant que rien n'est monté
	actif  bool
}

// NouveauWifi rend le Wi‑Fi de gestion, état sous dossier.
func NouveauWifi(dossier string, n nm.NM) *Wifi {
	return &Wifi{dossier: dossier, nm: n, ctx: context.Background()}
}

// Demarrer monte le point d'accès : Wi‑Fi local d'inst tant que le hub
// n'en a pas donné.
func (w *Wifi) Demarrer(ctx context.Context, inst Installation) error {
	w.mu.Lock()
	w.ctx = ctx
	w.mu.Unlock()
	if r, err := LireReglages(w.dossier); err == nil && r.Version > 0 && r.WifiNom != "" {
		return w.Appliquer(r)
	}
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

// Appliquer pose le Wi‑Fi des réglages du hub (r.Version > 0).
func (w *Wifi) Appliquer(r agentproto.Reglages) error {
	if r.Version == 0 {
		return nil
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
	e := agentproto.EtatWifi{SSID: w.ssid, Source: w.source, Actif: w.actif}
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

// monter pose et active le point d'accès.
func (w *Wifi) monter(ssid, mdp, source string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ssid, w.source, w.actif = ssid, source, false
	if err := w.nm.Poser(w.ctx, nm.PointDAcces(ssid, mdp)); err != nil {
		return err
	}
	if err := w.nm.Activer(w.ctx, nm.NomWifi); err != nil {
		return err
	}
	w.actif = true
	return nil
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
