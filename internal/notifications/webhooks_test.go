package notifications

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
)

// recepteurTLS est un récepteur servi en HTTPS ; le client des webhooks
// fait confiance à son certificat le temps du test.
func recepteurTLS(t *testing.T) (*recepteur, *httptest.Server) {
	t.Helper()
	r := &recepteur{code: 204, recu: make(chan struct{}, 64)}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.corps = append(r.corps, b)
		r.entete = append(r.entete, req.Header.Clone())
		r.mu.Unlock()
		w.WriteHeader(r.code)
		r.recu <- struct{}{}
	}))
	t.Cleanup(srv.Close)
	ancien := clientWebhooks
	clientWebhooks = srv.Client()
	t.Cleanup(func() { clientWebhooks = ancien })
	return r, srv
}

func demarrer(t *testing.T, d *app.Deps) {
	t.Helper()
	ctx, arreter := context.WithCancel(context.Background())
	t.Cleanup(arreter)
	Demarrer(ctx, d)
}

func appairer(d *app.Deps) {
	b := int64(4)
	d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierAppaire, BoitierID: &b, Acteur: "Relais-04"})
}

func TestDiscord(t *testing.T) {
	d := banc(t)
	r, srv := recepteurTLS(t)
	webhook(t, d, "Discord", "discord", srv.URL+"/api/webhooks/1/abc", evenements.BoitierAppaire)
	demarrer(t, d)
	appairer(d)
	attendreRecu(t, r, 5*time.Second)
	corps, h := r.dernier()
	var m map[string]string
	if err := json.Unmarshal(corps, &m); err != nil || len(m) != 1 || !strings.Contains(m["content"], "Relais-04") {
		t.Fatalf("corps %s : %v", corps, err)
	}
	if !strings.Contains(m["content"], "paired") || h.Get("Content-Type") != "application/json" {
		t.Errorf("message hors de l'anglais ou type : %s, %s", corps, h.Get("Content-Type"))
	}
}

func TestSlack(t *testing.T) {
	d := banc(t)
	r, srv := recepteurTLS(t)
	webhook(t, d, "Slack", "slack", srv.URL+"/services/T0/B0/x", evenements.BoitierAppaire)
	demarrer(t, d)
	appairer(d)
	attendreRecu(t, r, 5*time.Second)
	corps, _ := r.dernier()
	var m map[string]string
	if err := json.Unmarshal(corps, &m); err != nil || len(m) != 1 || !strings.Contains(m["text"], "Relais-04") {
		t.Fatalf("corps %s : %v", corps, err)
	}
}

// TestSignatureJSON : le corps générique porte les champs attendus et sa
// signature HMAC-SHA256 se vérifie avec le secret rendu à la création.
func TestSignatureJSON(t *testing.T) {
	d := banc(t)
	r, srv := nouveauRecepteur(t, 200)
	_, secret, err := AjouterWebhook(context.Background(), d, bruno,
		Webhook{Nom: "Supervision", Type: "json", Langue: "fr", Evenements: []evenements.Type{evenements.BoitierAppaire}, Actif: true}, srv.URL, "")
	if err != nil || len(secret) < 32 {
		t.Fatalf("secret %q : %v", secret, err)
	}
	demarrer(t, d)
	appairer(d)
	attendreRecu(t, r, 5*time.Second)
	corps, h := r.dernier()
	ts := h.Get("X-Relais-Timestamp")
	if n, err := strconv.ParseInt(ts, 10, 64); err != nil || time.Since(time.Unix(n, 0)) > time.Minute {
		t.Fatalf("horodatage %q", ts)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + string(corps)))
	if h.Get("X-Relais-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("signature %q", h.Get("X-Relais-Signature"))
	}
	var m map[string]any
	if err := json.Unmarshal(corps, &m); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"evenement", "quand", "boitier", "site", "utilisateur", "acteur", "detail", "texte"} {
		if _, ok := m[c]; !ok {
			t.Errorf("champ %q absent : %s", c, corps)
		}
	}
	if m["evenement"] != "boitier.appaire" || m["boitier"] != "Relais-04" || m["site"] != "Clinique Nord" || !strings.Contains(m["texte"].(string), "appairé") {
		t.Errorf("corps %s", corps)
	}
	// Le secret n'est jamais relu en clair par la liste.
	ws, _ := ListerWebhooks(context.Background(), d)
	if b, _ := json.Marshal(ws); strings.Contains(string(b), secret) || strings.Contains(string(b), srv.URL) {
		t.Error("secret ou URL dans la liste")
	}
}

