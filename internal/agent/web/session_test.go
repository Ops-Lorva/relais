package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// entrer fait entrer jdupont et rend le client.
func entrer(t *testing.T, c *client) {
	t.Helper()
	w := c.post("/connexion", url.Values{"identifiant": {"jdupont"}, "pin": {"482193"}})
	if w.Code != http.StatusSeeOther || c.cookies[nomCookieSession] == nil {
		t.Fatalf("connexion : %d %q", w.Code, w.Body.String())
	}
	k := c.cookies[nomCookieSession]
	if !k.HttpOnly || k.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %+v", k)
	}
}

func TestPagesTechnicienSansSession(t *testing.T) {
	c := nouveauClient(t, Nouveau(fauxTest(), t.TempDir()), "wifi")
	for _, chemin := range []string{"/reseau", "/console", "/fichiers", "/outils", "/fichiers/echange/x.txt", "/n-importe-quoi"} {
		w := c.get(chemin)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/connexion?suite="+url.QueryEscape(chemin) {
			t.Fatalf("%s : %d %q", chemin, w.Code, w.Header().Get("Location"))
		}
	}
	if w := c.post("/reseau", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("POST : %d", w.Code)
	}
	// Avec une session, la page technicien n'est plus renvoyée à la
	// connexion.
	entrer(t, c)
	if w := c.get("/reseau"); w.Code == http.StatusSeeOther {
		t.Fatalf("avec session : %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestSessionExpire(t *testing.T) {
	a := nouvelleAppli(fauxTest(), t.TempDir())
	maintenant := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	a.sessions.maintenant = func() time.Time { return maintenant }
	c := nouveauClient(t, a.gestionnaire(), "wifi")
	entrer(t, c)
	// Glissante : une page vue à 25 min repousse l'échéance.
	maintenant = maintenant.Add(25 * time.Minute)
	if w := c.get("/reseau"); w.Code == http.StatusSeeOther {
		t.Fatal("expirée trop tôt")
	}
	maintenant = maintenant.Add(25 * time.Minute)
	if w := c.get("/reseau"); w.Code == http.StatusSeeOther {
		t.Fatal("non prolongée")
	}
	maintenant = maintenant.Add(31 * time.Minute)
	if w := c.get("/reseau"); w.Code != http.StatusSeeOther {
		t.Fatalf("toujours valable après 31 min : %d", w.Code)
	}
}

func TestSessionLieeALInterface(t *testing.T) {
	a := nouvelleAppli(fauxTest(), t.TempDir())
	wifi := nouveauClient(t, a.gestionnaire(), "wifi")
	entrer(t, wifi)
	eth0 := nouveauClient(t, a.gestionnaire(), "eth0")
	eth0.cookies = wifi.cookies
	if w := eth0.get("/reseau"); w.Code != http.StatusSeeOther {
		t.Fatalf("session du Wi‑Fi admise sur eth0 : %d", w.Code)
	}
}

func TestDeconnexion(t *testing.T) {
	c := nouveauClient(t, Nouveau(fauxTest(), t.TempDir()), "wifi")
	entrer(t, c)
	ancien := *c.cookies[nomCookieSession]
	if w := c.post("/deconnexion", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("%d", w.Code)
	}
	c.cookies[nomCookieSession] = &ancien
	if w := c.get("/reseau"); w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/connexion") {
		t.Fatalf("session encore valable : %d", w.Code)
	}
}
