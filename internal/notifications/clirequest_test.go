package notifications

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestCLIRequestPendingLink: a pending command request leads to its page
// in Activity; an unreadable identifier, to the box. The request id only
// builds the link: it is not a detail line, and no detail carries
// command text.
func TestCLIRequestPendingLink(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		detail map[string]string
		want   string
	}{
		{map[string]string{"request": "c-0123456789abcdef", "equipment": "sw-core"}, "/activity/requests/c-0123456789abcdef"},
		{map[string]string{"request": "c-../../x"}, "/devices/4"},
		{map[string]string{"request": "c-0123456789ABCDEF"}, "/devices/4"},
		{nil, "/devices/4"},
	} {
		if got := lien(evenements.Evenement{Type: evenements.CLIRequestPending, BoitierID: &b, Detail: c.detail}); got != c.want {
			t.Errorf("%v: %q, want %q", c.detail, got, c.want)
		}
	}
	e := evenements.Evenement{Type: evenements.CLIRequestPending, BoitierID: &b, Acteur: "Lea",
		Detail: map[string]string{"request": "c-0123456789abcdef", "equipment": "sw-core"}}
	for _, lang := range []string{"fr", "en", "es"} {
		subject, text := message(lang, e, "Relais-04", "Clinique Nord", "")
		if strings.Contains(subject+text, "c-0123456789abcdef") || strings.Contains(subject+text, "notifications.") || !strings.Contains(text, "sw-core") {
			t.Errorf("%s: %q / %q", lang, subject, text)
		}
	}
}
