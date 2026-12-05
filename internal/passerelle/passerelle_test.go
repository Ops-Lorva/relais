package passerelle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// hubAgents rend une passerelle servant /agent/v1 sur un serveur de test,
// avec le site 1 (Clinique Nord). Les délais se règlent avant le premier
// appel par reglerDelais.
type hubTest struct {
	d   *app.Deps
	p   *Passerelle
	srv *httptest.Server
}

func hubAgents(t *testing.T, reglerDelais ...func(*Passerelle)) *hubTest {
	t.Helper()
	d := apptest.Deps(t)
	if _, err := d.DB.Exec(`INSERT INTO sites (id, nom, cree_le) VALUES (1, 'Clinique Nord', 1)`); err != nil {
		t.Fatal(err)
	}
	p := New(d)
	for _, f := range reglerDelais {
		f(p)
	}
	srv := httptest.NewServer(p.HandlerAgents())
	t.Cleanup(srv.Close)
	return &hubTest{d: d, p: p, srv: srv}
}

// boitier crée un boîtier appairé sur le site 1 et rend son id et son jeton.
func (h *hubTest) boitier(t *testing.T, nom string) (int64, string) {
	t.Helper()
	jeton, err := nouveauJeton()
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.d.DB.Exec(`INSERT INTO boitiers (nom, site_id, jeton_hash, cree_le) VALUES (?, 1, ?, 1)`, nom, store.HashJeton(jeton))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id, jeton
}

// fauxAgent est l'agent de test, côté boîtier.
type fauxAgent struct {
	t *testing.T
	c *websocket.Conn
}

func (h *hubTest) composer(t *testing.T, jeton string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, annuler := context.WithTimeout(context.Background(), echeance(t))
	defer annuler()
	url := "ws" + strings.TrimPrefix(h.srv.URL, "http") + "/agent/v1"
	entetes := http.Header{}
	if jeton != "" {
		entetes.Set("Authorization", "Bearer "+jeton)
	}
	return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: entetes})
}

func (h *hubTest) connecter(t *testing.T, jeton string) *fauxAgent {
	t.Helper()
	c, _, err := h.composer(t, jeton)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(1 << 20)
	t.Cleanup(func() { c.CloseNow() })
	return &fauxAgent{t: t, c: c}
}

