package majagent

import (
	"bytes"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// liteBench: only boxes 4 and 5 are behind 0.5.1 (6 to 13 already run it,
// 14 is too old), box 4 is lite.
func liteBench(t *testing.T) *banc {
	b := pret(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.1' WHERE id BETWEEN 6 AND 13`)
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 4`)
	b.agents.SetLite(4, agentproto.CapShell, agentproto.CapTCP)
	b.connecter(4, 5)
	return b
}

func (b *banc) raisonDe(dep, boitierID int64) string {
	b.t.Helper()
	var r string
	b.d.DB.QueryRow(`SELECT IFNULL(raison, '') FROM deploiement_boitiers WHERE deploiement_id = ? AND boitier_id = ?`, dep, boitierID).Scan(&r)
	return r
}

// TestRolloutSkipsLiteBox: a lite box is set aside at launch with the
// lite reason, never sent anything, and the rollout finishes without it.
func TestRolloutSkipsLiteBox(t *testing.T) {
	b := liteBench(t)
	dep := b.lancer("0.5.1")
	if e, r := b.etatDe(dep, 4), b.raisonDe(dep, 4); e != EtatIgnore || r != RaisonLite {
		t.Fatalf("lite box: %s %q", e, r)
	}
	if got := b.servis(); !slices.Equal(got, []int64{5}) {
		t.Fatalf("sent to %v", got)
	}
	b.etat(5, agentproto.MajOK, "0.5.1", "")
	b.avancer(time.Minute)
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND fini_le IS NOT NULL`, dep) != 1 {
		t.Fatal("rollout waiting on the lite box")
	}
}

// TestRolloutBoxTurnedLite: a box targeted while full that announces lite
// before its turn is set aside instead of waiting forever, without an
// error logged.
func TestRolloutBoxTurnedLite(t *testing.T) {
	b := pret(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.5.1' WHERE id BETWEEN 6 AND 13`)
	b.connecter(4)
	dep := b.lancer("0.5.1")
	b.etat(4, agentproto.MajOK, "0.5.1", "")
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 5`)
	b.agents.SetLite(5)
	b.connecter(5)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	b.avancer(11 * time.Minute)
	if e, r := b.etatDe(dep, 5), b.raisonDe(dep, 5); e != EtatIgnore || r != RaisonLite {
		t.Fatalf("box turned lite: %s %q", e, r)
	}
	if len(b.envois()[5]) != 0 {
		t.Fatal("maj.agent sent to a lite box")
	}
	b.avancer(time.Minute)
	if b.compter(`SELECT COUNT(*) FROM deploiements WHERE id = ? AND fini_le IS NOT NULL`, dep) != 1 {
		t.Fatal("rollout waiting on the lite box")
	}
	if strings.Contains(logs.String(), "majagent:") {
		t.Fatalf("errors logged:\n%s", logs.String())
	}
}

// TestManualUpdateLiteBoxRefused: the per-box update route refuses a lite
// box, even called directly.
func TestManualUpdateLiteBoxRefused(t *testing.T) {
	b := liteBench(t)
	if _, err := b.d.DB.Exec(`INSERT INTO reglages (cle, valeur) VALUES ('maj_agent', 'manuel')`); err != nil {
		t.Fatal(err)
	}
	dep := b.lancer("0.5.1")
	w := b.envoyer(admin, "POST", "/settings/agent/deployments/"+strconv.FormatInt(dep, 10)+"/devices/4/update", url.Values{}, true)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "lite") {
		t.Fatalf("%d\n%s", w.Code, w.Body)
	}
	if len(b.envois()[4]) != 0 {
		t.Fatal("maj.agent sent to a lite box")
	}
}
