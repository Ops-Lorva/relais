package tunnel

import (
	"bytes"
	"context"
	"log"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// addLiteBox pairs a lite box as the gateway does: a tunnel address, no
// WireGuard key, mode lite.
func (pc *parc) addLiteBox(t *testing.T, ip string) int64 {
	t.Helper()
	res, err := pc.d.DB.Exec(`INSERT INTO boitiers (nom, ip_tunnel, cle_wg, mode, cree_le) VALUES ('Unifi-01', ?, '', 'lite', 1)`, ip)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	pc.agents.SetLite(id, agentproto.CapShell, agentproto.CapTCP)
	return id
}

// TestRenumberingSkipsLiteBox: a lite box has no tunnel interface; the
// renumbering neither sends it anything nor waits for it, and ends with
// the last full box.
func TestRenumberingSkipsLiteBox(t *testing.T) {
	pc := nouveauParc(t, 1)
	ctx := context.Background()
	lite := pc.addLiteBox(t, "10.77.0.9")
	pc.connecter(pc.ids[0], netip.MustParseAddr("10.77.0.2"))
	pc.connecter(lite, netip.MustParseAddr("203.0.113.9"))
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.88.0.0/24")); err != nil {
		t.Fatal(err)
	}
	if _, cible := pc.ips(t, lite); cible != "" {
		t.Fatalf("lite box given a target address %s", cible)
	}
	e, err := pc.tun.Renumerotation(ctx)
	if err != nil || e.Total != 1 || len(e.Attente) != 1 {
		t.Fatalf("state = %+v, %v", e, err)
	}
	pc.agents.Deconnecter(lite)
	pc.connecter(lite, netip.MustParseAddr("203.0.113.9"))
	for _, s := range pc.agents.Envois() {
		if s.BoitierID == lite {
			t.Fatalf("sent %s to the lite box", s.Message.Type)
		}
	}
	pc.basculer(t, pc.ids[0])
	if e, _ := pc.tun.Renumerotation(ctx); e.EnCours {
		t.Fatalf("renumbering waiting on the lite box: %+v", e)
	}
	if strings.Contains(logs.String(), "tunnel:") {
		t.Fatalf("errors logged:\n%s", logs.String())
	}
}

// TestRenumberingBoxTurnedLite: a box that announced lite during a
// renumbering no longer holds it back.
func TestRenumberingBoxTurnedLite(t *testing.T) {
	pc := nouveauParc(t, 2)
	ctx := context.Background()
	if err := pc.tun.ChangerReseau(ctx, pc.admin, netip.MustParsePrefix("10.88.0.0/24")); err != nil {
		t.Fatal(err)
	}
	second := pc.ids[1]
	pc.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = ?`, second)
	pc.agents.SetLite(second)
	pc.connecter(pc.ids[0], netip.MustParseAddr("10.77.0.2"))
	pc.basculer(t, pc.ids[0])
	if e, _ := pc.tun.Renumerotation(ctx); e.EnCours {
		t.Fatalf("renumbering waiting on the box turned lite: %+v", e)
	}
}
