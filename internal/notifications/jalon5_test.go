package notifications

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/evenements"
)

// TestLiensJalon5 : un échec d'exécution mène à l'exécution, un échec de
// mise à jour aux réglages de l'agent, une clé non reconnue au boîtier.
func TestLiensJalon5(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		e    evenements.Evenement
		lien string
	}{
		{evenements.Evenement{Type: evenements.ExecutionEchec, BoitierID: &b, Detail: map[string]string{"execution": "x-1"}}, "/executions/x-1"},
		{evenements.Evenement{Type: evenements.ExecutionEchec, BoitierID: &b}, "/devices/4"},
		{evenements.Evenement{Type: evenements.MajAgentEchec, BoitierID: &b}, "/settings/agent"},
		{evenements.Evenement{Type: evenements.CleNonReconnue, BoitierID: &b}, "/devices/4"},
	} {
		if got := lien(c.e); got != c.lien {
			t.Errorf("%s : %q, %q attendu", c.e.Type, got, c.lien)
		}
	}
}

// TestLiensJalon6 : une opération mène à sa page, un équipement à sa
// fiche ; sans identifiant, au boîtier.
func TestLiensJalon6(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		e    evenements.Evenement
		lien string
	}{
		{evenements.Evenement{Type: evenements.OperationTerminee, BoitierID: &b, Detail: map[string]string{"operation": "7"}}, "/operations/7"},
		{evenements.Evenement{Type: evenements.OperationEchec, BoitierID: &b, Detail: map[string]string{"operation": "7"}}, "/operations/7"},
		{evenements.Evenement{Type: evenements.OperationEchec, BoitierID: &b}, "/devices/4"},
		{evenements.Evenement{Type: evenements.EquipementNonRevenu, BoitierID: &b, Detail: map[string]string{"equipement": "12"}}, "/equipment/12"},
		{evenements.Evenement{Type: evenements.EquipementNouveau, BoitierID: &b, Detail: map[string]string{"equipement": "12"}}, "/equipment/12"},
		{evenements.Evenement{Type: evenements.EquipementNouveau, BoitierID: &b, Detail: map[string]string{"equipement": "../x"}}, "/devices/4"},
	} {
		if got := lien(c.e); got != c.lien {
			t.Errorf("%s : %q, %q attendu", c.e.Type, got, c.lien)
		}
	}
	for _, langue := range []string{"fr", "en", "es"} {
		for _, ty := range []evenements.Type{evenements.OperationTerminee, evenements.OperationEchec, evenements.EquipementNonRevenu, evenements.EquipementNouveau} {
			sujet, texte := message(langue, evenements.Evenement{Type: ty, BoitierID: &b}, "Relais-04", "Clinique Nord", "")
			if strings.Contains(sujet, "notifications.") || strings.Contains(texte, "notifications.") || !strings.Contains(sujet+texte, "Relais-04") {
				t.Errorf("%s %s : %q / %q", langue, ty, sujet, texte)
			}
		}
	}
}