func (a *fauxAgent) envoyer(typ string, v any) {
	a.t.Helper()
	m, err := agentproto.Nouveau(typ, v)
	if err != nil {
		a.t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := a.c.Write(context.Background(), websocket.MessageText, b); err != nil {
		a.t.Fatal(err)
	}
}

func (a *fauxAgent) envoyerTrame(canal uint32, p string) {
	a.t.Helper()
	if err := a.c.Write(context.Background(), websocket.MessageBinary, agentproto.EncoderTrame(canal, []byte(p))); err != nil {
		a.t.Fatal(err)
	}
}

// lire rend le prochain message, texte ou binaire.
func (a *fauxAgent) lire() (websocket.MessageType, []byte, error) {
	ctx, annuler := context.WithTimeout(context.Background(), echeance(a.t))
	defer annuler()
	return a.c.Read(ctx)
}

// attendre lit jusqu'au message texte du type donné.
func (a *fauxAgent) attendre(typ string) agentproto.Message {
	a.t.Helper()
	for {
		mt, b, err := a.lire()
		if err != nil {
			a.t.Fatalf("en attendant %s : %v", typ, err)
		}
		if mt != websocket.MessageText {
			continue
		}
		var m agentproto.Message
		if err := json.Unmarshal(b, &m); err != nil {
			a.t.Fatal(err)
		}
		if m.Type == typ {
			return m
		}
	}
}

// attendreTrame lit jusqu'à la prochaine trame binaire.
func (a *fauxAgent) attendreTrame() (uint32, string) {
	a.t.Helper()
	for {
		mt, b, err := a.lire()
		if err != nil {
			a.t.Fatalf("en attendant une trame : %v", err)
		}
		if mt == websocket.MessageBinary {
			canal, p, err := agentproto.DecoderTrame(b)
			if err != nil {
				a.t.Fatal(err)
			}
			return canal, string(p)
		}
	}
}

// lireEnFond lit en continu pour que les pings et les fermetures soient
// traités, et rend les messages texte reçus sur un canal.
func (a *fauxAgent) lireEnFond() <-chan agentproto.Message {
	sortie := make(chan agentproto.Message, 64)
	go func() {
		defer close(sortie)
		for {
			mt, b, err := a.c.Read(context.Background())
			if err != nil {
				return
			}
			if mt != websocket.MessageText {
				continue
			}
			var m agentproto.Message
			if json.Unmarshal(b, &m) == nil {
				select {
				case sortie <- m:
				default:
				}
			}
		}
	}()
	return sortie
}

func etatTest() agentproto.Etat {
	return agentproto.Etat{
		Ports: []agentproto.Port{
			{ID: "console1", Nom: "FTDI FT232R", Adaptateur: true, Repond: true, Vitesse: 9600, Serie: "FOC2741X0AB"},
			{ID: "console2", Nom: "Prolific PL2303", Adaptateur: true, Repond: false, Vitesse: 9600},
		},
		Reseau: agentproto.Reseau{
			Profil: "Clinique Nord", Adresses: []string{"192.0.2.3/24"}, Passerelle: "192.0.2.1",
			Voisin: &agentproto.Voisin{Nom: "SW-CLINIQUE", Port: "Gi1/0/12", Protocole: "CDP"},
		},
		Equipements: []agentproto.Equipement{{
			Serie: "FOC2741X0AB", Nom: "SW-CLINIQUE", Modele: "C9200L-24P", Version: "17.9.4",
			AdresseGestion: "192.0.2.2", Source: "console", Connexions: []string{"console:console1", "ssh:192.0.2.2"},
		}},
	}
}

// saluer envoie bonjour et attend bienvenue.
func (a *fauxAgent) saluer() agentproto.Bienvenue {
	a.t.Helper()
	a.envoyer(agentproto.TBonjour, agentproto.Bonjour{
		VersionProto: agentproto.VersionProto, VersionAgent: "0.1.0", NomHote: "relais-06", Etat: etatTest(),
	})
	var b agentproto.Bienvenue
	if err := a.attendre(agentproto.TBienvenue).Lire(&b); err != nil {
		a.t.Fatal(err)
	}
	return b
}

// echeance borne l'attente d'un événement par l'échéance du binaire de test
// (go test -timeout) plutôt que par une durée fixe, trop courte sous -race
// sur un runner chargé. Le dixième restant laisse un échec lisible et le
// temps aux nettoyages.
func echeance(t *testing.T) time.Duration {
	t.Helper()
	d, ok := t.Deadline()
	if !ok {
		return 10 * time.Minute
	}
	return time.Until(d) * 9 / 10
}

// sousPeu attend que cond devienne vraie, au plus jusqu'à l'échéance du test.
func sousPeu(t *testing.T, quoi string, cond func() bool) {
	t.Helper()
	limite := time.Now().Add(echeance(t))
	for !cond() {
		if time.Now().After(limite) {
			t.Fatalf("délai dépassé : %s", quoi)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestJetonInvalide(t *testing.T) {
	h := hubAgents(t)
	h.boitier(t, "Relais-06")
	for _, jeton := range []string{"", "jeton-inconnu"} {
		_, rep, err := h.composer(t, jeton)
		if err == nil || rep == nil || rep.StatusCode != http.StatusUnauthorized {
			t.Fatalf("jeton %q : err=%v rep=%v", jeton, err, rep)
		}
	}
}

func TestBoitierRevoque(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	h.d.DB.Exec(`UPDATE boitiers SET revoque_le = 5 WHERE id = ?`, id)
	_, rep, err := h.composer(t, jeton)
	if err == nil || rep == nil || rep.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err=%v rep=%v", err, rep)
	}
	// L'agent ne se déprovisionne que sur ce corps-là.
	if ct := rep.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type %q", ct)
	}
	if corps := lireCorps(rep); corps != `{"erreur":"revoque"}` {
		t.Errorf("corps %q", corps)
	}
}

// TestRefusNonRevoque : jeton inconnu ou source de tunnel usurpée, le
// 401 ne dit pas « revoque » : l'agent garde son état.
func TestRefusNonRevoque(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	_, rep, _ := h.composer(t, "jeton-inconnu")
	if rep == nil || rep.StatusCode != http.StatusUnauthorized || strings.Contains(lireCorps(rep), "revoque") {
		t.Fatalf("jeton inconnu : rep=%v", rep)
	}
	h.d.DB.Exec(`UPDATE boitiers SET ip_tunnel = '10.77.0.2' WHERE id = ?`, id)
	h.parLeTunnel(t, "10.77.0.3")
	_, rep, _ = h.composer(t, jeton)
	if rep == nil || rep.StatusCode != http.StatusUnauthorized || strings.Contains(lireCorps(rep), "revoque") {
		t.Fatalf("source usurpée : rep=%v", rep)
	}
}

func lireCorps(rep *http.Response) string {
	if rep.Body == nil {
		return ""
	}
	b, _ := io.ReadAll(rep.Body)
	return strings.TrimSpace(string(b))
}

func TestBonjourMetAJour(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	var appels atomic.Int32
	h.p.SurConnexion(func(b int64) {
		if b == id {
			appels.Add(1)
		}
	})
	a := h.connecter(t, jeton)
	if h.p.EnLigne(id) {
		t.Fatal("en ligne avant bonjour")
	}
	b := a.saluer()
	if b.BoitierID != id || b.Nom != "Relais-06" || b.Heure == 0 {
		t.Fatalf("bienvenue %+v", b)
	}
	sousPeu(t, "crochet SurConnexion", func() bool { return appels.Load() == 1 })
	if !h.p.EnLigne(id) {
		t.Fatal("hors ligne après bonjour")
	}

	var version, hote, reseauJSON string
	var vu sql.NullInt64
	h.d.DB.QueryRow(`SELECT version_agent, nom_hote, reseau_json, vu_le FROM boitiers WHERE id = ?`, id).Scan(&version, &hote, &reseauJSON, &vu)
	if version != "0.1.0" || hote != "relais-06" || !vu.Valid {
		t.Fatalf("boîtier version=%q hote=%q vu=%v", version, hote, vu)
	}
	var reseau agentproto.Reseau
	if err := json.Unmarshal([]byte(reseauJSON), &reseau); err != nil || reseau.Passerelle != "192.0.2.1" || reseau.Voisin == nil {
		t.Fatalf("reseau_json %s", reseauJSON)
	}

	var nom, serie string
	var adaptateur, repond, vitesse int
	h.d.DB.QueryRow(`SELECT nom, adaptateur, repond, vitesse, serie FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).
		Scan(&nom, &adaptateur, &repond, &vitesse, &serie)
	if nom != "FTDI FT232R" || adaptateur != 1 || repond != 1 || vitesse != 9600 || serie != "FOC2741X0AB" {
		t.Fatalf("console1 nom=%q adaptateur=%d repond=%d vitesse=%d serie=%q", nom, adaptateur, repond, vitesse, serie)
	}
	var ports int
	h.d.DB.QueryRow(`SELECT COUNT(*) FROM ports_console WHERE boitier_id = ?`, id).Scan(&ports)
	if ports != 2 {
		t.Fatalf("%d ports", ports)
	}

	var journal int
	h.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.connected' AND boitier_id = ?`, id).Scan(&journal)
	if journal != 1 {
		t.Fatalf("journal : %d", journal)
	}
}

func TestEtatPortAbsent(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	e := etatTest()
	e.Ports = e.Ports[1:] // console1 n'est plus signalé
	a.envoyer(agentproto.TEtat, e)
	sousPeu(t, "console1 absent", func() bool {
		var adaptateur, repond int
		h.d.DB.QueryRow(`SELECT adaptateur, repond FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).Scan(&adaptateur, &repond)
		return adaptateur == 0 && repond == 0
	})
}

// TestEtatEquipementsIgnores (refonte 0.7) : un agent 0.6.1 envoie encore
// ses équipements dans bonjour et etat ; le hub les ignore sans erreur :
// rien n'est écrit dans l'inventaire archivé, la session reste ouverte et
// le reste de l'état (ports, réseau) est enregistré.
func TestEtatEquipementsIgnores(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer() // bonjour porte un équipement
	e := etatTest()
	e.Ports = e.Ports[1:]
	e.Equipements = append(e.Equipements, agentproto.Equipement{Serie: "FOC0000Z999", Nom: "sw-autre", Connexions: []string{"console:console2"}})
	a.envoyer(agentproto.TEtat, e)
	sousPeu(t, "état reçu", func() bool {
		var adaptateur int
		h.d.DB.QueryRow(`SELECT adaptateur FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).Scan(&adaptateur)
		return adaptateur == 0
	})
	var n int
	if err := h.d.DB.QueryRow(`SELECT COUNT(*) FROM archive_equipements`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("équipements écrits : %d (%v)", n, err)
	}
	if !h.p.EnLigne(id) {
		t.Fatal("session fermée par un état d'agent 0.6.1")
	}
	// La session répond encore : un nouvel état passe.
	a.envoyer(agentproto.TEtat, etatTest())
	sousPeu(t, "second état reçu", func() bool {
		var adaptateur int
		h.d.DB.QueryRow(`SELECT adaptateur FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).Scan(&adaptateur)
		return adaptateur == 1
	})
}

// TestEtatHostname : le nom lu par un agent 0.7.0 (Port.Hostname) devient
// le nom lu de la console, à côté du nom de l'adaptateur ; un nom choisi
// reste ; un nom qui n'est pas un nom d'hôte propre est ignoré sans
// perdre le reste de l'état.
func TestEtatHostname(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	h.d.DB.Exec(`UPDATE ports_console SET nom_choisi = 'Cœur' WHERE boitier_id = ? AND port_id = 'console2'`, id)
	e := etatTest()
	e.Ports[0].Hostname = "sw-acces-01"
	e.Ports[1].Hostname = "sw-etage-02"
	a.envoyer(agentproto.TEtat, e)
	lu := func(port string) (nom, lu, choisi string) {
		h.d.DB.QueryRow(`SELECT nom, IFNULL(nom_lu, ''), IFNULL(nom_choisi, '') FROM ports_console WHERE boitier_id = ? AND port_id = ?`, id, port).
			Scan(&nom, &lu, &choisi)
		return
	}
	sousPeu(t, "nom lu", func() bool { _, l, _ := lu("console2"); return l == "sw-etage-02" })
	if nom, l, c := lu("console1"); nom != "FTDI FT232R" || l != "sw-acces-01" || c != "" {
		t.Fatalf("console1 : %q %q %q", nom, l, c)
	}
	if _, l, c := lu("console2"); l != "sw-etage-02" || c != "Cœur" {
		t.Fatalf("console2 : %q %q", l, c)
	}
	e.Ports[0].Hostname = "<img src=x>"
	e.Ports[1].Vitesse = 115200
	a.envoyer(agentproto.TEtat, e)
	sousPeu(t, "vitesse", func() bool {
		var v int
		h.d.DB.QueryRow(`SELECT vitesse FROM ports_console WHERE boitier_id = ? AND port_id = 'console2'`, id).Scan(&v)
		return v == 115200
	})
	if _, l, _ := lu("console1"); l != "sw-acces-01" {
		t.Fatalf("nom hostile écrit : %q", l)
	}
}

// TestEtatSansHostnameGardeLeNom : un agent 0.6.1 n'envoie pas de nom ;
// le nom lu (sur la console, ou par un agent 0.7.0 auparavant) reste.
func TestEtatSansHostnameGardeLeNom(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	h.d.DB.Exec(`UPDATE ports_console SET nom_lu = 'sw-acces-01', nom_lu_le = 5 WHERE boitier_id = ? AND port_id = 'console1'`, id)
	e := etatTest()
	e.Ports[0].Repond = false
	a.envoyer(agentproto.TEtat, e)
	sousPeu(t, "état", func() bool {
		var r int
		h.d.DB.QueryRow(`SELECT repond FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).Scan(&r)
		return r == 0
	})
	var lu string
	var le int64
	h.d.DB.QueryRow(`SELECT IFNULL(nom_lu, ''), IFNULL(nom_lu_le, 0) FROM ports_console WHERE boitier_id = ? AND port_id = 'console1'`, id).Scan(&lu, &le)
	if lu != "sw-acces-01" || le != 5 {
		t.Fatalf("nom lu %q le %d", lu, le)
	}
}

func TestSansBonjour(t *testing.T) {
	h := hubAgents(t, func(p *Passerelle) { p.delaiBonjour = 50 * time.Millisecond })
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	debut := time.Now()
	_, _, err := a.lire()
	if err == nil {
		t.Fatal("la connexion devait être fermée")
	}
	if time.Since(debut) > 2*time.Second {
		t.Fatalf("fermée après %v", time.Since(debut))
	}
	if h.p.EnLigne(id) {
		t.Fatal("en ligne sans bonjour")
	}
}

func TestPremierMessageAutreQueBonjour(t *testing.T) {
	h := hubAgents(t)
	_, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.envoyer(agentproto.TEtat, etatTest())
	if _, _, err := a.lire(); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("err = %v", err)
	}
}

func TestVersionProtoInconnue(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.envoyer(agentproto.TBonjour, agentproto.Bonjour{VersionProto: 99})
	if _, _, err := a.lire(); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("err = %v", err)
	}
	if h.p.EnLigne(id) {
		t.Fatal("en ligne")
	}
}

