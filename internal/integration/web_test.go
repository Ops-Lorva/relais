package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agent"
	"github.com/Ops-Lorva/relais/internal/agent/ecran"
	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// serviceEcranTest plays relais-web.socket: it reads the request, answers
// (refusal if the address ends with /occupe), then sends the RFB greeting
// and echoes back what it receives. No browser is launched.
type serviceEcranTest struct {
	l        net.Listener
	demandes chan ecran.Demande
}

func lancerServiceEcran(t *testing.T) *serviceEcranTest {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "web.sock"))
	if err != nil {
		t.Fatal(err)
	}
	s := &serviceEcranTest{l: l, demandes: make(chan ecran.Demande, 8)}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.servir(c)
		}
	}()
	return s
}

func (s *serviceEcranTest) servir(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	d, _, err := ecran.LireDemande(r)
	if err != nil {
		fmt.Fprintf(c, `{"erreur":%q}`+"\n", ecran.RaisonCibleRefusee)
		return
	}
	s.demandes <- d
	if strings.HasSuffix(d.URL, "/absent") {
		fmt.Fprintf(c, `{"erreur":%q}`+"\n", ecran.RaisonNavigateurAbsent)
		return
	}
	io.WriteString(c, "{}\nRFB 003.008\n")
	io.Copy(c, r)
}

// fournisseurWeb leads the web streams to a provider set on the test
// service's socket; the rest goes to the agent's provider.
type fournisseurWeb struct {
	*agent.Fournisseur
	web *agent.Fournisseur
}

func (f fournisseurWeb) Ouvrir(ctx context.Context, o agentproto.OuvrirFlux) (agentproto.Flux, error) {
	if o.Type == agentproto.TypeWeb {
		return f.web.Ouvrir(ctx, o)
	}
	return f.Fournisseur.Ouvrir(ctx, o)
}

func (n *navigateur) ouvrirWeb(boitierID int64, adresse string) (*websocket.Conn, *http.Response, error) {
	q := url.Values{"device": {fmt.Sprint(boitierID)}, "url": {adresse}, "w": {"1024"}, "h": {"700"}}
	ctx, annuler := context.WithTimeout(context.Background(), delaiEtape)
	defer annuler()
	ws, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(n.base, "http")+"/ws/web?"+q.Encode(),
		&websocket.DialOptions{HTTPClient: n.client, Subprotocols: []string{"relais", "relais.elevation." + n.elever()}})
	if err == nil {
		n.t.Cleanup(func() { ws.CloseNow() })
	}
	return ws, res, err
}

