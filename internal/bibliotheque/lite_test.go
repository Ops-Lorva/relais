package bibliotheque

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestLiteBoxNotSentFiles: a lite box is not offered on a file's page and
// the send route refuses it with a 409, without anything sent.
func TestLiteBoxNotSentFiles(t *testing.T) {
	d, mux := hub(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 0)`,
		`INSERT INTO boitiers (id, nom, site_id, cree_le, mode) VALUES (4, 'Relais-04', 1, 0, 'lite'), (5, 'Relais-05', 1, 0, '')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fa := d.Agents.(*apptest.FauxAgents)
	fa.Connecter(4)
	fa.Connecter(5)
	fa.SetLite(4, agentproto.CapShell)
	id, err := AjouterFichier(context.Background(), d, dossier(t, d, nil, "Cisco"), "c9200.bin", strings.NewReader("contenu"), admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := "/library/files/" + strconv.FormatInt(id, 10)
	b := servir(mux, httptest.NewRequest("GET", f, nil), admin).Body.String()
	if strings.Contains(b, `<option value="4">`) || !strings.Contains(b, `<option value="5">`) {
		t.Errorf("boxes offered:\n%s", b)
	}
	if w := poster(mux, f+"/send", url.Values{"boitier": {"4"}, "duree": {"2"}}, admin); w.Code != http.StatusConflict {
		t.Errorf("send to a lite box: %d", w.Code)
	}
	if len(fa.Envois()) != 0 {
		t.Fatalf("sent: %+v", fa.Envois())
	}
}
