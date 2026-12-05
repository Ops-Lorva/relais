package notifications

import (
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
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
		{evenements.Evenement{Type: evenements.MajAgentEchec, BoitierID: &b}, "/settings/devices"},
		{evenements.Evenement{Type: evenements.CleNonReconnue, BoitierID: &b}, "/devices/4"},
	} {
		if got := lien(c.e); got != c.lien {
			t.Errorf("%s : %q, %q attendu", c.e.Type, got, c.lien)
		}
	}
}

// TestLiensJalon6 : une opération mène à sa page ; sans identifiant, au
// boîtier. Un équipement n'a plus de fiche (TestLienMailConnexion).
func TestLiensJalon6(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		e    evenements.Evenement
		lien string
	}{
		{evenements.Evenement{Type: evenements.OperationTerminee, BoitierID: &b, Detail: map[string]string{"operation": "7"}}, "/operations/7"},
		{evenements.Evenement{Type: evenements.OperationEchec, BoitierID: &b, Detail: map[string]string{"operation": "7"}}, "/operations/7"},
		{evenements.Evenement{Type: evenements.OperationEchec, BoitierID: &b}, "/devices/4"},
	} {
		if got := lien(c.e); got != c.lien {
			t.Errorf("%s : %q, %q attendu", c.e.Type, got, c.lien)
		}
	}
	for _, langue := range []string{"fr", "en", "es"} {
		for _, ty := range []evenements.Type{evenements.OperationTerminee, evenements.OperationEchec, evenements.EquipementNonRevenu} {
			sujet, texte := message(langue, evenements.Evenement{Type: ty, BoitierID: &b}, "Relais-04", "Clinique Nord", "")
			if strings.Contains(sujet, "notifications.") || strings.Contains(texte, "notifications.") || !strings.Contains(sujet+texte, "Relais-04") {
				t.Errorf("%s %s : %q / %q", langue, ty, sujet, texte)
			}
		}
	}
}

// TestLienMailConnexion (refonte 0.7) : une alerte « console sans réponse
// après redémarrage » mène au terminal du boîtier sur la connexion
// (c=consoleN pour une console, c=ssh:<adresse> échappé pour une
// adresse) ; sans connexion lisible, au boîtier. Une ancienne alerte qui
// porte un id d'équipement ne mène plus à /equipment. Le libellé ne parle
// plus d'équipement.
func TestLienMailConnexion(t *testing.T) {
	b := int64(4)
	for _, c := range []struct {
		detail map[string]string
		lien   string
	}{
		{map[string]string{"connexion": "console:console2"}, "/devices/4/terminal?c=console2"},
		{map[string]string{"connexion": "ssh:192.0.2.10"}, "/devices/4/terminal?c=ssh%3A192.0.2.10"},
		{map[string]string{"connexion": "ssh:<x>"}, "/devices/4"},
		{map[string]string{"connexion": "console:../x"}, "/devices/4"},
		{map[string]string{"equipement": "12"}, "/devices/4"},
		{nil, "/devices/4"},
	} {
		if got := lien(evenements.Evenement{Type: evenements.EquipementNonRevenu, BoitierID: &b, Detail: c.detail}); got != c.lien {
			t.Errorf("%v : %q, %q attendu", c.detail, got, c.lien)
		}
	}
	for langue, veut := range map[string]string{"fr": "Console sans réponse après redémarrage", "en": "Console silent after reload", "es": "Consola sin respuesta tras el reinicio"} {
		sujet, texte := message(langue, evenements.Evenement{Type: evenements.EquipementNonRevenu, BoitierID: &b}, "Relais-04", "", "")
		if libelle := i18n.T(langue, "notifications.events.equipement.non_revenu"); libelle != veut {
			t.Errorf("%s : libellé %q", langue, libelle)
		}
		for _, x := range []string{sujet, texte} {
			if l := strings.ToLower(x); strings.Contains(l, "équipement") || strings.Contains(l, "equipment") || strings.Contains(l, "equipo") {
				t.Errorf("%s : %q parle d'équipement", langue, x)
			}
		}
	}
}
