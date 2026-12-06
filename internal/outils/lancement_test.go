package outils

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Utilisateurs du banc : Léa voit le site 1, Marc le site 2, Bruno est admin.
var (
	lea   = &app.Utilisateur{ID: 1, Nom: "Léa", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{1}}
	marc  = &app.Utilisateur{ID: 2, Nom: "Marc", Role: "technicien", Droits: droits.Technicien(), Sites: []int64{2}}
	bruno = &app.Utilisateur{ID: 3, Nom: "Bruno", Role: "admin"}
)

// reseauRelais01 est le réseau remonté par le boîtier 1.
const reseauRelais01 = `{"profil":"dhcp","adresses":["192.0.2.10/24"],"passerelle":"192.0.2.1",
	"voisin":{"nom":"sw-coeur","port":"Gi1/0/1","protocole":"cdp","adresse":"192.0.2.2"},
	"voisins":[{"nom":"sw-coeur","port":"Gi1/0/1","protocole":"cdp","adresse":"192.0.2.2"}],
	"interfaces":[{"nom":"eth0","type":"ethernet","etat":"up","adresses":["192.0.2.10/24"]},{"nom":"eth1","type":"ethernet","etat":"down"}],
	"dns":["192.0.2.53","127.0.0.53","2001:db8::53"]}`

type banc struct {
	t   *testing.T
	d   *app.Deps
	fa  *apptest.FauxAgents
	mux *http.ServeMux
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	d := apptest.Deps(t)
	for _, q := range []string{
		`INSERT INTO sites (id, nom) VALUES (1, 'Clinique Nord'), (2, 'Cabinet Est')`,
		`INSERT INTO boitiers (id, nom, site_id, reseau_json) VALUES (1, 'Relais-01', 1, '` + reseauRelais01 + `'), (2, 'Relais-02', 2, NULL)`,
		`INSERT INTO utilisateurs (id, email, nom, role, mdp_hash, cree_le, tous_sites) VALUES (1, 'lea@example.test', 'Léa', 'technicien', 'x', 0, 0), (2, 'marc@example.test', 'Marc', 'technicien', 'x', 0, 0), (3, 'bruno@example.test', 'Bruno', 'admin', 'x', 0, 1)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (1, 1), (2, 2)`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b := &banc{t: t, d: d, fa: d.Agents.(*apptest.FauxAgents), mux: http.NewServeMux()}
	Register(b.mux, d)
	b.fa.Connecter(1)
	b.fa.Connecter(2)
	return b
}

// hub rend les routes du paquet derrière le middleware d'authentification,
// avec une session ouverte par passkey (dispensée d'élévation).
func (b *banc) hub(u *app.Utilisateur) http.Handler {
	return b.hubSession(u, b.session(u.ID, "passkey"))
}

func (b *banc) hubSession(u *app.Utilisateur, c *http.Cookie) http.Handler {
	h := auth.Middleware(b.d, b.mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(c)
		h.ServeHTTP(w, r)
	})
}

// session ouvre une session web complète, ouverte par le facteur donné.
func (b *banc) session(id int64, facteur string) *http.Cookie {
	jeton := fmt.Sprintf("session-%d-%s-%d", id, facteur, time.Now().UnixNano())
	if _, err := b.d.DB.Exec(`INSERT INTO sessions_web (jeton_hash, utilisateur_id, cree_le, expire_le, etat, facteur) VALUES (?, ?, ?, ?, 'ok', ?)`,
		store.HashJeton(jeton), id, time.Now().Unix(), time.Now().Add(time.Hour).Unix(), facteur); err != nil {
		b.t.Fatal(err)
	}
	return &http.Cookie{Name: "relais_session", Value: jeton}
}

