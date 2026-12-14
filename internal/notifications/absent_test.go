package notifications

import (
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestOnlineMessageSaysAbsentSince: the return of a box tells since when
// it was away, as a date, not the raw number of seconds.
func TestOnlineMessageSaysAbsentSince(t *testing.T) {
	quand := time.Date(2026, 12, 14, 15, 42, 0, 0, time.UTC)
	e := evenements.Evenement{Type: evenements.BoitierEnLigne, Quand: quand,
		Detail: map[string]string{"nom": "Relais-04", "absent": "192330"}}
	for langue, libelle := range map[string]string{"fr": "Absent depuis le", "en": "Away since", "es": "Ausente desde el"} {
		_, _, details := rediger(langue, e, "Relais-04", "Clinique Nord", "")
		if len(details) != 1 || details[0].Libelle != libelle || details[0].Valeur != "2026-12-12 10:16 UTC" {
			t.Errorf("%s: details = %+v", langue, details)
		}
	}
	// No known absence (first connection): no line at all.
	e.Detail["absent"] = "0"
	if _, _, details := rediger("fr", e, "Relais-04", "Clinique Nord", ""); len(details) != 0 {
		t.Errorf("absent 0: details = %+v", details)
	}
	// Absurd values (overflow, before any hub existed): no line, never a
	// date in the future or in another century.
	for _, v := range []string{"-5", "10000000000", "18446744074", "9223372036854775807"} {
		e.Detail["absent"] = v
		if _, _, details := rediger("fr", e, "Relais-04", "Clinique Nord", ""); len(details) != 0 {
			t.Errorf("absent %s: details = %+v", v, details)
		}
	}
	// A box's bare reason is translated too.
	r := evenements.Evenement{Type: evenements.BoitierProfilRetour, Quand: quand, Detail: map[string]string{"raison": "activation impossible"}}
	if _, _, details := rediger("en", r, "Relais-04", "Clinique Nord", ""); len(details) != 1 || details[0].Valeur != "Activation failed" {
		t.Errorf("bare reason: details = %+v", details)
	}
	// Unreadable value: no line either, never the raw text.
	e.Detail["absent"] = "soon"
	if _, _, details := rediger("fr", e, "Relais-04", "Clinique Nord", ""); len(details) != 0 {
		t.Errorf("absent unreadable: details = %+v", details)
	}
}