func TestMessageTropGros(t *testing.T) {
	h := hubAgents(t)
	_, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	enorme := strings.Repeat("x", tailleMaxMessage+1)
	a.c.Write(context.Background(), websocket.MessageText, []byte(enorme))
	for {
		_, _, err := a.lire()
		if err != nil {
			if websocket.CloseStatus(err) != websocket.StatusMessageTooBig {
				t.Fatalf("err = %v", err)
			}
			return
		}
	}
}

func TestInactiviteFerme(t *testing.T) {
	h := hubAgents(t, func(p *Passerelle) { p.delaiInactivite = 100 * time.Millisecond })
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	a.lireEnFond()
	sousPeu(t, "fermeture après inactivité", func() bool { return !h.p.EnLigne(id) })
}

func TestConnexionRemplacee(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	premier := h.connecter(t, jeton)
	premier.saluer()
	fin := make(chan error, 1)
	go func() {
		for {
			if _, _, err := premier.c.Read(context.Background()); err != nil {
				fin <- err
				return
			}
		}
	}()

	second := h.connecter(t, jeton)
	second.saluer()
	select {
	case <-fin:
	case <-time.After(echeance(t)):
		t.Fatal("la première connexion est restée ouverte")
	}
	if !h.p.EnLigne(id) {
		t.Fatal("le boîtier doit rester en ligne par la seconde connexion")
	}
	if err := h.p.Envoyer(id, agentproto.Message{Type: agentproto.TReglages, Data: json.RawMessage(`{"version":3}`)}); err != nil {
		t.Fatal(err)
	}
	second.attendre(agentproto.TReglages)
	var deconnexions int
	h.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.disconnected'`).Scan(&deconnexions)
	if deconnexions != 0 {
		t.Fatalf("%d « Boîtier déconnecté » pour une connexion remplacée", deconnexions)
	}
}