func servir(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// poster envoie un formulaire.
func poster(h http.Handler, chemin string, v url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, chemin, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return servir(h, r)
}

// lancer lance un outil comme u et rend l'ID de l'exécution.
func (b *banc) lancer(u *app.Utilisateur, boitier int64, outil string, v url.Values) string {
	b.t.Helper()
	w := poster(b.hub(u), fmt.Sprintf("/devices/%d/tools/%s", boitier, outil), v)
	if w.Code != http.StatusSeeOther {
		b.t.Fatalf("lancer %s : %d %s", outil, w.Code, w.Body.String())
	}
	prefixe := fmt.Sprintf("/devices/%d/tools/runs/", boitier)
	id, ok := strings.CutPrefix(w.Header().Get("Location"), prefixe)
	if !ok || id == "" {
		b.t.Fatalf("redirection %q", w.Header().Get("Location"))
	}
	return id
}

// lancements rend les outil.lancer envoyés.
func (b *banc) lancements() []agentproto.OutilLancer {
	var l []agentproto.OutilLancer
	for _, e := range b.fa.Envois() {
		if e.Message.Type == agentproto.TOutilLancer {
			var o agentproto.OutilLancer
			if err := e.Message.Lire(&o); err != nil {
				b.t.Fatal(err)
			}
			l = append(l, o)
		}
	}
	return l
}

// recevoir fait recevoir au hub un message du boîtier.
func (b *banc) recevoir(boitier int64, t string, v any) {
	b.t.Helper()
	m, err := agentproto.Nouveau(t, v)
	if err != nil {
		b.t.Fatal(err)
	}
	b.fa.Recevoir(boitier, m)
}

func (b *banc) journal(action string) []string {
	b.t.Helper()
	rows, err := b.d.DB.Query(`SELECT detail FROM journal WHERE action = ? ORDER BY id`, action)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		l = append(l, s)
	}
	return l
}

// evenementSSE est un événement lu sur le flux d'une exécution.
type evenementSSE struct{ Nom, Donnee string }

// suivre ouvre le flux SSE de l'exécution et rend ses événements.
func suivre(t *testing.T, srv *httptest.Server, c *http.Cookie, chemin string) <-chan evenementSSE {
	t.Helper()
	ctx, annuler := context.WithCancel(context.Background())
	t.Cleanup(annuler)
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+chemin, nil)
	r.AddCookie(c)
	rep, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	if rep.StatusCode != http.StatusOK || !strings.HasPrefix(rep.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("flux : %d %s", rep.StatusCode, rep.Header.Get("Content-Type"))
	}
	ev := make(chan evenementSSE, 64)
	go func() {
		defer rep.Body.Close()
		defer close(ev)
		s := bufio.NewScanner(rep.Body)
		var e evenementSSE
		for s.Scan() {
			l := s.Text()
			switch {
			case l == "":
				if e.Nom != "" || e.Donnee != "" {
					ev <- e
				}
				e = evenementSSE{}
			case strings.HasPrefix(l, "event: "):
				e.Nom = l[len("event: "):]
			case strings.HasPrefix(l, "data: "):
				if e.Donnee != "" {
					e.Donnee += "\n"
				}
				e.Donnee += l[len("data: "):]
			}
		}
	}()
	return ev
}

