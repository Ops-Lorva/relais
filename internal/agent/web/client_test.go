package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agent/local"
)

func contient(t *testing.T, corps string, attendus ...string) {
	t.Helper()
	for _, a := range attendus {
		if !strings.Contains(corps, a) {
			t.Fatalf("%q absent de :\n%s", a, corps)
		}
	}
}

func absent(t *testing.T, corps string, interdits ...string) {
	t.Helper()
	for _, a := range interdits {
		if strings.Contains(corps, a) {
			t.Fatalf("%q présent dans :\n%s", a, corps)
		}
	}
}

func TestModeClientParDefaut(t *testing.T) {
	f := fauxTest()
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	w := c.get("/")
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	corps := w.Body.String()
	// Quatre voyants, rafraîchis toutes les 5 s ; les profils préparés.
	contient(t, corps, `http-equiv="refresh" content="5"`, "Alimentation", "Réseau", "Hub", "console1",
		`class="dot ok"`, "Clinique Nord", `name="nom" value="Clinique Nord"`, `action="/profil/activer"`, `href="/connexion"`)
	// Rien du mode technicien.
	absent(t, corps, "Déconnexion", `href="/reseau"`, `href="/console"`, "secret-du-wifi")

	// Activer un profil : essai, confirmation proposée.
	if w := c.post("/profil/activer", url.Values{"nom": {"Clinique Nord"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("activer : %d", w.Code)
	}
	if _, e := f.Profils(); e.Nom != "Clinique Nord" || e.Etat != "essai" {
		t.Fatalf("%+v", e)
	}
	contient(t, c.get("/").Body.String(), `action="/profil/confirmer"`, "90")
	if w := c.post("/profil/confirmer", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("confirmer : %d", w.Code)
	}
	if _, e := f.Profils(); e.Etat != "actif" {
		t.Fatalf("%+v", e)
	}
	// Un profil inconnu n'est pas activé.
	if w := c.post("/profil/activer", url.Values{"nom": {"inconnu"}}); w.Code == http.StatusSeeOther && strings.Contains(w.Header().Get("Location"), "ok") {
		t.Fatalf("inconnu : %d", w.Code)
	}
}

func TestVoyants(t *testing.T) {
	f := fauxTest()
	f.EtatHub = local.EtatHub{Provisionne: true, EnLigne: false}
	f.EtatBoitier.Reseau.Adresses = nil
	f.EtatBoitier.Ports[0].Repond = false
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	corps := c.get("/").Body.String()
	if n := strings.Count(corps, `class="dot ko"`); n != 3 {
		t.Fatalf("%d voyants rouges :\n%s", n, corps)
	}
	f.EtatHub = local.EtatHub{}
	corps = c.get("/").Body.String()
	contient(t, corps, `class="dot off"`)
}

func TestAppairageNonProvisionne(t *testing.T) {
	f := fauxTest()
	f.EtatHub = local.EtatHub{}
	f.CodeAppairage = "K7Q49MZT"
	f.ListeTechniciens = nil
	c := nouveauClient(t, Nouveau(f, t.TempDir()), "wifi")
	c.langue = "fr"
	corps := c.get("/hub").Body.String()
	contient(t, corps, `action="/hub/appairer"`, `name="url"`, `name="code"`, "Non provisionné")

	w := c.post("/hub/appairer", url.Values{"url": {"https://relais.example.test"}, "code": {"AAAA-BBBB"}})
	if w.Code != http.StatusOK || f.Hub().Provisionne {
		t.Fatalf("mauvais code : %d", w.Code)
	}
	contient(t, w.Body.String(), "Appairage refusé")
	if w := c.post("/hub/appairer", url.Values{"url": {"https://relais.example.test"}, "code": {"k7q4-9mzt"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("appairage : %d %s", w.Code, w.Body.String())
	}
	if h := f.Hub(); !h.Provisionne || h.URL != "https://relais.example.test" {
		t.Fatalf("%+v", h)
	}
	// Appairé : plus de formulaire, l'état du lien.
	f.EtatHub = local.EtatHub{Provisionne: true, EnLigne: true, Chemin: "secours", Cause: "udp_bloque", Nom: "Relais-04"}
	corps = c.get("/hub").Body.String()
	absent(t, corps, `action="/hub/appairer"`)
	contient(t, corps, "Relais-04", "secours", "UDP")
	// Appairé, le formulaire est refusé même posté à la main.
	if w := c.post("/hub/appairer", url.Values{"url": {"https://autre.example.test"}, "code": {"k7q4-9mzt"}}); w.Code == http.StatusSeeOther {
		t.Fatalf("réappairage : %d", w.Code)
	}
	if f.Hub().Nom != "Relais-04" {
		t.Fatal("état changé")
	}
}