func TestOuvrirFlux(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()

	type resultat struct {
		f   agentproto.Flux
		err error
	}
	ouvert := make(chan resultat, 1)
	go func() {
		f, err := h.p.OuvrirFlux(context.Background(), id, agentproto.OuvrirFlux{Canal: 999, Type: "console", Port: "console1", Cols: 120, Lignes: 32})
		ouvert <- resultat{f, err}
	}()
	var o agentproto.OuvrirFlux
	if err := a.attendre(agentproto.TFluxOuvrir).Lire(&o); err != nil {
		t.Fatal(err)
	}
	if o.Canal == 0 || o.Canal == 999 || o.Port != "console1" || o.Type != "console" || o.Cols != 120 || o.Lignes != 32 {
		t.Fatalf("flux.ouvrir %+v", o)
	}
	a.envoyer(agentproto.TFluxOuvert, agentproto.FluxCanal{Canal: o.Canal})
	r := <-ouvert
	if r.err != nil {
		t.Fatal(r.err)
	}
	f := r.f

	if _, err := f.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if canal, p := a.attendreTrame(); canal != o.Canal || p != "x" {
		t.Fatalf("trame canal=%d charge=%q", canal, p)
	}
	a.envoyerTrame(o.Canal+1, "autre canal")
	a.envoyerTrame(o.Canal, "SW#")
	b := make([]byte, 16)
	n, err := f.Read(b)
	if err != nil || string(b[:n]) != "SW#" {
		t.Fatalf("Read = %q, %v", b[:n], err)
	}

	if err := f.Taille(132, 40); err != nil {
		t.Fatal(err)
	}
	var taille agentproto.FluxTaille
	a.attendre(agentproto.TFluxTaille).Lire(&taille)
	if taille != (agentproto.FluxTaille{Canal: o.Canal, Cols: 132, Lignes: 40}) {
		t.Fatalf("flux.taille %+v", taille)
	}
	if err := f.Break(); err != nil {
		t.Fatal(err)
	}
	var brk agentproto.FluxCanal
	a.attendre(agentproto.TFluxBreak).Lire(&brk)
	if brk.Canal != o.Canal {
		t.Fatalf("flux.break %+v", brk)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var fermer agentproto.FluxCanal
	a.attendre(agentproto.TFluxFermer).Lire(&fermer)
	if fermer.Canal != o.Canal {
		t.Fatalf("flux.fermer %+v", fermer)
	}
	if _, err := f.Read(b); err != io.EOF {
		t.Fatalf("Read après Close : %v", err)
	}
	if _, err := f.Write([]byte("y")); err == nil {
		t.Fatal("Write après Close doit échouer")
	}
}

func TestFluxFermeParLeBoitier(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	f, o := ouvrirFluxTest(t, h, a, id)
	a.envoyerTrame(o.Canal, "dernier")
	a.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: o.Canal, Raison: "adaptateur retiré"})
	tout, err := io.ReadAll(f)
	if err != nil || string(tout) != "dernier" {
		t.Fatalf("ReadAll = %q, %v", tout, err)
	}
	if r, ok := f.(interface{ Raison() string }); !ok || r.Raison() != "adaptateur retiré" {
		t.Fatal("raison de fermeture perdue")
	}
}

