package oui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func registre(n int) string {
	var b strings.Builder
	b.WriteString("Registry,Assignment,Organization Name,Organization Address\n")
	b.WriteString("MA-L,74FA29,Ubiquiti Inc,\"685 Third Avenue, 27th Floor New York NY US 10017 \"\n")
	b.WriteString("MA-L,00408C,\"Axis Communications AB\",Lund SE\nMA-M,AABBCC,Ignoré,x\n")
	for k := 0; k < n; k++ {
		fmt.Fprintf(&b, "MA-L,%06X,Fabricant %d,adresse\n", 0x100000+k, k)
	}
	return b.String()
}

func TestFabricant(t *testing.T) {
	if _, err := Charger(strings.NewReader(registre(10))); err == nil {
		t.Error("un registre de quelques lignes est accepté")
	}
	n, err := Charger(strings.NewReader(registre(1200)))
	if err != nil || n != 1202 {
		t.Fatalf("chargement : %d, %v", n, err)
	}
	for mac, attendu := range map[string]string{
		"74:fa:29:01:02:03": "Ubiquiti Inc", "74-FA-29-AA-BB-CC": "Ubiquiti Inc", "00:40:8C:5E:00:21": "Axis Communications AB",
		"AA:BB:CC:00:00:01": "", "pas une mac": "", "": "", "74:fa:29": "",
	} {
		if v := Fabricant(mac); v != attendu {
			t.Errorf("%q › %q, attendu %q", mac, v, attendu)
		}
	}
}

func TestTelecharger(t *testing.T) {
	bon := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bon {
			w.Write([]byte(registre(1200)))
		} else {
			w.Write([]byte("<html>maintenance</html>"))
		}
	}))
	defer srv.Close()
	chemin := filepath.Join(t.TempDir(), "oui", "oui.csv")
	if err := telecharger(srv.URL, chemin); err != nil {
		t.Fatal(err)
	}
	avant, _ := os.ReadFile(chemin)
	// Une réponse qui n'est pas le registre ne remplace pas la copie.
	bon = false
	if err := telecharger(srv.URL, chemin); err == nil {
		t.Error("page HTML acceptée comme registre")
	}
	if apres, _ := os.ReadFile(chemin); string(apres) != string(avant) {
		t.Error("copie remplacée par une réponse invalide")
	}
	if l, _ := os.ReadDir(filepath.Dir(chemin)); len(l) != 1 {
		t.Errorf("fichiers temporaires laissés : %d", len(l))
	}
}
