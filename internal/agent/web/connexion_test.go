package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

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

// TestConnexionParCle : clé branchée, la page propose d'entrer avec ; la
// session tient tant que la clé est là, puis le délai réglé sur le hub.
func TestConnexionParCle(t *testing.T) {
	f := fauxTest()
	a := nouvelleAppli(f, t.TempDir())
	n := time.Unix(1796227200, 0)
	a.sessions.maintenant = func() time.Time { return n }
	c := nouveauClient(t, a.gestionnaire(), "wifi")
	c.langue = "fr"
	absent(t, c.get("/connexion").Body.String(), `action="/connexion/cle"`)
	if w := c.post("/connexion/cle", url.Values{}); w.Code != http.StatusForbidden || c.cookies[nomCookieSession] != nil {
		t.Fatalf("sans clé : %d", w.Code)
	}

	f.Cle = "jdupont"
	contient(t, c.get("/connexion").Body.String(), `action="/connexion/cle"`, "clé de sécurité")
	if w := c.post("/connexion/cle", url.Values{"suite": {"/reseau"}}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/reseau" {
		t.Fatalf("clé : %d %q", w.Code, w.Header().Get("Location"))
	}
	ouverte := func() bool { return strings.Contains(c.get("/").Body.String(), `action="/deconnexion"`) }
	if !ouverte() {
		t.Fatal("session non ouverte")
	}
	// Clé branchée : la session tient.
	n = n.Add(10 * time.Minute)
	a.sessions.regarderCle(true)
	if !ouverte() {
		t.Fatal("session fermée, clé branchée")
	}
	// Clé retirée, délai de 5 min : tient 4 min, plus après 6.
	f.ValeursReglages.CleDelai = 5
	n = n.Add(4 * time.Minute)
	a.sessions.regarderCle(false)
	if !ouverte() {
		t.Fatal("session fermée avant le délai")
	}
	n = n.Add(2 * time.Minute)
	if ouverte() {
		t.Fatal("session ouverte après le délai, sans regard")
	}

	// Délai nul : la clé doit rester branchée. Une session par PIN n'en
	// dépend pas.
	f.ValeursReglages.CleDelai = 0
	c.post("/connexion/cle", url.Values{})
	parPIN := nouveauClient(t, a.gestionnaire(), "wifi")
	parPIN.post("/connexion", url.Values{"identifiant": {"jdupont"}, "pin": {"482193"}})
	n = n.Add(10 * time.Second)
	a.sessions.regarderCle(false)
	if ouverte() {
		t.Error("session ouverte, clé retirée")
	}
	if !strings.Contains(parPIN.get("/").Body.String(), `action="/deconnexion"`) {
		t.Error("session par PIN fermée au retrait de la clé")
	}
}
