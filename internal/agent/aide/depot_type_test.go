package aide

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDepotType : relais_deposer --type (shell) et deposer(type=…)
// (Python) portent l'en-tête X-Relais-Type jusqu'au hub, y compris à la
// reprise après une coupure ; un type inconnu est une erreur d'usage.
func TestDepotType(t *testing.T) {
	b := nouveauBanc(t, "console:console1", &fauxEquipement{}, nil)
	os.WriteFile(filepath.Join(b.dir, "cfg.txt"), []byte("hostname sw\n"), 0o600)
	sc := filepath.Join(b.dir, "type.sh")
	os.WriteFile(sc, []byte(`. "$RELAIS_AIDE"
relais_deposer --type brouillon cfg.txt; [ $? -eq 2 ] || exit 10
relais_deposer --type; [ $? -eq 2 ] || exit 11
relais_deposer --type running cfg.txt running.txt || exit 12
relais_deposer cfg.txt sans-type.txt || exit 13
echo "scenario ok"
`), 0o600)
	b.lancer(t, "sh", sc)
	py := filepath.Join(b.dir, "type.py")
	os.WriteFile(py, []byte(`import relais
relais.deposer("cfg.txt", "startup.txt", type="startup")
print("scenario ok")
`), 0o600)
	b.lancer(t, "python3", py)
	types := map[string]string{}
	b.hub.mu.Lock()
	for _, r := range b.hub.recus {
		types[r.Header.Get("X-Relais-Nom")] = r.Header.Get("X-Relais-Type")
	}
	b.hub.mu.Unlock()
	if types["running.txt"] != "running" || types["startup.txt"] != "startup" || types["sans-type.txt"] != "" || len(types) != 3 {
		t.Fatalf("types reçus : %v", types)
	}

	// Hors ligne : le type est gardé avec le fichier et part à la reprise.
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	defer srv.Close()
	svc := Nouveau(Composants{Dossier: t.TempDir()})
	if _, code, msg := appeler(svc, Execution{ID: "x-3"}, "deposer", Requete{Args: []string{"r.txt"}, Type: "running", Taille: 3}, []byte("abc")); code != 0 || !strings.Contains(msg, "reprise") {
		t.Fatalf("hors ligne : %d %q", code, msg)
	}
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	svc.reprendre()
	if h.nombre() != 1 || h.recus[0].Header.Get("X-Relais-Type") != "running" {
		t.Fatalf("reprise : %d dépôt(s)", h.nombre())
	}
	if _, code, _ := appeler(svc, Execution{ID: "x-3"}, "deposer", Requete{Args: []string{"s.txt"}, Type: "brouillon", Taille: 1}, []byte("a")); code != CodeUsage {
		t.Fatalf("type inconnu par la socket : code %d", code)
	}
}