// ouvrirFluxTest ouvre un flux console1 sur le boîtier et l'accepte côté agent.
func ouvrirFluxTest(t *testing.T, h *hubTest, a *fauxAgent, id int64) (agentproto.Flux, agentproto.OuvrirFlux) {
	t.Helper()
	type resultat struct {
		f   agentproto.Flux
		err error
	}
	ouvert := make(chan resultat, 1)
	go func() {
		f, err := h.p.OuvrirFlux(context.Background(), id, agentproto.OuvrirFlux{Type: "console", Port: "console1", Cols: 80, Lignes: 24})
		ouvert <- resultat{f, err}
	}()
	var o agentproto.OuvrirFlux
	a.attendre(agentproto.TFluxOuvrir).Lire(&o)
	a.envoyer(agentproto.TFluxOuvert, agentproto.FluxCanal{Canal: o.Canal})
	r := <-ouvert
	if r.err != nil {
		t.Fatal(r.err)
	}
	return r.f, o
}

func TestOuvrirFluxRefuse(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	erreur := make(chan error, 1)
	go func() {
		_, err := h.p.OuvrirFlux(context.Background(), id, agentproto.OuvrirFlux{Type: "console", Port: "console9"})
		erreur <- err
	}()
	var o agentproto.OuvrirFlux
	a.attendre(agentproto.TFluxOuvrir).Lire(&o)
	a.envoyer(agentproto.TFluxFerme, agentproto.FluxFerme{Canal: o.Canal, Raison: "port inconnu"})
	err := <-erreur
	if err == nil || !strings.Contains(err.Error(), "port inconnu") {
		t.Fatalf("err = %v", err)
	}
}

func TestOuvrirFluxAnnule(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	ctx, annuler := context.WithCancel(context.Background())
	erreur := make(chan error, 1)
	go func() {
		_, err := h.p.OuvrirFlux(ctx, id, agentproto.OuvrirFlux{Type: "console", Port: "console1"})
		erreur <- err
	}()
	var o agentproto.OuvrirFlux
	a.attendre(agentproto.TFluxOuvrir).Lire(&o)
	annuler()
	if err := <-erreur; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	var fermer agentproto.FluxCanal
	a.attendre(agentproto.TFluxFermer).Lire(&fermer)
	if fermer.Canal != o.Canal {
		t.Fatalf("flux.fermer %+v", fermer)
	}
}

