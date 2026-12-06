package tunnel

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// page sert une requête sur les pages du tunnel, connecté comme u, en français.
func page(t *testing.T, d *app.Deps, u *app.Utilisateur, methode, chemin string, f url.Values) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, d)
	var r *http.Request
	if f != nil {
		r = httptest.NewRequest(methode, chemin, strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(methode, chemin, nil)
	}
	r = apptest.EnLangue(apptest.ConnecterComme(r, u), "fr")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestPageReseauTechnicien(t *testing.T) {
	pc := nouveauParc(t, 0)
	tech := &app.Utilisateur{ID: 99, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), TousSites: true}
	if w := page(t, pc.d, tech, "GET", "/settings/network", nil); w.Code != http.StatusForbidden {
		t.Fatalf("GET : code %d", w.Code)
	}
	if w := page(t, pc.d, tech, "POST", "/settings/network", url.Values{"network": {"10.90.0.0/24"}}); w.Code != http.StatusForbidden {
		t.Fatalf("POST : code %d", w.Code)
	}
}

// TestPageReseau : réseau courant, clé du hub, point d'accès, port et
// état des pairs.
func TestPageReseau(t *testing.T) {
	sansInterfaces(t)
	pc := nouveauParc(t, 1)
	p := nouveauPairCle(t, pc.tun, netip.MustParseAddr("10.77.0.2"), pc.cles[pc.ids[0]])
	if _, err := p.get("http://10.77.0.1:8444/agent/v1"); err != nil {
		t.Fatal(err)
	}
	w := page(t, pc.d, pc.admin, "GET", "/settings/network", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("code %d", w.Code)
	}
	b := html.UnescapeString(w.Body.String())
	for _, attendu := range []string{
		`class="on" href="/settings/network"`, "10.77.0.0/24", pc.tun.ClePublique(), "hub.example.test:51820",
		"Relais-01", "10.77.0.2", `name="network"`,
	} {
		if !strings.Contains(b, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(b, "jamais") {
		t.Errorf("handshake absent : %s", b[strings.Index(b, "Relais-01"):])
	}
}

// TestPageReseauChevauchement : un réseau qui chevauche est affiché avec
// ses conflits et n'est écrit qu'après « Changer quand même ».
func TestPageReseauChevauchement(t *testing.T) {
	sansInterfaces(t)
	pc := nouveauParc(t, 0)
	pc.d.Cfg.ReseauxHote = []netip.Prefix{netip.MustParsePrefix("10.88.0.0/16")}
	recus := make(chan evenements.Evenement, 8)
	pc.d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	ctx := context.Background()

	w := page(t, pc.d, pc.admin, "POST", "/settings/network", url.Values{"network": {"10.88.0.0/24"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("code %d", w.Code)
	}
	b := w.Body.String()
	for _, attendu := range []string{"10.88.0.0/16", "hôte", `name="force" value="1"`, "Changer quand même", `value="10.88.0.0/24"`} {
		if !strings.Contains(b, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if courant, _, _ := pc.tun.Reseaux(ctx); courant.String() != "10.77.0.0/24" {
		t.Fatalf("réseau écrit sans confirmation : %s", courant)
	}

	w = page(t, pc.d, pc.admin, "POST", "/settings/network", url.Values{"network": {"10.88.0.0/24"}, "force": {"1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings/network" {
		t.Fatalf("code %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	if courant, _, _ := pc.tun.Reseaux(ctx); courant.String() != "10.88.0.0/24" {
		t.Fatalf("réseau courant %s", courant)
	}
	var n int
	pc.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'journal.tunnel_network_changed' AND acteur_id = ? AND detail = '10.77.0.0/24 → 10.88.0.0/24'`, pc.admin.ID).Scan(&n)
	if n != 1 {
		t.Errorf("journal : %d ligne(s)", n)
	}
	for fin := time.After(5 * time.Second); ; {
		select {
		case e := <-recus:
			if e.Type != evenements.ReglagesModifies {
				continue
			}
			if e.ActeurID == nil || *e.ActeurID != pc.admin.ID || e.Detail["tunnel_reseau"] != "10.88.0.0/24" {
				t.Fatalf("événement %+v", e)
			}
			return
		case <-fin:
			t.Fatal("reglages.modifies non publié")
		}
	}
}

func TestPageReseauInvalide(t *testing.T) {
	sansInterfaces(t)
	pc := nouveauParc(t, 0)
	for _, mauvais := range []string{"8.8.8.0/24", "10.0.0.0/8", "10.77.0.1/24", "x", ""} {
		if w := page(t, pc.d, pc.admin, "POST", "/settings/network", url.Values{"network": {mauvais}, "force": {"1"}}); w.Code != http.StatusBadRequest {
			t.Errorf("%q : code %d", mauvais, w.Code)
		}
	}
	if courant, _, _ := pc.tun.Reseaux(context.Background()); courant.String() != "10.77.0.0/24" {
		t.Fatalf("réseau courant %s", courant)
	}
}

// TestPageReseauRenumerotation : avec des boîtiers, changer le réseau
// démarre une renumérotation dont la page suit l'avancement ; un second
// changement est refusé tant qu'elle dure.
func TestPageReseauRenumerotation(t *testing.T) {
	sansInterfaces(t)
	pc := nouveauParc(t, 2)
	w := page(t, pc.d, pc.admin, "POST", "/settings/network", url.Values{"network": {"10.88.0.0/24"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("code %d\n%s", w.Code, w.Body)
	}
	b := page(t, pc.d, pc.admin, "GET", "/settings/network", nil).Body.String()
	for _, attendu := range []string{"Renumérotation", "10.77.0.0/24 → 10.88.0.0/24", "0/2", "Relais-01, Relais-02"} {
		if !strings.Contains(b, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	w = page(t, pc.d, pc.admin, "POST", "/settings/network", url.Values{"network": {"10.90.0.0/24"}})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "en cours") {
		t.Fatalf("seconde renumérotation : code %d", w.Code)
	}

	_, cible := pc.ips(t, pc.ids[0])
	pc.connecter(pc.ids[0], netip.MustParseAddr(cible))
	b = page(t, pc.d, pc.admin, "GET", "/settings/network", nil).Body.String()
	if !strings.Contains(b, "1/2") || strings.Contains(b, "Relais-01, ") {
		t.Errorf("avancement non suivi")
	}
}

// TestTunnelEtRebond : la page est rangée sous « Tunnel et rebond » ;
// cartes Tunnel WireGuard et Rebond SSH côte à côte, puis les pairs.
func TestTunnelEtRebond(t *testing.T) {
	sansInterfaces(t)
	pc := nouveauParc(t, 1)
	ancien := Rebond
	Rebond = func(context.Context, *app.Deps) (*VueRebond, error) {
		return &VueRebond{Ecoute: "[::]:2222", Empreinte: "SHA256:abc", Adresse: "ssh.example.test:2222", Port: "2222"}, nil
	}
	t.Cleanup(func() { Rebond = ancien })
	b := page(t, pc.d, pc.admin, "GET", "/settings/network", nil).Body.String()
	for _, attendu := range []string{
		"<h1>Réglages</h1>", `<nav class="sub"`, `class="on" href="/settings/network" aria-current="page">Tunnel et rebond</a>`,
		`<div class="grid2">`, "<h2>Tunnel WireGuard", "<h2>Rebond SSH", "<h2>Pairs",
		`action="/settings/network"`, `action="/settings/network/ssh" data-elevation`, `value="ssh.example.test:2222"`, "SHA256:abc",
		"<title>Tunnel et rebond · Relais</title>",
	} {
		if !strings.Contains(b, attendu) {
			t.Errorf("page sans %q", attendu)
		}
	}
	if strings.Contains(b, "docker-compose") {
		t.Error("texte explicatif encore affiché")
	}
}