// TestEvenementsFiltres : une cible ne reçoit que ses événements ; une
// cible désactivée ne reçoit rien.
func TestEvenementsFiltres(t *testing.T) {
	d := banc(t)
	r, srv := nouveauRecepteur(t, 200)
	webhook(t, d, "Appairages", "json", srv.URL, evenements.BoitierAppaire)
	autre, srvAutre := nouveauRecepteur(t, 200)
	id := webhook(t, d, "Désactivé", "json", srvAutre.URL, evenements.BoitierAppaire)
	if err := DesactiverWebhook(context.Background(), d, bruno, id); err != nil {
		t.Fatal(err)
	}
	demarrer(t, d)
	b := int64(4)
	d.Evenements.Publier(evenements.Evenement{Type: evenements.BoitierEnLigne, BoitierID: &b})
	d.Evenements.Publier(evenements.Evenement{Type: evenements.ReglagesModifies})
	appairer(d)
	attendreRecu(t, r, 5*time.Second)
	time.Sleep(200 * time.Millisecond)
	if r.nombre() != 1 || autre.nombre() != 0 {
		t.Fatalf("%d reçu(s), %d par la cible désactivée", r.nombre(), autre.nombre())
	}
	corps, _ := r.dernier()
	if !strings.Contains(string(corps), `"boitier.appaire"`) {
		t.Errorf("corps %s", corps)
	}
	if err := ReactiverWebhook(context.Background(), d, bruno, id); err != nil {
		t.Fatal(err)
	}
	appairer(d)
	attendreRecu(t, autre, 5*time.Second)
}

// TestURLWebhook : https exigé, http accepté pour une cible json sur une
// adresse privée seulement.
func TestURLWebhook(t *testing.T) {
	d := banc(t)
	ctx := context.Background()
	for _, c := range []struct {
		typ, url string
		ok       bool
	}{
		{"discord", "https://discord.example.test/api/webhooks/1/x", true},
		{"discord", "http://discord.example.test/api/webhooks/1/x", false},
		{"slack", "http://192.0.2.10/hook", false},
		{"json", "http://192.168.1.20:8080/hook", true},
		{"json", "http://10.0.0.5/hook", true},
		{"json", "http://198.51.100.7/hook", false},
		{"json", "http://hook.example.test/x", false},
		{"json", "ftp://192.168.1.20/x", false},
		{"teams", "https://teams.example.test/x", false},
	} {
		_, _, err := AjouterWebhook(ctx, d, bruno, Webhook{Nom: "x", Type: c.typ, Langue: "en", Actif: true}, c.url, "")
		if (err == nil) != c.ok {
			t.Errorf("%s %s : %v", c.typ, c.url, err)
		}
	}
}

// TestTesterWebhook : envoi direct, hors file, en moins de 10 s.
func TestTesterWebhook(t *testing.T) {
	d := banc(t)
	r, srv := nouveauRecepteur(t, 200)
	id := webhook(t, d, "Supervision", "json", srv.URL)
	if err := TesterWebhook(context.Background(), d, id); err != nil {
		t.Fatal(err)
	}
	if r.nombre() != 1 || compter(t, d, `SELECT COUNT(*) FROM envois`) != 0 {
		t.Fatalf("%d reçu(s)", r.nombre())
	}
	r.code = 500
	if err := TesterWebhook(context.Background(), d, id); err == nil {
		t.Error("échec non remonté")
	}
}