func TestOuvrirFluxHorsLigne(t *testing.T) {
	h := hubAgents(t)
	id, _ := h.boitier(t, "Relais-06")
	if _, err := h.p.OuvrirFlux(context.Background(), id, agentproto.OuvrirFlux{Type: "console", Port: "console1"}); err == nil {
		t.Fatal("erreur attendue")
	}
	if err := h.p.Envoyer(id, agentproto.Message{Type: agentproto.TReglages}); err == nil {
		t.Fatal("erreur attendue")
	}
}

func TestDeconnexionFermeFlux(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	f1, _ := ouvrirFluxTest(t, h, a, id)
	f2, _ := ouvrirFluxTest(t, h, a, id)

	a.c.CloseNow()
	for i, f := range []agentproto.Flux{f1, f2} {
		fini := make(chan error, 1)
		go func() {
			_, err := f.Read(make([]byte, 8))
			fini <- err
		}()
		select {
		case err := <-fini:
			if err != io.EOF {
				t.Fatalf("flux %d : %v", i+1, err)
			}
		case <-time.After(echeance(t)):
			t.Fatalf("flux %d : Read bloqué après déconnexion", i+1)
		}
	}
	sousPeu(t, "hors ligne", func() bool { return !h.p.EnLigne(id) })
	sousPeu(t, "journal de déconnexion", func() bool {
		var n int
		h.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.disconnected' AND boitier_id = ?`, id).Scan(&n)
		return n == 1
	})
}

func TestDebordement(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	f, o := ouvrirFluxTest(t, h, a, id)
	for range fileFluxMax + 10 {
		a.envoyerTrame(o.Canal, "z")
	}
	var fermer agentproto.FluxCanal
	a.attendre(agentproto.TFluxFermer).Lire(&fermer)
	if fermer.Canal != o.Canal {
		t.Fatalf("flux.fermer %+v", fermer)
	}
	tout, err := io.ReadAll(f)
	if err != nil || len(tout) > fileFluxMax {
		t.Fatalf("lu %d octets, %v", len(tout), err)
	}
	if r := f.(interface{ Raison() string }).Raison(); r != "débordement" {
		t.Fatalf("raison %q", r)
	}
	if !h.p.EnLigne(id) {
		t.Fatal("le débordement d'un flux ne coupe pas le boîtier")
	}
}

func TestDiffuser(t *testing.T) {
	h := hubAgents(t)
	_, j1 := h.boitier(t, "Relais-06")
	_, j2 := h.boitier(t, "Relais-07")
	_, _ = h.boitier(t, "Relais-08") // jamais connecté
	a1, a2 := h.connecter(t, j1), h.connecter(t, j2)
	a1.saluer()
	a2.saluer()
	m, _ := agentproto.Nouveau(agentproto.TReglages, agentproto.Reglages{Version: 4})
	if n := h.p.Diffuser(m); n != 2 {
		t.Fatalf("Diffuser = %d", n)
	}
	var wg sync.WaitGroup
	for _, a := range []*fauxAgent{a1, a2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var r agentproto.Reglages
			a.attendre(agentproto.TReglages).Lire(&r)
			if r.Version != 4 {
				t.Errorf("version %d", r.Version)
			}
		}()
	}
	wg.Wait()
}

func TestReglagesOK(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: 7})
	sousPeu(t, "reglages_version", func() bool {
		var v int64
		h.d.DB.QueryRow(`SELECT reglages_version FROM boitiers WHERE id = ?`, id).Scan(&v)
		return v == 7
	})
}

func TestVuLeLimite(t *testing.T) {
	var heure atomic.Int64
	heure.Store(1_000_000)
	h := hubAgents(t, func(p *Passerelle) {
		p.maintenant = func() time.Time { return time.Unix(heure.Load(), 0) }
	})
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	vu := func() int64 {
		var v int64
		h.d.DB.QueryRow(`SELECT vu_le FROM boitiers WHERE id = ?`, id).Scan(&v)
		return v
	}
	if vu() != 1_000_000 {
		t.Fatalf("vu_le = %d", vu())
	}
	heure.Store(1_000_005)
	a.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: "test", Message: "rien"})
	a.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: 1})
	sousPeu(t, "reglages.ok traité", func() bool {
		var v int64
		h.d.DB.QueryRow(`SELECT reglages_version FROM boitiers WHERE id = ?`, id).Scan(&v)
		return v == 1
	})
	if vu() != 1_000_000 {
		t.Fatalf("vu_le mis à jour avant 10 s : %d", vu())
	}
	heure.Store(1_000_011)
	a.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: 2})
	sousPeu(t, "vu_le après 10 s", func() bool { return vu() == 1_000_011 })
}