func attendreEvenement(t *testing.T, ev <-chan evenementSSE) evenementSSE {
	t.Helper()
	select {
	case e, ok := <-ev:
		if !ok {
			t.Fatal("flux fermé")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("pas d'événement")
	}
	return evenementSSE{}
}

// TestLancerPing : le ping part vers le boîtier avec ses paramètres, ses
// lignes sont relayées en SSE, sa fin est gardée scellée et journalisée.
func TestLancerPing(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	l := b.lancements()
	if len(l) != 1 || l[0].ID != id || l[0].Type != agentproto.OutilPing || l[0].UtilisateurID != lea.ID ||
		l[0].Params["cible"] != "192.0.2.1" || l[0].Params["nombre"] != "4" || len(l[0].Params) != 2 {
		t.Fatalf("lancements %+v", l)
	}
	if j := b.journal("tools.audit.started"); len(j) != 1 || !strings.Contains(j[0], "ping") || !strings.Contains(j[0], "192.0.2.1") {
		t.Fatalf("journal %q", j)
	}

	c := b.session(lea.ID, "passkey")
	srv := httptest.NewServer(b.hubSession(lea, c))
	defer srv.Close()
	ev := suivre(t, srv, c, "/devices/1/tools/runs/"+id+"/events")
	b.recevoir(1, agentproto.TOutilLigne, agentproto.OutilLigne{ID: id, Ligne: "PING 192.0.2.1 56(84) bytes of data."})
	b.recevoir(1, agentproto.TOutilLigne, agentproto.OutilLigne{ID: id, Ligne: "64 bytes from 192.0.2.1: icmp_seq=1\n64 bytes from 192.0.2.1: icmp_seq=2"})
	// Une ligne d'un autre boîtier pour le même ID est ignorée.
	b.recevoir(2, agentproto.TOutilLigne, agentproto.OutilLigne{ID: id, Ligne: "intrus"})
	var lignes []string
	for len(lignes) < 3 {
		e := attendreEvenement(t, ev)
		if e.Nom != "ligne" {
			t.Fatalf("événement %+v", e)
		}
		lignes = append(lignes, e.Donnee)
	}
	if lignes[0] != "PING 192.0.2.1 56(84) bytes of data." || lignes[2] != "64 bytes from 192.0.2.1: icmp_seq=2" {
		t.Fatalf("lignes %q", lignes)
	}
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: id, Resultat: &agentproto.ResultatOutil{
		Type: "ping", Debut: 1796227200, Fin: 1796227204, Lignes: []string{"4 packets transmitted, 4 received"}}})
	if e := attendreEvenement(t, ev); e.Nom != "fin" {
		t.Fatalf("fin attendue : %+v", e)
	}
	var fini *int64
	var resultat []byte
	var erreur *string
	if err := b.d.DB.QueryRow(`SELECT fini_le, resultat, erreur FROM outils_executions WHERE id = ?`, id).Scan(&fini, &resultat, &erreur); err != nil {
		t.Fatal(err)
	}
	if fini == nil || erreur != nil || strings.Contains(string(resultat), "packets") {
		t.Fatalf("exécution : fini %v erreur %v résultat en clair %v", fini, erreur, strings.Contains(string(resultat), "packets"))
	}
	clair, err := b.d.Cles.Ouvrir(resultat)
	if err != nil {
		t.Fatal(err)
	}
	var r agentproto.ResultatOutil
	if err := json.Unmarshal(clair, &r); err != nil || r.Type != "ping" || len(r.Lignes) != 1 {
		t.Fatalf("résultat %s", clair)
	}
	// La page du résultat montre la sortie gardée ; le flux d'une
	// exécution finie rend tout de suite sa fin.
	w := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools/runs/"+id, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "4 packets transmitted, 4 received") || strings.Contains(w.Body.String(), "data-flux") {
		t.Fatalf("page du résultat : %d\n%s", w.Code, w.Body.String())
	}
	ev = suivre(t, srv, c, "/devices/1/tools/runs/"+id+"/events")
	if e := attendreEvenement(t, ev); e.Nom != "fin" {
		t.Fatalf("flux d'une exécution finie : %+v", e)
	}
}

