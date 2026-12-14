package notifications

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// chargesEnFile returns the opened payloads of the queue, in order.
func chargesEnFile(t *testing.T, d *app.Deps) []charge {
	t.Helper()
	rows, err := d.DB.Query(`SELECT charge FROM envois ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []charge
	for rows.Next() {
		var scellee []byte
		if err := rows.Scan(&scellee); err != nil {
			t.Fatal(err)
		}
		b, err := d.Cles.Ouvrir(scellee)
		if err != nil {
			t.Fatal(err)
		}
		var c charge
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		l = append(l, c)
	}
	return l
}

// TestDatesInHubTimeZone: the dates written in a mail and a webhook's
// text follow the hub's time zone setting; the webhook's timestamp stays
// UTC and its raw detail untouched.
func TestDatesInHubTimeZone(t *testing.T) {
	d := banc(t)
	configurerSMTP(t, d, nouveauFauxSMTP(t, false))
	_, srv := nouveauRecepteur(t, 204)
	webhook(t, d, "Supervision", "json", srv.URL, evenements.BoitierEnLigne)
	if _, err := d.DB.Exec(`INSERT INTO reglages (cle, valeur, chiffre) VALUES ('fuseau_hub', 'America/Chicago', 0)`); err != nil {
		t.Fatal(err)
	}
	boitier := int64(4)
	e := evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &boitier,
		Quand: time.Date(2026, 12, 14, 15, 42, 0, 0, time.UTC), Detail: map[string]string{"nom": "Relais-04", "absent": "192330"}}
	if err := nouveauService(d).distribuer(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	charges := chargesEnFile(t, d)
	if len(charges) < 2 {
		t.Fatalf("%d envoi(s)", len(charges))
	}
	for _, c := range charges {
		if c.A != "" {
			if !strings.Contains(c.Texte, "2026-12-12 04:16 CST") || !strings.Contains(c.HTML, "2026-12-12 04:16 CST") {
				t.Errorf("mail à %s :\n%s", c.A, c.Texte)
			}
			continue
		}
		var j struct {
			Quand  string            `json:"quand"`
			Detail map[string]string `json:"detail"`
			Texte  string            `json:"texte"`
		}
		if err := json.Unmarshal(c.Corps, &j); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(j.Texte, "2026-12-12 04:16 CST") || j.Quand != "2026-12-14T15:42:00Z" || j.Detail["absent"] != "192330" {
			t.Errorf("webhook : %s", c.Corps)
		}
	}
}