func TestCrochetPeutOuvrirUnFlux(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	ouvert := make(chan error, 1)
	h.p.SurConnexion(func(b int64) {
		f, err := h.p.OuvrirFlux(context.Background(), b, agentproto.OuvrirFlux{Type: "console", Port: "console1"})
		if err == nil {
			f.Close()
		}
		ouvert <- err
	})
	a := h.connecter(t, jeton)
	a.saluer()
	var o agentproto.OuvrirFlux
	a.attendre(agentproto.TFluxOuvrir).Lire(&o)
	a.envoyer(agentproto.TFluxOuvert, agentproto.FluxCanal{Canal: o.Canal})
	select {
	case err := <-ouvert:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(echeance(t)):
		t.Fatalf("crochet bloqué (boîtier %d)", id)
	}
}

func TestSurMessage(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	type recu struct {
		id int64
		m  agentproto.Message
	}
	recus := make(chan recu, 4)
	h.p.SurMessage(agentproto.TTunnelOK, func(b int64, m agentproto.Message) { recus <- recu{b, m} })
	h.p.SurMessage(agentproto.TReglagesOK, func(b int64, m agentproto.Message) { recus <- recu{b, m} })
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: 2}) // traité par la passerelle
	a.envoyer(agentproto.TTunnelOK, agentproto.TunnelOK{Version: 3, IP: "10.77.0.4"})
	select {
	case r := <-recus:
		var ok agentproto.TunnelOK
		if r.id != id || r.m.Type != agentproto.TTunnelOK || r.m.Lire(&ok) != nil || ok.IP != "10.77.0.4" {
			t.Fatalf("reçu %+v", r)
		}
	case <-time.After(echeance(t)):
		t.Fatal("crochet non appelé")
	}
	select {
	case r := <-recus:
		t.Fatalf("crochet appelé pour un type traité : %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSurMessageNeBloquePasLaLecture(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	bloque := make(chan struct{})
	defer close(bloque)
	h.p.SurMessage(agentproto.TTechnicien, func(int64, agentproto.Message) { <-bloque })
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TTechnicien, agentproto.ModeTechnicien{Identifiant: "jdupont", Action: "entree"})
	a.envoyer(agentproto.TReglagesOK, agentproto.ReglagesOK{Version: 4})
	sousPeu(t, "reglages.ok traité malgré un crochet bloqué", func() bool {
		var v int64
		h.d.DB.QueryRow(`SELECT reglages_version FROM boitiers WHERE id = ?`, id).Scan(&v)
		return v == 4
	})
}

func TestFermer(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	a := h.connecter(t, jeton)
	a.saluer()
	if ip := h.p.Adresse(id); !ip.IsLoopback() {
		t.Fatalf("adresse %v, boucle locale attendue", ip)
	}
	h.p.Fermer(id, "boîtier révoqué")
	if h.p.EnLigne(id) {
		t.Fatal("encore en ligne après Fermer")
	}
	if ip := h.p.Adresse(id); ip.IsValid() {
		t.Fatalf("adresse %v après Fermer", ip)
	}
	for {
		if _, _, err := a.lire(); err != nil {
			if websocket.CloseStatus(err) == -1 {
				t.Fatalf("connexion coupée sans fermeture propre : %v", err)
			}
			break
		}
	}
	sousPeu(t, "« Boîtier déconnecté » au journal", func() bool {
		var n int
		h.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.disconnected' AND boitier_id = ?`, id).Scan(&n)
		return n == 1
	})
	h.p.Fermer(id, "deux fois") // sans effet
}

