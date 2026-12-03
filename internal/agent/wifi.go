package agent

import (
	"context"
	"errors"

	"github.com/Ops-Lorva/relais/internal/agent/nm"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// ErrGereParLeHub : une fois le boîtier rattaché, le Wi‑Fi de gestion ne
// se change que sur le hub.
var ErrGereParLeHub = errors.New("Wi‑Fi géré par le hub")

// Wifi tient le Wi‑Fi de gestion (point d'accès WPA2 sur wlan0,
// 10.42.0.1/24) : celui d'install.sh (wifi_local.json) avant rattachement,
// celui des réglages du hub ensuite. Tâche 4.
type Wifi struct {
	dossier string
	nm      nm.NM
}

// NouveauWifi rend le Wi‑Fi de gestion, état sous dossier.
func NouveauWifi(dossier string, n nm.NM) *Wifi { return &Wifi{dossier: dossier, nm: n} }

// Demarrer monte le point d'accès : Wi‑Fi local d'inst tant que le hub
// n'en a pas donné.
func (w *Wifi) Demarrer(ctx context.Context, inst Installation) error { return errors.ErrUnsupported }

// Appliquer pose le Wi‑Fi des réglages du hub (r.Version > 0).
func (w *Wifi) Appliquer(r agentproto.Reglages) error { return errors.ErrUnsupported }

// ChangerLocal change le Wi‑Fi local ; ErrGereParLeHub une fois rattaché.
func (w *Wifi) ChangerLocal(ssid, mdp string) error { return errors.ErrUnsupported }

// Etat rend l'état du Wi‑Fi pour etat.wifi ; nil s'il n'est pas monté.
func (w *Wifi) Etat() *agentproto.EtatWifi { return nil }
