package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/local"
)

func TestConnexionTechnicien(t *testing.T) {
	f := fauxTest()
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	// La liste des techniciens, puis le PIN.
	corps := c.get("/connexion").Body.String()
	contient(t, corps, "Jeanne Dupont", "jdupont", `href="/connexion?identifiant=jdupont"`)
	corps = c.get("/connexion?identifiant=jdupont").Body.String()
	contient(t, corps, `inputmode="numeric"`, `name="pin"`, `name="identifiant" value="jdupont"`, "Jeanne Dupont")

	w := c.post("/connexion", url.Values{"identifiant": {"jdupont"}, "pin": {"482193"}, "suite": {"/reseau"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/reseau" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	corps = c.get("/").Body.String()
	contient(t, corps, "Jeanne Dupont", `action="/deconnexion"`, `href="/reseau"`)
	// Une suite hors du boîtier est ignorée.
	c2 := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	w = c2.post("/connexion", url.Values{"identifiant": {"jdupont"}, "pin": {"482193"}, "suite": {"//ailleurs.example.test/"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("suite : %q", w.Header().Get("Location"))
	}
}

func TestRefusIndiscernable(t *testing.T) {
	f := fauxTest()
	h := Nouveau(f, t.TempDir())
	refus := func(identifiant, pin string) (int, string) {
		c := nouveauClient(t, h, "wifi")
		c.langue = "fr"
		w := c.post("/connexion", url.Values{"identifiant": {identifiant}, "pin": {pin}})
		if c.cookies[nomCookieSession] != nil {
			t.Fatalf("%s/%s : session ouverte", identifiant, pin)
		}
		return w.Code, w.Body.String()
	}
	c1, b1 := refus("jdupont", "000000")
	c2, b2 := refus("inconnu", "482193")
	if c1 != c2 || b1 != b2 {
		t.Fatalf("refus discernables : %d / %d\n%s\n---\n%s", c1, c2, b1, b2)
	}
	contient(t, b1, "refusé")
	absent(t, b1, "inconnu", "000000")
}

// bloque refuse toute entrée : trop d'essais.
type bloque struct{ *local.Faux }

func (bloque) EntrerTechnicien(string, string, string, string) (local.Identite, error) {
	return local.Identite{}, agent.ErrTropDEssais
}

func TestBlocageAffiche(t *testing.T) {
	c := nouveauClient(t, Nouveau(bloque{fauxTest()}, t.TempDir()), "wifi")
	c.langue = "fr"
	w := c.post("/connexion", url.Values{"identifiant": {"jdupont"}, "pin": {"482193"}})
	corps := w.Body.String()
	contient(t, corps, "Trop d&#39;essais", `http-equiv="refresh"`)
	if !strings.Contains(corps, "30") {
		t.Fatalf("délai absent :\n%s", corps)
	}
}
