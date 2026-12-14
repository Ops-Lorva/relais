package sauvegardes

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// attendre returns the next event of type ty received on recus.
func attendre(t *testing.T, recus chan evenements.Evenement, ty evenements.Type) evenements.Evenement {
	t.Helper()
	limite := time.After(5 * time.Second)
	for {
		select {
		case e := <-recus:
			if e.Type == ty {
				return e
			}
		case <-limite:
			t.Fatalf("%s non publié", ty)
		}
	}
}

// aucun says that no event of type ty arrives within a short delay.
func aucun(t *testing.T, recus chan evenements.Evenement, ty evenements.Type) {
	t.Helper()
	limite := time.After(200 * time.Millisecond)
	for {
		select {
		case e := <-recus:
			if e.Type == ty {
				t.Fatalf("%s publié : %+v", ty, e)
			}
		case <-limite:
			return
		}
	}
}

// TestReglagesExigentElevation: the backup settings (schedule and
// retention) are recorded only under elevation; the form asks for it.
func TestReglagesExigentElevation(t *testing.T) {
	d := nouveauHub(t)
	envoyer := pageElevation(t, d, false)
	if w := envoyer(lea, "POST", "/settings/storage", url.Values{"rythme": {"jamais"}, "garder": {"1"}}); w.Code != http.StatusForbidden {
		t.Fatalf("réglages sans élévation : %d", w.Code)
	}
	if r, _ := LireReglages(context.Background(), d); r.Garder != GarderDefaut || r.Planif != PlanifDefaut {
		t.Fatalf("réglages modifiés sans élévation : %+v", r)
	}
	corps := envoyer(lea, "GET", "/settings/data", nil).Body.String()
	if !strings.Contains(corps, `action="/settings/storage" data-planif data-elevation>`) {
		t.Error("formulaire des réglages sans data-elevation")
	}
	if w := page(t, d)(lea, "POST", "/settings/storage", url.Values{"rythme": {"jamais"}, "garder": {"1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("réglages avec élévation : %d", w.Code)
	}
}

// TestRetentionNotifiee: lowering the retention publishes
// hub.sauvegarde_retention; raising it and the usual rotation do not.
func TestRetentionNotifiee(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	ctx := context.Background()
	recus := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	u := lea
	if err := EcrireReglages(ctx, d, u, Reglages{Planif: PlanifDefaut, Garder: 2}); err != nil {
		t.Fatal(err)
	}
	e := attendre(t, recus, evenements.HubSauvegardeRetention)
	if e.Detail["motif"] != "baisse" || e.Detail["avant"] != "7" || e.Detail["garder"] != "2" || e.ActeurID == nil || *e.ActeurID != u.ID {
		t.Fatalf("baisse : %+v", e)
	}
	if err := EcrireReglages(ctx, d, u, Reglages{Planif: PlanifDefaut, Garder: 5}); err != nil {
		t.Fatal(err)
	}
	aucun(t, recus, evenements.HubSauvegardeRetention)
	if err := EcrireReglages(ctx, d, u, Reglages{Planif: PlanifDefaut, Garder: 0}); err != nil {
		t.Fatal(err)
	}
	aucun(t, recus, evenements.HubSauvegardeRetention)
	if err := EcrireReglages(ctx, d, u, Reglages{Planif: PlanifDefaut, Garder: 2}); err != nil {
		t.Fatal(err)
	}
	if e := attendre(t, recus, evenements.HubSauvegardeRetention); e.Detail["avant"] != "0" {
		t.Fatalf("de tout garder à 2 : %+v", e)
	}

	debut := time.Now().Add(-72 * time.Hour)
	for i := range 3 {
		os.WriteFile(filepath.Join(d.Cfg.Sauvegardes, nomArchive("0.2.0", debut.Add(time.Duration(i)*time.Hour))), []byte("x"), 0o600)
	}
	if _, err := Creer(ctx, d, Systeme); err != nil {
		t.Fatal(err)
	}
	// The usual rotation tells no one: it is journaled.
	aucun(t, recus, evenements.HubSauvegardeRetention)
}

// TestArchiveRelueApresEcriture: an archive damaged once written is caught
// by the same check as a restore: failure logged and published, no valid
// name, no retention.
func TestArchiveRelueApresEcriture(t *testing.T) {
	d := nouveauHub(t)
	peupler(t, d)
	ctx := context.Background()
	if err := EcrireReglages(ctx, d, nil, Reglages{Planif: PlanifDefaut, Garder: 1}); err != nil {
		t.Fatal(err)
	}
	ancienne := nomArchive("0.2.0", time.Now().Add(-time.Hour))
	os.WriteFile(filepath.Join(d.Cfg.Sauvegardes, ancienne), []byte("x"), 0o600)
	recus := make(chan evenements.Evenement, 16)
	d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	avant := apresEcriture
	t.Cleanup(func() { apresEcriture = avant })
	apresEcriture = func(chemin string) {
		f, err := os.OpenFile(chemin, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, _ := f.Stat()
		// A block flipped in the middle: an entry's content, not the
		// directory. A single byte could land in a header field that no
		// check reads (a timestamp), and the archive would still verify.
		b := make([]byte, min(512, info.Size()/4))
		f.ReadAt(b, info.Size()/2)
		for i := range b {
			b[i] ^= 0xff
		}
		f.WriteAt(b, info.Size()/2)
	}
	if _, err := Creer(ctx, d, Systeme); err == nil {
		t.Fatal("archive abîmée acceptée")
	}
	if e := attendre(t, recus, evenements.HubSauvegardeEchec); e.Detail["erreur"] == "" {
		t.Fatalf("échec %+v", e)
	}
	l, _ := Lister(d.Cfg.Sauvegardes)
	if len(l) != 1 || l[0].Nom != ancienne {
		t.Fatalf("archives %v", l)
	}
	if action := derniereAction(t, d); action != "journal.backup_failed" {
		t.Fatalf("journal : %q", action)
	}
}
