package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestConnexionPasskeyEnTete : passkeys actives, le bouton passkey vient
// en tête et en bouton principal, puis un séparateur « ou », puis le
// formulaire e-mail / mot de passe, dont le champ e-mail propose les
// passkeys (autocomplete webauthn) ; dans les trois langues.
func TestConnexionPasskeyEnTete(t *testing.T) {
	d, h := hub(t)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	b := requete(h, "GET", "/login", nil).Body.String()
	passkey := strings.Index(b, `data-passkey="connexion"`)
	separateur := strings.Index(b, `class="sep"`)
	email := strings.Index(b, `name="email"`)
	if passkey < 0 || separateur < passkey || email < separateur {
		t.Fatalf("ordre passkey (%d), séparateur (%d), e-mail (%d) :\n%s", passkey, separateur, email, b)
	}
	if !strings.Contains(b, `<button class="btn pri" type="button"`) || strings.Contains(b, `class="btn pri" type="submit"`) {
		t.Errorf("la passkey doit être le seul bouton principal :\n%s", b)
	}
	if !strings.Contains(b, `autocomplete="username webauthn"`) {
		t.Errorf("champ e-mail sans autocomplete webauthn :\n%s", b)
	}
	for langue, ou := range map[string]string{"fr": ">ou<", "en": ">or<", "es": ">o<"} {
		r := httptest.NewRequest("GET", "/login", nil)
		r.Header.Set("Accept-Language", langue)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if !strings.Contains(w.Body.String(), ou) {
			t.Errorf("séparateur %q absent en %s :\n%s", ou, langue, w.Body.String())
		}
	}
}

// TestConnexionSansPasskey : sans passkeys, ni bouton ni séparateur ; le
// bouton du formulaire reste le bouton principal.
func TestConnexionSansPasskey(t *testing.T) {
	d := apptest.Deps(t)
	d.Cfg.URLPublique = origineHub
	mux := http.NewServeMux()
	Monter(mux, d)
	creerUtilisateur(t, d, "lea@example.test", mdpTest, "technicien", true)
	b := requete(Middleware(d, mux), "GET", "/login", nil).Body.String()
	if strings.Contains(b, "data-passkey=") || strings.Contains(b, `class="sep"`) || strings.Contains(b, "webauthn.js") {
		t.Errorf("passkey proposée sans WebAuthn :\n%s", b)
	}
	if !strings.Contains(b, `class="btn pri" type="submit"`) {
		t.Errorf("bouton de connexion pas principal :\n%s", b)
	}
}
