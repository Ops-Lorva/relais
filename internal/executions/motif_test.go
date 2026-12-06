package executions

import (
	"context"
	"testing"

	agentscripts "github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// TestMotifsDuBoitierTraduits : les erreurs de lancement que renvoie
// l'agent (même texte en 0.6.1) s'affichent dans la langue de qui
// regarde ; un détail qui suit est gardé ; le reste passe tel quel.
func TestMotifsDuBoitierTraduits(t *testing.T) {
	en := i18n.AvecLangue(context.Background(), "en")
	es := i18n.AvecLangue(context.Background(), "es")
	for _, err := range []error{agentscripts.ErrIndisponible, agentscripts.ErrInconnu, agentscripts.ErrRefuse,
		agentscripts.ErrOccupe, agentscripts.ErrSignature, agentscripts.ErrArchive, agentscripts.ErrDepotIntrus} {
		if m := motif(en, err.Error()); m == err.Error() || m == "" {
			t.Errorf("%q non traduit (en)", err)
		}
		if m := motif(es, err.Error()); m == err.Error() || m == "" {
			t.Errorf("%q non traduit (es)", err)
		}
	}
	if m := motif(en, agentscripts.ErrOccupe.Error()); m != "Another run is already using this connection" {
		t.Errorf("occupée : %q", m)
	}
	if m := motif(en, agentscripts.ErrSignature.Error()+" : clé inconnue"); m != i18n.T("en", "executions.end.agent_signature")+" : clé inconnue" {
		t.Errorf("détail : %q", m)
	}
	if m := motif(en, agentscripts.ErrDepotIntrus.Error()+" : 192.0.2.66"); m != "TFTP upload from an address other than the device's, discarded : 192.0.2.66" {
		t.Errorf("dépôt intrus : %q", m)
	}
	if m := motif(en, "sortie 3 : fichier absent"); m != "sortie 3 : fichier absent" {
		t.Errorf("erreur du script : %q", m)
	}
}