// TestBoutEnBoutWeb: hub, real agent and test screen service. The site's
// technician opens the Web tab on a private address: the RFB stream goes
// both ways, the opening appears in the history, a second screen is
// refused while the first is open; a public address opens too. A name,
// loopback, a technician of another site and a box without a browser are
// refused.
func TestBoutEnBoutWeb(t *testing.T) {
	h, err := demarrerHub(t, t.TempDir(), cleA, "")
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	site := creerSite(t, admin, "Usine")
	autre := creerSite(t, admin, "Entrepôt")
	tech := creerTechnicien(t, h, admin, "Tania", site)
	etranger := creerTechnicien(t, h, admin, "Enzo", autre)

	service := lancerServiceEcran(t)
	exiger(t, "page d'ajout", admin.get("/devices/new"), http.StatusOK)
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{"nom": {"Relais-web"}, "site_id": {fmt.Sprint(site)}}), http.StatusOK)
	a := lancerAgentAvec(t, h.URL, codeAffiche(t, r.Corps), func(f *agent.Fournisseur) agentclient.Fournisseur {
		web := agent.NouveauFournisseur(agent.Config{Racine: t.TempDir(), SocketWeb: service.l.Addr().String()}, &agentclient.EtatLocal{})
		return fournisseurWeb{Fournisseur: f, web: web}
	})
	id := a.Rep.BoitierID
	attendre(t, "boîtier en ligne", func() bool { return h.P.EnLigne(id) })

	page := exiger(t, "onglet Web", tech.get(fmt.Sprintf("/devices/%d/web", id)), http.StatusOK)
	for _, m := range []string{`data-web data-boitier="` + fmt.Sprint(id) + `"`, `src="/static/js/web.js"`, `href="/devices/` + fmt.Sprint(id) + `/web"`} {
		if !strings.Contains(page.Corps, m) {
			t.Errorf("onglet Web : %q absent", m)
		}
	}
	exiger(t, "onglet Web d'un autre site", etranger.get(fmt.Sprintf("/devices/%d/web", id)), http.StatusNotFound)

	// Refusal before any opening, its reason as the close reason: name,
	// loopback; other site.
	for _, adresse := range []string{"http://example.com/", "switch.local", "127.0.0.1"} {
		ws, _, err := tech.ouvrirWeb(id, adresse)
		if err != nil {
			t.Fatalf("%s : %v", adresse, err)
		}
		ctx, annuler := context.WithTimeout(context.Background(), delaiEtape)
		_, _, err = ws.Read(ctx)
		annuler()
		if websocket.CloseStatus(err) != 4000 || !strings.Contains(err.Error(), "Adresse refusée") {
			t.Errorf("%s : %v", adresse, err)
		}
	}
	if _, res, err := etranger.ouvrirWeb(id, "10.20.0.1"); err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Errorf("autre site : %v, %v", res, err)
	}
	select {
	case d := <-service.demandes:
		t.Fatalf("demande parvenue au boîtier malgré le refus : %+v", d)
	default:
	}

	// Opening: an entry without a scheme counts as http, the size is passed
	// on.
	ws, _, err := tech.ouvrirWeb(id, "10.20.0.1:8080/ui")
	if err != nil {
		t.Fatalf("ouverture : %v", err)
	}
	select {
	case d := <-service.demandes:
		if d.URL != "http://10.20.0.1:8080/ui" || d.Largeur != 1024 || d.Hauteur != 700 {
			t.Errorf("demande : %+v", d)
		}
	case <-time.After(delaiEtape):
		t.Fatal("aucune demande au service d'écran")
	}
	ctx, annuler := context.WithTimeout(context.Background(), delaiEtape)
	defer annuler()
	lire := func(attendu string) {
		t.Helper()
		var recu []byte
		for len(recu) < len(attendu) {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("lecture : %v (reçu %q)", err, recu)
			}
			if typ != websocket.MessageBinary {
				t.Fatalf("message texte : %q", b)
			}
			recu = append(recu, b...)
		}
		if string(recu) != attendu {
			t.Fatalf("reçu %q, attendu %q", recu, attendu)
		}
	}
	lire("RFB 003.008\n")
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("RFB 003.008\n")); err != nil {
		t.Fatal(err)
	}
	lire("RFB 003.008\n")

	// A single screen per box.
	ws2, _, err := admin.ouvrirWeb(id, "10.20.0.2")
	if err != nil {
		t.Fatalf("second écran : %v", err)
	}
	if _, _, err := ws2.Read(ctx); websocket.CloseStatus(err) != 4000 || !strings.Contains(err.Error(), "déjà ouvert") {
		t.Errorf("second écran : %v", err)
	}

	var n int
	attendre(t, "ouverture à l'historique", func() bool {
		h.D.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE boitier_id = ? AND action = 'journal.web_opened' AND detail = '10.20.0.1:8080'`, id).Scan(&n)
		return n == 1
	})

	// Closing by the browser: the screen is released.
	ws.Close(websocket.StatusNormalClosure, "")
	attendre(t, "écran libéré", func() bool {
		ws3, _, err := tech.ouvrirWeb(id, "10.20.0.3/absent")
		if err != nil {
			return false
		}
		_, _, err = ws3.Read(ctx)
		return websocket.CloseStatus(err) == 4000 && strings.Contains(err.Error(), "Chromium")
	})

	// A public address: the box's routing decides.
	if _, _, err := tech.ouvrirWeb(id, "74.95.233.166"); err != nil {
		t.Fatalf("adresse publique : %v", err)
	}
	for {
		select {
		case d := <-service.demandes:
			if d.URL == "http://74.95.233.166/" {
				return
			}
		case <-time.After(delaiEtape):
			t.Fatal("adresse publique : aucune demande au service d'écran")
		}
	}
}

// TestBancWeb is not a test: with RELAIS_BANC_WEB=<dossier>, it serves a
// hub installed on RELAIS_BANC_ADRESSE and writes banc.json into the
// folder (address, pairing code, cookies and the admin's TOTP secret),
// then waits for the "stop" file. A real agent pairs with it to try the
// Web tab with a real Chromium.
func TestBancWeb(t *testing.T) {
	dossier := os.Getenv("RELAIS_BANC_WEB")
	if dossier == "" {
		t.Skip("RELAIS_BANC_WEB non posé")
	}
	h, err := demarrerHub(t, t.TempDir(), cleA, os.Getenv("RELAIS_BANC_ADRESSE"))
	if err != nil {
		t.Fatal(err)
	}
	admin := installer(t, h)
	site := creerSite(t, admin, "Banc")
	exiger(t, "page d'ajout", admin.get("/devices/new"), http.StatusOK)
	r := exiger(t, "code d'appairage", admin.post("/devices/new", url.Values{"nom": {"Relais-banc"}, "site_id": {fmt.Sprint(site)}}), http.StatusOK)
	u, _ := url.Parse(h.URL)
	var cookies []map[string]string
	for _, c := range admin.client.Jar.Cookies(u) {
		cookies = append(cookies, map[string]string{"name": c.Name, "value": c.Value})
	}
	b, _ := json.Marshal(map[string]any{"url": h.URL, "code": codeAffiche(t, r.Corps), "cookies": cookies, "totp": admin.secret})
	if err := os.WriteFile(filepath.Join(dossier, "banc.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dossier, "stop")); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
