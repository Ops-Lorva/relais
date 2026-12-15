package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/droits"
)

// TestOngletTerminalSansDroit: without console.ouvrir nor ssh.declare,
// the Terminal tab answers 403 by direct address, whatever the
// connection; one of the two opens it.
func TestOngletTerminalSansDroit(t *testing.T) {
	b := nouveauBanc(t)
	sans := *lea
	sans.Droits = droits.Technicien()
	delete(sans.Droits, droits.ConsoleOuvrir)
	delete(sans.Droits, droits.SSHDeclare)
	for _, chemin := range []string{"/devices/1/terminal", "/devices/1/terminal?c=shell", "/devices/1/terminal?c=console1"} {
		w := httptest.NewRecorder()
		b.hub(&sans).ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", chemin, w.Code)
		}
	}
	ssh := sans
	ssh.Droits = droits.Technicien()
	delete(ssh.Droits, droits.ConsoleOuvrir)
	w := httptest.NewRecorder()
	b.hub(&ssh).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal", nil))
	if w.Code != http.StatusOK {
		t.Errorf("with ssh.declare: %d", w.Code)
	}
}

// TestChoixSelonDroit: ssh.declare alone offers the declared SSH and
// telnet addresses only, never the console nor the shell, even by direct
// address; console.ouvrir alone offers the console and the shell only.
func TestChoixSelonDroit(t *testing.T) {
	b := nouveauBanc(t)
	if _, err := b.d.DB.Exec(`INSERT INTO connexions_declarees (boitier_id, type, adresse, port) VALUES (1, 'ssh', '192.0.2.10', 22), (1, 'telnet', '192.0.2.11', 23)`); err != nil {
		t.Fatal(err)
	}
	page := func(u map[string]bool, chemin string) string {
		v := *lea
		v.Droits = u
		w := httptest.NewRecorder()
		b.hub(&v).ServeHTTP(w, httptest.NewRequest("GET", chemin, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", chemin, w.Code)
		}
		return w.Body.String()
	}
	// ssh.declare alone, no address declared yet: the tab, nothing to open.
	vide := nouveauBanc(t)
	v := *lea
	v.Droits = droits.Technicien()
	delete(v.Droits, droits.ConsoleOuvrir)
	w := httptest.NewRecorder()
	vide.hub(&v).ServeHTTP(w, httptest.NewRequest("GET", "/devices/1/terminal", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "c=console1") || strings.Contains(w.Body.String(), "data-terminal") ||
		strings.Contains(w.Body.String(), "/connections//name") {
		t.Errorf("no address: %d", w.Code)
	}
	segments := []string{"c=console1", "c=shell", "c=ssh%3A192.0.2.10", "c=telnet%3A192.0.2.11"}
	sshSeul := droits.Technicien()
	delete(sshSeul, droits.ConsoleOuvrir)
	consoleSeule := droits.Technicien()
	delete(consoleSeule, droits.SSHDeclare)
	for _, c := range []struct {
		nom    string
		droits map[string]bool
		voit   []bool
	}{
		{"ssh.declare", sshSeul, []bool{false, false, true, true}},
		{"console.ouvrir", consoleSeule, []bool{true, true, false, false}},
		{"both", droits.Technicien(), []bool{true, true, true, true}},
	} {
		p := page(c.droits, "/devices/1/terminal")
		for i, s := range segments {
			if strings.Contains(p, s) != c.voit[i] {
				t.Errorf("%s: %s offered %v", c.nom, s, !c.voit[i])
			}
		}
	}
	if p := page(sshSeul, "/devices/1/terminal?c=shell"); strings.Contains(p, `aria-current="true">`+"Shell") || strings.Contains(p, "c=shell") {
		t.Error("ssh.declare: shell by direct address")
	}
}