// TestLancementRefuse : boîtier hors ligne, cible invalide, réseau trop
// grand, interface inconnue, outil inconnu : rien n'est envoyé.
func TestLancementRefuse(t *testing.T) {
	b := nouveauBanc(t)
	cas := []struct {
		outil string
		v     url.Values
		code  int
	}{
		{"ping", url.Values{"cible": {"-c 1000 192.0.2.1"}, "nombre": {"4"}}, http.StatusUnprocessableEntity},
		{"ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"100000"}}, http.StatusUnprocessableEntity},
		{"traceroute", url.Values{"cible": {""}}, http.StatusUnprocessableEntity},
		{"dns", url.Values{"nom": {"a b"}}, http.StatusUnprocessableEntity},
		{"dns", url.Values{"nom": {"sw1.example.test"}, "serveur": {"pas une ip"}}, http.StatusUnprocessableEntity},
		// La passerelle n'est pas un DNS du boîtier : il la refuserait.
		{"dns", url.Values{"nom": {"sw1.example.test"}, "serveur": {"192.0.2.1"}}, http.StatusUnprocessableEntity},
		{"scan", url.Values{"profil": {"decouverte"}, "cible": {"10.0.0.0/16"}}, http.StatusUnprocessableEntity},
		{"scan", url.Values{"profil": {"tout"}, "cible": {"192.0.2.0/24"}}, http.StatusUnprocessableEntity},
		{"capture", url.Values{"interface": {"wlan9"}, "duree": {"60"}}, http.StatusUnprocessableEntity},
		{"capture", url.Values{"interface": {"eth0"}, "duree": {"7"}}, http.StatusUnprocessableEntity},
		{"capture", url.Values{"interface": {"eth0"}, "duree": {"60"}, "filtre": {"port 22\nrm"}}, http.StatusUnprocessableEntity},
		{"shell", url.Values{}, http.StatusNotFound},
	}
	for _, c := range cas {
		if w := poster(b.hub(lea), "/devices/1/tools/"+c.outil, c.v); w.Code != c.code {
			t.Errorf("%s %v : %d", c.outil, c.v, w.Code)
		}
	}
	b.fa.Deconnecter(1)
	if w := poster(b.hub(lea), "/devices/1/tools/ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}}); w.Code != http.StatusConflict {
		t.Errorf("hors ligne : %d", w.Code)
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("envoyés : %+v", l)
	}
	var n int
	b.d.DB.QueryRow(`SELECT COUNT(*) FROM outils_executions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d exécutions gardées", n)
	}
}

// TestSaisieLibre : une cible saisie l'emporte sur la cible choisie ; un
// nom d'hôte est accepté ; un réseau de scan est ramené à son préfixe.
func TestSaisieLibre(t *testing.T) {
	b := nouveauBanc(t)
	b.lancer(lea, 1, "traceroute", url.Values{"cible": {"192.0.2.1"}, "saisie": {"sw1.example.test"}})
	b.lancer(lea, 1, "scan", url.Values{"profil": {"ports-courants"}, "cible": {"192.0.2.77/24"}})
	b.lancer(lea, 1, "dns", url.Values{"nom": {"sw1.example.test"}, "serveur": {"192.0.2.53"}})
	l := b.lancements()
	if len(l) != 3 || l[0].Params["cible"] != "sw1.example.test" || l[1].Params["cible"] != "192.0.2.0/24" || l[1].Params["profil"] != "ports-courants" ||
		l[2].Params["nom"] != "sw1.example.test" || l[2].Params["serveur"] != "192.0.2.53" {
		t.Fatalf("lancements %+v", l)
	}
}

// TestCaptureElevation : lancer une capture exige l'élévation, comme la
// console ; un ping non.
func TestCaptureElevation(t *testing.T) {
	b := nouveauBanc(t)
	c := b.session(lea.ID, "totp")
	h := b.hubSession(lea, c)
	capture := url.Values{"interface": {"eth0"}, "duree": {"60"}, "filtre": {"port 22"}}
	if w := poster(h, "/devices/1/tools/capture", capture); w.Code != http.StatusForbidden {
		t.Fatalf("capture sans élévation : %d", w.Code)
	}
	if w := poster(h, "/devices/1/tools/ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("ping : %d", w.Code)
	}
	if _, err := b.d.DB.Exec(`INSERT INTO elevations (jeton_hash, session_hash, cree_le, expire_le) VALUES (?, ?, ?, ?)`,
		store.HashJeton("jeton-eleve"), store.HashJeton(c.Value), time.Now().Unix(), time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	capture.Set("elevation", "jeton-eleve")
	if w := poster(h, "/devices/1/tools/capture", capture); w.Code != http.StatusSeeOther {
		t.Fatalf("capture avec élévation : %d %s", w.Code, w.Body.String())
	}
	l := b.lancements()
	if len(l) != 2 || l[1].Type != "capture" || l[1].Params["interface"] != "eth0" || l[1].Params["duree"] != "60" ||
		l[1].Params["filtre"] != "port 22" || l[1].Params["taille_max"] != fmt.Sprint(agentproto.TailleMaxCapture) {
		t.Fatalf("lancements %+v", l)
	}
}

// TestLimiteSimultanes : quatre outils au plus en cours par boîtier, une
// seule capture et un seul scan ; la fin d'un outil libère sa place.
func TestLimiteSimultanes(t *testing.T) {
	b := nouveauBanc(t)
	scan := url.Values{"profil": {"decouverte"}, "cible": {"192.0.2.0/24"}}
	premier := b.lancer(lea, 1, "scan", scan)
	if w := poster(b.hub(lea), "/devices/1/tools/scan", scan); w.Code != http.StatusConflict {
		t.Fatalf("deuxième scan : %d", w.Code)
	}
	for i := 0; i < 3; i++ {
		b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	}
	if w := poster(b.hub(lea), "/devices/1/tools/ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}}); w.Code != http.StatusConflict {
		t.Fatalf("cinquième outil : %d", w.Code)
	}
	// L'autre boîtier n'est pas concerné.
	b.lancer(marc, 2, "ping", url.Values{"saisie": {"198.51.100.1"}, "nombre": {"4"}})
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: premier, Erreur: "scan déjà en cours"})
	b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	var erreur string
	b.d.DB.QueryRow(`SELECT erreur FROM outils_executions WHERE id = ?`, premier).Scan(&erreur)
	if erreur != "scan déjà en cours" {
		t.Fatalf("erreur gardée %q", erreur)
	}
}

// TestArreter : l'arrêt part vers le boîtier et est journalisé ; une
// exécution finie ne s'arrête plus.
func TestArreter(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "traceroute", url.Values{"cible": {"192.0.2.1"}})
	if w := poster(b.hub(lea), "/devices/1/tools/runs/"+id+"/stop", nil); w.Code != http.StatusSeeOther {
		t.Fatalf("arrêt : %d", w.Code)
	}
	var arrets []agentproto.OutilArreter
	for _, e := range b.fa.Envois() {
		if e.Message.Type == agentproto.TOutilArreter {
			var a agentproto.OutilArreter
			e.Message.Lire(&a)
			arrets = append(arrets, a)
		}
	}
	if len(arrets) != 1 || arrets[0].ID != id {
		t.Fatalf("arrêts %+v", arrets)
	}
	if j := b.journal("tools.audit.stopped"); len(j) != 1 {
		t.Fatalf("journal %q", j)
	}
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: id, Resultat: &agentproto.ResultatOutil{Type: "traceroute", Erreur: "arrêté"}})
	if w := poster(b.hub(lea), "/devices/1/tools/runs/"+id+"/stop", nil); w.Code != http.StatusConflict {
		t.Fatalf("arrêt d'une exécution finie : %d", w.Code)
	}
}

// TestDelaiDepasse : une exécution sans fin est close par le hub, et le
// boîtier reçoit l'arrêt.
func TestDelaiDepasse(t *testing.T) {
	avant := delaiMax
	delaiMax = func(string, map[string]string) time.Duration { return 50 * time.Millisecond }
	t.Cleanup(func() { delaiMax = avant })
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	limite := time.Now().Add(5 * time.Second)
	for {
		var erreur *string
		b.d.DB.QueryRow(`SELECT erreur FROM outils_executions WHERE id = ? AND fini_le IS NOT NULL`, id).Scan(&erreur)
		if erreur != nil {
			if *erreur != erreurDelai {
				t.Fatalf("erreur %q", *erreur)
			}
			break
		}
		if time.Now().After(limite) {
			t.Fatal("exécution jamais close")
		}
		time.Sleep(10 * time.Millisecond)
	}
	arret := false
	for _, e := range b.fa.Envois() {
		arret = arret || e.Message.Type == agentproto.TOutilArreter
	}
	if !arret {
		t.Fatal("arrêt non envoyé au boîtier")
	}
}

// TestOrphelinsClos : au démarrage, une exécution laissée en cours par un
// hub arrêté est close comme interrompue.
func TestOrphelinsClos(t *testing.T) {
	d := apptest.Deps(t)
	if _, err := d.DB.Exec(`INSERT INTO boitiers (id, nom) VALUES (1, 'Relais-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, lance_le) VALUES ('o-vieux', 1, 'ping', 1)`); err != nil {
		t.Fatal(err)
	}
	Register(http.NewServeMux(), d)
	var erreur *string
	d.DB.QueryRow(`SELECT erreur FROM outils_executions WHERE id = 'o-vieux' AND fini_le IS NOT NULL`).Scan(&erreur)
	if erreur == nil || *erreur != erreurInterrompu {
		t.Fatalf("orphelin : %v", erreur)
	}
}

// TestAgentTropAncien : un agent 0.3.1 ignore outil.lancer ; le hub
// refuse le lancement plutôt que d'occuper un emplacement jusqu'au délai,
// et la page dit de mettre l'agent à jour. Un agent « dev » est récent.
func TestAgentTropAncien(t *testing.T) {
	b := nouveauBanc(t)
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = '0.3.1' WHERE id = 1`)
	ping := url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}}
	for range enCoursMax + 1 {
		w := poster(b.hub(lea), "/devices/1/tools/ping", ping)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "0.4.0") {
			t.Fatalf("agent 0.3.1 : %d %s", w.Code, w.Body.String())
		}
	}
	if l := b.lancements(); len(l) != 0 {
		t.Fatalf("envoyés : %+v", l)
	}
	w := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `action="/devices/1/tools/ping"`) || !strings.Contains(w.Body.String(), "0.4.0") {
		t.Fatalf("page, agent 0.3.1 : %d", w.Code)
	}
	b.d.DB.Exec(`UPDATE boitiers SET version_agent = 'dev' WHERE id = 1`)
	b.lancer(lea, 1, "ping", ping)
}
