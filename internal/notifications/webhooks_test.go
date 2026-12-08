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
	var m struct {
		Embeds []struct {
			Title, Description, URL, Timestamp string
			Color                              int
			Fields                             []struct{ Name, Value string }
			Footer                             struct{ Text string }
		}
	}
	if err := json.Unmarshal(corps, &m); err != nil || len(m.Embeds) != 1 {
		t.Fatalf("corps %s : %v", corps, err)
	}
	e := m.Embeds[0]
	if e.Title != "Relais-04 · Clinique Nord paired" || !strings.Contains(e.Description, "paired") || e.URL != "https://relais.example.test/devices/4" ||
		e.Color != couleurs[tonInfo] || e.Footer.Text != "Relais" || h.Get("Content-Type") != "application/json" {
		t.Errorf("carte : %s, %s", corps, h.Get("Content-Type"))
	}
	if _, err := time.Parse(time.RFC3339, e.Timestamp); err != nil {
		t.Errorf("horodatage %q", e.Timestamp)
	}
}

// TestCartes : les détails d'un événement sont traduits, en champs pour
// Discord et Slack ; ce qui ne sert qu'au lien ou répète la phrase n'y
// est pas.
func TestCartes(t *testing.T) {
	b := int64(4)
	e := evenements.Evenement{Type: evenements.BoitierTechnicien, BoitierID: &b, Acteur: "Léa",
		Detail: map[string]string{"action": "entree", "origine": "web", "nom": "Relais-04", "execution": "x-1", "raison": "<b>"}}
	sujet, phrase, details := rediger("fr", e, "Relais-04", "Clinique Nord", "")
	if len(details) != 3 || details[0] != (Detail{"Action", "Entrée"}) || details[1] != (Detail{"Origine", "Interface web"}) || details[2] != (Detail{"Raison", "<b>"}) {
		t.Fatalf("détails : %+v", details)
	}
	if _, texte := message("en", e, "Relais-04", "Clinique Nord", ""); !strings.Contains(texte, "\nAction : Entered\nSource : Web interface") || strings.Contains(texte, "x-1") {
		t.Errorf("texte : %s", texte)
	}
	k := carte{Titre: sujet, Phrase: phrase, Details: details, Ton: ton(evenements.BoitierHorsLigne), Lien: "https://relais.example.test/devices/4", Bouton: "Ouvrir dans Relais"}
	var d struct {
		Embeds []struct {
			Color  int
			Fields []struct {
				Name, Value string
				Inline      bool
			}
		}
	}
	if err := json.Unmarshal(corpsWebhook("discord", corpsJSON{}, k), &d); err != nil || len(d.Embeds) != 1 || len(d.Embeds[0].Fields) != 3 ||
		d.Embeds[0].Fields[1].Value != "Interface web" || !d.Embeds[0].Fields[1].Inline || d.Embeds[0].Color != 0xD64545 {
		t.Errorf("discord : %+v %v", d, err)
	}
	s := string(corpsWebhook("slack", corpsJSON{}, k))
	for _, m := range []string{`"type":"header"`, `"text":"Origine\nInterface web"`, `"url":"https://relais.example.test/devices/4"`, `"text":"Ouvrir dans Relais"`} {
		if !strings.Contains(s, m) {
			t.Errorf("slack sans %s : %s", m, s)
		}
	}
	h := htmlMail("fr", sujet, phrase, details, tonAlerte, k.Lien, k.Bouton, "")
	for _, m := range []string{`lang="fr"`, ">Origine</td>", ">Interface web</td>", "&lt;b&gt;", ` href="https://relais.example.test/devices/4"`, "#d64545", "prefers-color-scheme:dark"} {
		if !strings.Contains(h, m) {
			t.Errorf("mail sans %s", m)
		}
	}
	if strings.Contains(h, "<b>") {
		t.Error("détail non échappé dans le mail")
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
	var m struct {
		Text   string
		Blocks []map[string]any
	}
	if err := json.Unmarshal(corps, &m); err != nil || !strings.Contains(m.Text, "Relais-04") || len(m.Blocks) != 3 || m.Blocks[0]["type"] != "header" {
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
