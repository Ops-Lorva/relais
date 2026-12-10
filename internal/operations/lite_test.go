package operations_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/operations"
)

// setLite records box id as a lite box, online with a shell.
func (b *banc) setLite(id int64) {
	b.t.Helper()
	if _, err := b.d.DB.Exec(`UPDATE boitiers SET mode = ? WHERE id = ?`, agentproto.ModeLite, id); err != nil {
		b.t.Fatal(err)
	}
	b.fa.SetLite(id, agentproto.CapShell, agentproto.CapTCP)
}

// TestLitePrepareRefused: the preparation route refuses a lite box with a
// 409 even called directly, without recording or sending anything.
func TestLitePrepareRefused(t *testing.T) {
	b := nouveauBanc(t)
	b.setLite(1)
	if _, err := operations.Preparer(context.Background(), b.d, lea, b.demande()); !errors.Is(err, operations.ErrLite) {
		t.Fatalf("preparation for a lite box: %v", err)
	}
	v := url.Values{"device": {"1"}, "connection": {"console:console1"}, "script": {fmt.Sprint(scriptMaj)},
		"file": {fmt.Sprint(imageE11)}, "credential": {fmt.Sprint(b.acces)}, "days": {"3"}}
	if w := b.posterSession("/operations", v, 1, "passkey"); w.Code != http.StatusConflict {
		t.Fatalf("POST /operations: %d", w.Code)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM operations`).Scan(&n)
	if n != 0 || len(b.fa.Envois()) != 0 {
		t.Fatalf("%d operation(s) recorded, %d message(s) sent", n, len(b.fa.Envois()))
	}
	corps := b.servir(httptest.NewRequest("GET", "/operations/new", nil), bruno).Body.String()
	if strings.Contains(corps, `<option value="1"`) || !strings.Contains(corps, `<option value="2"`) {
		t.Errorf("boxes offered:\n%s", corps)
	}
}

// TestLiteConnectionSendsNoOperation: an operation prepared before the box
// came back lite is closed as a refusal at its connection; nothing is sent
// to it and nothing is logged.
func TestLiteConnectionSendsNoOperation(t *testing.T) {
	b := nouveauBanc(t)
	b.fa.Deconnecter(1)
	id := b.preparer(lea, b.demande())
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	b.setLite(1)
	b.fa.Connecter(1)
	for _, e := range b.fa.Envois() {
		if e.BoitierID == 1 {
			t.Fatalf("sent %s to the lite box", e.Message.Type)
		}
	}
	if _, terminee, _, _, _, resultat := b.colonnes(id); terminee == 0 || resultat != operations.ResultatRefus {
		t.Fatalf("terminee_le %d, resultat %q", terminee, resultat)
	}
	if buf.Len() != 0 {
		t.Fatalf("logged: %s", buf.String())
	}
}
