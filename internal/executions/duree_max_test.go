package executions

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestFinParDureeMax : une exécution arrêtée par duree_max (code -2)
// donne un motif traduit avec la durée, pas la dernière ligne du script
// (« Terminated » de sh), qui reste dans la sortie, une seule fois.
func TestFinParDureeMax(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, scriptDiag, url.Values{"cible": {"192.0.2.1"}})
	b.recevoir(1, agentproto.TExecutionSortie, agentproto.ExecutionSortie{ID: id, Lignes: []string{"Terminated"}})
	b.recevoir(1, agentproto.TExecutionFin, agentproto.ExecutionFin{ID: id, Code: agentproto.CodeDureeMax, DerniereErreur: "Terminated"})
	var etat, erreur string
	if err := b.d.DB.QueryRow(`SELECT etat, derniere_erreur FROM executions WHERE id = ?`, id).Scan(&etat, &erreur); err != nil {
		t.Fatal(err)
	}
	if etat != EtatEchec || erreur != "executions.end.max_duration|4 h" {
		t.Fatalf("fin : %s %q", etat, erreur)
	}
	corps := obtenir(b.hub(lea), "/executions/"+id).Body.String()
	if !strings.Contains(corps, "Maximum duration exceeded (4 h)") || strings.Count(corps, "Terminated") != 1 {
		t.Errorf("page :\n%s", corps)
	}
	for langue, attendu := range map[string]string{"fr": "Durée maximale dépassée (4 h)", "es": "Duración máxima superada (4 h)"} {
		if m := traduireErreur(langue, erreur); m != attendu {
			t.Errorf("%s : %q", langue, m)
		}
	}

	// Exécution locale (page du boîtier, menu SSH) : la duree_max du script
	// (aucune pour diagnostic : le plafond de 4 h).
	b.recevoir(1, agentproto.TExecutionLocale, agentproto.ExecutionLocale{ID: "l-0000000000d1", Slug: "diagnostic", Version: "1.0.0",
		Technicien: "tech-boitier", Origine: agentproto.OrigineSSH, Code: agentproto.CodeDureeMax, DerniereErreur: "Terminated"})
	if err := b.d.DB.QueryRow(`SELECT derniere_erreur FROM executions WHERE id = 'l-0000000000d1'`).Scan(&erreur); err != nil || erreur != "executions.end.max_duration|4 h" {
		t.Fatalf("locale : %q %v", erreur, err)
	}
}

// TestDureeLisible : minutes, heures, secondes, comme on les dit.
func TestDureeLisible(t *testing.T) {
	for d, attendu := range map[string]string{"30m": "30 min", "4h": "4 h", "1h30m": "1 h 30 min", "45s": "45 s", "90s": "1 min 30 s"} {
		if v := dureeLisible(mustDuree(d)); v != attendu {
			t.Errorf("%s : %q, attendu %q", d, v, attendu)
		}
	}
}

func mustDuree(s string) time.Duration {
	d, _ := time.ParseDuration(s)
	return d
}
