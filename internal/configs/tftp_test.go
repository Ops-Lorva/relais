package configs

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

func deposerTFTP(h http.Handler, jeton, nom, sha string, corps []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/agent/v1/depots?origine=tftp", strings.NewReader(string(corps)))
	if jeton != "" {
		r.Header.Set("Authorization", "Bearer "+jeton)
	}
	r.Header.Set(agentproto.EnteteNom, url.PathEscape(nom))
	r.Header.Set(agentproto.EnteteSHA256, sha)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func somme(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// TestHandlerTFTP : codes du dépôt TFTP remonté, puis rangement par
// Deposer (hostname, sinon à classer) ; un renvoi identique est un 201.
func TestHandlerTFTP(t *testing.T) {
	d := preparer(t)
	h := HandlerTFTP(d)
	c := configEssai(t)
	for _, cas := range []struct {
		nom, jeton, fichier, sha string
		corps                    []byte
		code                     int
	}{
		{"sans jeton", "", "sw-etage2-confg", somme(c), c, http.StatusUnauthorized},
		{"nom refusé", "jeton-1", "../x", somme(c), c, http.StatusBadRequest},
		{"sans empreinte", "jeton-1", "sw-etage2-confg", "", c, http.StatusBadRequest},
		{"empreinte fausse", "jeton-1", "sw-etage2-confg", somme([]byte("x")), c, http.StatusBadRequest},
		{"gardé", "jeton-1", "sw-etage2-confg", somme(c), c, http.StatusCreated},
		{"renvoyé", "jeton-1", "sw-etage2-confg", somme(c), c, http.StatusCreated},
	} {
		if w := deposerTFTP(h, cas.jeton, cas.fichier, cas.sha, cas.corps); w.Code != cas.code {
			t.Errorf("%s : %d %s, attendu %d", cas.nom, w.Code, w.Body.String(), cas.code)
		}
	}
	if n := compter(t, d, `SELECT COUNT(*) FROM configs WHERE equipement_id = 10 AND origine = 'tftp'`); n != 1 {
		t.Fatalf("%d version(s) TFTP de sw-etage2, 1 attendue", n)
	}
	tailleMax = 8
	defer func() { tailleMax = 8 << 20 }()
	if w := deposerTFTP(h, "jeton-1", "gros-confg", somme(c), c); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("trop gros : %d", w.Code)
	}
}
