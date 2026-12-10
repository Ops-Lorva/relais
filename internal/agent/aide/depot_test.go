package aide

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// appeler passes an operation to the service like the socket:
// introduction already admitted, data blocks for deposer; returns the
// output, the code and the error message.
func appeler(svc *Service, x Execution, cmd string, q Requete, donnees []byte) (string, int, string) {
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	if donnees != nil {
		for len(donnees) > 0 {
			n := min(len(donnees), 1000)
			enc.Encode(Trame{D: donnees[:n]})
			donnees = donnees[n:]
		}
		enc.Encode(Trame{Fin: true})
	}
	var out bytes.Buffer
	svc.Servir(x, cmd, q, bufio.NewReader(&in), &out)
	r := bufio.NewReader(&out)
	var sortie strings.Builder
	for {
		var t Trame
		if err := LireTrame(r, &t); err != nil {
			return sortie.String(), -100, "pas de fin"
		}
		if t.Fin {
			return sortie.String(), t.Code, t.Erreur
		}
		sortie.Write(t.D)
	}
}

// fauxHub receives the drops; code is the response.
type fauxHub struct {
	mu    sync.Mutex
	code  int
	recus []*http.Request
	corps [][]byte
}

func (h *fauxHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recus = append(h.recus, r)
	h.corps = append(h.corps, b)
	if r.Method != http.MethodPost || r.URL.Path != "/agent/v1/depots" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(h.code)
}

func (h *fauxHub) nombre() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.recus)
}

// TestDepot: the content goes through the socket, the agent drops it at
// the hub with the execution, the name, the destination and the
// fingerprint; once accepted, it leaves the box
// (TestDepotSupprimeApresRemontee).
func TestDepot(t *testing.T) {
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	defer srv.Close()
	dossier := t.TempDir()
	svc := Nouveau(Composants{Dossier: dossier})
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "jeton-agent")
	x := Execution{ID: "x-1", Destination: "dossier:12"}
	contenu := bytes.Repeat([]byte("rapport é\n"), 500)
	if _, code, msg := appeler(svc, x, "deposer", Requete{Args: []string{"rapport final.md"}, Taille: int64(len(contenu))}, contenu); code != 0 {
		t.Fatalf("code %d : %s", code, msg)
	}
	if h.nombre() != 1 {
		t.Fatalf("%d dépôts", h.nombre())
	}
	r, corps := h.recus[0], h.corps[0]
	somme := sha256.Sum256(contenu)
	for k, v := range map[string]string{
		"Authorization": "Bearer jeton-agent", "X-Relais-Execution": "x-1", "X-Relais-Nom": url.PathEscape("rapport final.md"),
		"X-Relais-Destination": "dossier:12", "X-Relais-SHA256": hex.EncodeToString(somme[:]),
	} {
		if r.Header.Get(k) != v {
			t.Errorf("%s = %q, %q attendu", k, r.Header.Get(k), v)
		}
	}
	if !bytes.Equal(corps, contenu) {
		t.Fatal("corps différent")
	}
	if _, err := os.Stat(filepath.Join(dossier, DossierDepots, "x-1", "rapport final.md")); !os.IsNotExist(err) {
		t.Fatalf("fichier resté : %v", err)
	}
	// Same name a second time, other content: the hub, which keeps the first,
	// refuses (409).
	h.mu.Lock()
	h.code = http.StatusConflict
	h.mu.Unlock()
	if _, code, _ := appeler(svc, x, "deposer", Requete{Args: []string{"rapport final.md"}, Taille: 1}, []byte("x")); code != CodeEchec {
		t.Fatalf("doublon : code %d", code)
	}
}

// TestDepotHorsLigne: without a hub, the file is kept (code 0, message)
// and dropped on resumption.
func TestDepotHorsLigne(t *testing.T) {
	h := &fauxHub{code: http.StatusCreated}
	srv := httptest.NewServer(h)
	defer srv.Close()
	svc := Nouveau(Composants{Dossier: t.TempDir()})
	_, code, msg := appeler(svc, Execution{ID: "x-2", Destination: "site"}, "deposer", Requete{Args: []string{"a.txt"}, Taille: 3}, []byte("abc"))
	if code != 0 || !strings.Contains(msg, "reprise") {
		t.Fatalf("hors ligne : %d %q", code, msg)
	}
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	svc.reprendre()
	if h.nombre() != 1 || h.recus[0].Header.Get("X-Relais-Destination") != "site" || string(h.corps[0]) != "abc" {
		t.Fatalf("reprise : %d", h.nombre())
	}
	svc.reprendre()
	if h.nombre() != 1 {
		t.Fatal("déposé deux fois")
	}
}

// TestDepotRefuse: refusal from the hub (409), invalid name, size
// exceeded or different from the announcement.
func TestDepotRefuse(t *testing.T) {
	h := &fauxHub{code: http.StatusConflict}
	srv := httptest.NewServer(h)
	defer srv.Close()
	svc := Nouveau(Composants{Dossier: t.TempDir()})
	svc.Brancher(srv.Client(), func() string { return srv.URL + "/agent/v1" }, "j")
	x := Execution{ID: "x-3"}
	if _, code, msg := appeler(svc, x, "deposer", Requete{Args: []string{"a.txt"}, Taille: 3}, []byte("abc")); code != CodeEchec || !strings.Contains(msg, "409") {
		t.Fatalf("409 : %d %q", code, msg)
	}
	for _, nom := range []string{"../a", ".cache", "a/b", "", strings.Repeat("a", 256), "a\nb"} {
		if _, code, _ := appeler(svc, x, "deposer", Requete{Args: []string{nom}, Taille: 1}, []byte("a")); code != CodeUsage {
			t.Errorf("nom %q : code %d", nom, code)
		}
	}
	if _, code, _ := appeler(svc, x, "deposer", Requete{Args: []string{"b.txt"}, Taille: 5}, []byte("abc")); code != CodeEchec {
		t.Errorf("taille différente : code %d", code)
	}
	defer func(t int64) { TailleMax = t }(TailleMax)
	TailleMax = 4
	if _, code, _ := appeler(svc, x, "deposer", Requete{Args: []string{"c.txt"}, Taille: 3}, []byte("abcdefgh")); code != CodeEchec {
		t.Errorf("trop gros : code %d", code)
	}
	if h.nombre() != 1 {
		t.Fatalf("%d dépôts", h.nombre())
	}
}