func TestEvenementsConnexion(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	recus := make(chan evenements.Evenement, 16)
	h.d.Evenements.Abonner(func(e evenements.Evenement) { recus <- e })
	attendre := func(ty evenements.Type) evenements.Evenement {
		t.Helper()
		select {
		case e := <-recus:
			if e.Type != ty || e.BoitierID == nil || *e.BoitierID != id {
				t.Fatalf("reçu %+v, attendu %s", e, ty)
			}
			return e
		case <-time.After(echeance(t)):
			t.Fatalf("%s non publié", ty)
		}
		return evenements.Evenement{}
	}
	premier := h.connecter(t, jeton)
	premier.saluer()
	if e := attendre(evenements.BoitierEnLigne); e.Detail["nom"] != "Relais-06" {
		t.Errorf("détail %v", e.Detail)
	}
	// Connexion remplacée : en ligne de nouveau, jamais hors ligne.
	second := h.connecter(t, jeton)
	second.saluer()
	attendre(evenements.BoitierEnLigne)
	second.c.Close(websocket.StatusNormalClosure, "")
	attendre(evenements.BoitierHorsLigne)
	select {
	case e := <-recus:
		t.Fatalf("événement en trop : %+v", e)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestJournalTraduit : les actions écrites au journal par la passerelle
// sont des clés connues dans toutes les langues.
func TestJournalTraduit(t *testing.T) {
	for _, cle := range []string{"gateway.audit.paired", "gateway.audit.connected", "gateway.audit.disconnected"} {
		for _, langue := range i18n.Langues {
			if i18n.T(langue, cle) == cle {
				t.Errorf("%s : %q sans traduction", langue, cle)
			}
		}
	}
}

// parLeTunnel sert /agent/v1 comme le ferait le tunnel : requête marquée
// ViaTunnel, venue de l'adresse source donnée.
func (h *hubTest) parLeTunnel(t *testing.T, source string) {
	t.Helper()
	agents := h.p.HandlerAgents()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(tunnel.AvecViaTunnel(r.Context()))
		r.RemoteAddr = source + ":40000"
		agents.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h.srv = srv
}

// TestSourceTunnelUsurpee : par le tunnel, le jeton d'un boîtier n'est
// accepté que depuis son adresse de tunnel (ou sa cible) ; le refus est
// journalisé, pas une simple requête sans jeton.
func TestSourceTunnelUsurpee(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	h.d.DB.Exec(`UPDATE boitiers SET ip_tunnel = '10.77.0.2', ip_tunnel_cible = '10.88.0.2' WHERE id = ?`, id)
	refuses := func() int {
		var n int
		h.d.DB.QueryRow(`SELECT COUNT(*) FROM journal WHERE action = 'gateway.audit.tunnel_source_refused' AND boitier_id = ?`, id).Scan(&n)
		return n
	}

	h.parLeTunnel(t, "10.77.0.3")
	_, rep, err := h.composer(t, jeton)
	if err == nil || rep == nil || rep.StatusCode != http.StatusUnauthorized {
		t.Fatalf("source usurpée : err=%v rep=%v", err, rep)
	}
	if refuses() != 1 {
		t.Fatalf("refus journalisé %d fois", refuses())
	}
	// Sans jeton (sonde de l'agent en secours) : 401 sans journal.
	if _, rep, _ := h.composer(t, ""); rep == nil || rep.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sans jeton : rep=%v", rep)
	}
	if refuses() != 1 {
		t.Fatal("une requête sans jeton est journalisée")
	}

	for _, ip := range []string{"10.77.0.2", "10.88.0.2"} {
		h.parLeTunnel(t, ip)
		a := h.connecter(t, jeton)
		a.saluer()
		sousPeu(t, "adresse "+ip, func() bool { return h.p.Adresse(id).String() == ip })
		if !h.p.ViaTunnel(id) {
			t.Errorf("%s : connexion par le tunnel non reconnue", ip)
		}
		a.c.Close(websocket.StatusNormalClosure, "")
	}
}

// TestHorsTunnelSansControleDeSource : par l'URL publique, l'adresse
// source n'est pas contrôlée (J1).
func TestHorsTunnelSansControleDeSource(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	h.d.DB.Exec(`UPDATE boitiers SET ip_tunnel = '10.77.0.2' WHERE id = ?`, id)
	a := h.connecter(t, jeton)
	a.saluer()
	sousPeu(t, "en ligne", func() bool { return h.p.EnLigne(id) })
	if h.p.ViaTunnel(id) {
		t.Error("connexion de secours tenue pour une connexion par le tunnel")
	}
}

// TestRouteDepotSessions : le dépôt des sessions locales est monté sur le
// port des agents (bouchon : 501 jusqu'à la tâche 9).
func TestRouteDepotSessions(t *testing.T) {
	h := hubAgents(t)
	rep, err := http.Post(h.srv.URL+"/agent/v1/sessions", "multipart/form-data", nil)
	if err != nil {
		t.Fatal(err)
	}
	rep.Body.Close()
	if rep.StatusCode == http.StatusNotFound || rep.StatusCode == http.StatusMethodNotAllowed {
		t.Fatalf("route absente : %d", rep.StatusCode)
	}
}

// TestRouteDepotCaptures : le dépôt des captures est monté sur le port des
// agents (bouchon : 501 jusqu'à la tâche 5 du jalon 4).
func TestRouteDepotCaptures(t *testing.T) {
	h := hubAgents(t)
	rep, err := http.Post(h.srv.URL+"/agent/v1/captures?outil=o-1", "application/octet-stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	rep.Body.Close()
	if rep.StatusCode == http.StatusNotFound || rep.StatusCode == http.StatusMethodNotAllowed {
		t.Fatalf("route absente : %d", rep.StatusCode)
	}
}

// TestErreurAuxCrochets : erreur, toujours journalisée par la passerelle,
// va aussi aux crochets SurMessage (isolement réseau des scripts signalé
// par le boîtier, red team J5).
func TestErreurAuxCrochets(t *testing.T) {
	h := hubAgents(t)
	id, jeton := h.boitier(t, "Relais-06")
	recus := make(chan agentproto.Erreur, 1)
	h.p.SurMessage(agentproto.TErreur, func(b int64, m agentproto.Message) {
		var e agentproto.Erreur
		if b == id && m.Lire(&e) == nil {
			recus <- e
		}
	})
	a := h.connecter(t, jeton)
	a.saluer()
	a.envoyer(agentproto.TErreur, agentproto.Erreur{Ref: agentproto.RefScriptsReseau, Message: "RestrictNetworkInterfaces sans effet"})
	select {
	case e := <-recus:
		if e.Ref != agentproto.RefScriptsReseau {
			t.Fatalf("reçu %+v", e)
		}
	case <-time.After(echeance(t)):
		t.Fatal("crochet non appelé")
	}
}
