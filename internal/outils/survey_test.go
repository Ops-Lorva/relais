package outils

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestLaunchSurvey: the schedule's survey is the discovery scan of the
// button, sent to the box, recorded without a user and logged as
// scheduled, by the system.
func TestLaunchSurvey(t *testing.T) {
	b := nouveauBanc(t)
	id, err := LaunchSurvey(context.Background(), b.d, 1, "192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	l := b.lancements()
	if len(l) != 1 || l[0].ID != id || l[0].Type != agentproto.OutilScan || l[0].Params["profil"] != "decouverte" || l[0].Params["cible"] != "192.0.2.0/24" || l[0].UtilisateurID != 0 {
		t.Fatalf("sent: %+v", l)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM outils_executions WHERE id = ? AND boitier_id = 1 AND type = 'scan' AND lance_par IS NULL AND fini_le IS NULL`, id).Scan(&n)
	if n != 1 {
		t.Error("execution not recorded without a user")
	}
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'tools.audit.scheduled' AND acteur_id IS NULL AND acteur = 'système' AND boitier_id = 1 AND detail = ?`,
		id+" scan 192.0.2.0/24 · decouverte").Scan(&n)
	if n != 1 {
		t.Errorf("audit: %v", b.journal("tools.audit.scheduled"))
	}
	// The scan in progress makes the box busy for a second one.
	if _, err := LaunchSurvey(context.Background(), b.d, 1, "192.0.2.0/24"); !errors.Is(err, ErrSurveyBusy) {
		t.Errorf("second survey: %v", err)
	}
}

// TestLaunchSurveyRefused: offline box, lite box without the scan, target
// larger than the button accepts; nothing is sent.
func TestLaunchSurveyRefused(t *testing.T) {
	b := nouveauBanc(t)
	ctx := context.Background()
	b.fa.Deconnecter(2)
	if _, err := LaunchSurvey(ctx, b.d, 2, "192.0.2.0/24"); !errors.Is(err, ErrSurveyOffline) {
		t.Errorf("offline: %v", err)
	}
	b.d.DB.Exec(`UPDATE boitiers SET mode = 'lite' WHERE id = 1`)
	b.fa.SetLite(1, agentproto.CapShell, agentproto.CapToolPing)
	if _, err := LaunchSurvey(ctx, b.d, 1, "192.0.2.0/24"); !errors.Is(err, ErrSurveyUnavailable) {
		t.Errorf("lite without scan: %v", err)
	}
	if !CanSurvey(b.d, 2) || CanSurvey(b.d, 1) {
		t.Error("CanSurvey: a full box can, a lite box without scan cannot")
	}
	b.fa.SetLite(1, agentproto.CapShell, agentproto.CapToolScan)
	if !CanSurvey(b.d, 1) {
		t.Error("CanSurvey: lite box with the scan")
	}
	for _, c := range []string{"192.0.0.0/21", "2001:db8::/64", "x"} {
		if _, err := LaunchSurvey(ctx, b.d, 1, c); err == nil || !strings.Contains(err.Error(), "target") {
			t.Errorf("target %s: %v", c, err)
		}
	}
	if n := len(b.lancements()); n != 0 {
		t.Errorf("%d tools sent", n)
	}
	if _, err := LaunchSurvey(ctx, b.d, 1, "192.0.2.0/24"); err != nil {
		t.Errorf("lite box with the scan: %v", err)
	}
}
