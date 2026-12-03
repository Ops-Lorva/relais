package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

func TestReglagesLectureSeule(t *testing.T) {
	f := fauxTest()
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	corps := c.get("/reglages").Body.String()
	contient(t, corps, "Géré par le hub", "Relais-04", "Europe/Paris", "pool.ntp.org", `value="dark"`, `name="langue"`)
	// Le mot de passe du Wi‑Fi n'est jamais affiché ; aucune valeur du hub
	// n'est modifiable.
	absent(t, corps, "secret-du-wifi", `name="wifi`, `name="fuseau"`, `name="ntp"`)
	for _, chemin := range []string{"/reglages", "/reglages/wifi", "/reglages/fuseau"} {
		// Sans session, renvoyé à la connexion ; jamais accepté.
		if w := c.post(chemin, url.Values{"fuseau": {"UTC"}}); w.Code < 300 || !strings.HasPrefix(w.Header().Get("Location"), "/connexion") {
			t.Fatalf("POST %s : %d %q", chemin, w.Code, w.Header().Get("Location"))
		}
	}

	// Thème et langue : des cookies, rien d'autre.
	if w := c.post("/reglages/theme", url.Values{"theme": {"dark"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("thème : %d", w.Code)
	}
	contient(t, c.get("/reglages").Body.String(), `data-theme="dark"`)
	if w := c.post("/reglages/theme", url.Values{"theme": {`"><script>`}}); w.Code != http.StatusBadRequest {
		t.Fatalf("thème hostile : %d", w.Code)
	}
	if w := c.post("/reglages/langue", url.Values{"langue": {"es"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("langue : %d", w.Code)
	}
	contient(t, c.get("/reglages").Body.String(), `lang="es"`)
	if f.Reglages().WebReseauClient != "technicien" {
		t.Fatal("réglages changés")
	}
}

func TestReglagesAvantRattachement(t *testing.T) {
	f := fauxTest()
	f.ValeursReglages.Version = 0
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	contient(t, c.get("/reglages").Body.String(), "Valeurs d&#39;installation")
}

func TestReglagesWifiCoupe(t *testing.T) {
	f := fauxTest()
	f.ValeursReglages.WifiDesactive = true
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	contient(t, c.get("/reglages").Body.String(), i18n.T("fr", "box.settings.wifi.off"))
}
