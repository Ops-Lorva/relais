package tunnel

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/store"
)

// TestBoitierDuJeton : jeton absent, inconnu ou trop long → 401 ; boîtier
// révoqué → 401 agentproto.ErreurRevoque ; par le tunnel, une autre source
// que l'IP du boîtier → 401 et journal ; sinon le boîtier.
func TestBoitierDuJeton(t *testing.T) {
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO boitiers (id, nom, jeton_hash, ip_tunnel) VALUES (4, 'Relais-04', '` + store.HashJeton("jeton-04") + `', '10.77.0.4')`,
		`INSERT INTO boitiers (id, nom, jeton_hash, revoque_le) VALUES (5, 'Relais-05', '` + store.HashJeton("jeton-05") + `', 1)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	demander := func(jeton, source string, viaTunnel bool) (*httptest.ResponseRecorder, int64, string, bool) {
		r := httptest.NewRequest("POST", "/agent/v1/x", nil)
		if jeton != "" {
			r.Header.Set("Authorization", "Bearer "+jeton)
		}
		r.RemoteAddr = source
		if viaTunnel {
			r = r.WithContext(AvecViaTunnel(r.Context()))
		}
		w := httptest.NewRecorder()
		id, nom, ok := BoitierDuJeton(w, r, d)
		return w, id, nom, ok
	}
	for _, c := range []struct{ quoi, jeton string }{
		{"sans jeton", ""}, {"jeton inconnu", "autre"}, {"jeton trop long", strings.Repeat("x", 257)},
	} {
		w, _, _, ok := demander(c.jeton, "192.0.2.9:4000", false)
		if ok || w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Bearer" || strings.Contains(w.Body.String(), agentproto.ErreurRevoque) {
			t.Errorf("%s : %v %d %q", c.quoi, ok, w.Code, w.Body.String())
		}
	}
	if w, _, _, ok := demander("jeton-05", "192.0.2.9:4000", false); ok || w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `"erreur":"`+agentproto.ErreurRevoque+`"`) {
		t.Errorf("révoqué : %v %d %q", ok, w.Code, w.Body.String())
	}
	if w, _, _, ok := demander("jeton-04", "10.77.0.9:4000", true); ok || w.Code != http.StatusUnauthorized {
		t.Errorf("autre source par le tunnel : %v %d", ok, w.Code)
	}
	var n int
	if err := d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.tunnel_source_refused' AND boitier_id = 4 AND detail = '10.77.0.9'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("journal : %d %v", n, err)
	}
	for _, c := range []struct {
		source string
		tunnel bool
	}{{"10.77.0.4:4000", true}, {"192.0.2.9:4000", false}} {
		w, id, nom, ok := demander("jeton-04", c.source, c.tunnel)
		if !ok || id != 4 || nom != "Relais-04" || w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("%s : %v %d %q, %d %q", c.source, ok, id, nom, w.Code, w.Body.String())
		}
	}
}
