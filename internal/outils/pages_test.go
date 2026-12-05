package outils

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// TestPageOutils : la page propose les interfaces remontées, les profils
// de scan et les durées ; le shell n'y figure pas.
func TestPageOutils(t *testing.T) {
	b := nouveauBanc(t)
	w := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	// Un outil à la fois (TestOngletOutils) : les cinq pages réunies.
	corps := w.Body.String()
	for _, o := range []string{"traceroute", "dns", "scan", "capture"} {
		corps += servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools?t="+o, nil)).Body.String()
	}
	for _, m := range []string{"Clinique Nord", `action="/devices/1/tools/ping"`, `action="/devices/1/tools/capture"`,
		`<option value="eth0">`, `<option value="eth1">`, `value="ports-courants"`, `value="900"`, "data-elevation", `href="/devices/1"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	b.fa.Deconnecter(1)
	w = servir(b.hub(lea), apptest.EnLangue(httptest.NewRequest("GET", "/devices/1/tools", nil), "en"))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `action="/devices/1/tools/ping"`) {
		t.Fatalf("hors ligne : %d", w.Code)
	}
}

// TestCiblesProposees : passerelle, voisins CDP/LLDP, réseaux du boîtier,
// hôtes du dernier scan et cibles récentes de l'utilisateur.
func TestCiblesProposees(t *testing.T) {
	b := nouveauBanc(t)
	scan := b.lancer(lea, 1, "scan", url.Values{"profil": {"decouverte"}, "cible": {"192.0.2.0/24"}})
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: scan, Resultat: &agentproto.ResultatOutil{Type: "scan", Debut: 1, Fin: 2,
		Hotes: []agentproto.HoteScan{{IP: "192.0.2.50", Nom: "imprimante"}}}})
	b.lancer(lea, 1, "ping", url.Values{"saisie": {"198.51.100.7"}, "nombre": {"4"}})
	// Une cible de Marc n'est pas proposée à Léa.
	if _, err := b.d.DB.Exec(`INSERT INTO outils_executions (id, boitier_id, type, params, lance_par, lance_le, fini_le) VALUES ('o-marc', 1, 'ping', '{"cible":"203.0.113.9","nombre":"4"}', 2, 5, 6)`); err != nil {
		t.Fatal(err)
	}
	corps := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools", nil)).Body.String() +
		servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools?t=scan", nil)).Body.String()
	for _, m := range []string{`value="192.0.2.1"`, `value="192.0.2.2"`, "sw-coeur", `value="192.0.2.0/24"`, `value="192.0.2.50"`, "imprimante", `value="198.51.100.7"`} {
		if !strings.Contains(corps, m) {
			t.Errorf("manque %q", m)
		}
	}
	if strings.Contains(corps, `value="203.0.113.9"`) {
		t.Error("cible d'un autre utilisateur proposée")
	}
}

// TestServeursDNSProposes : le formulaire DNS ne propose que les serveurs
// remontés par le boîtier (IPv4, hors boucle locale), pas la passerelle
// ni les voisins, qu'il refuserait.
func TestServeursDNSProposes(t *testing.T) {
	b := nouveauBanc(t)
	corps := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools?t=dns", nil)).Body.String()
	_, dns, _ := strings.Cut(corps, `action="/devices/1/tools/dns"`)
	dns, _, _ = strings.Cut(dns, "</form>")
	if !strings.Contains(dns, `<option value="192.0.2.53">`) {
		t.Errorf("DNS du boîtier absent :\n%s", dns)
	}
	for _, m := range []string{`value="192.0.2.1"`, `value="192.0.2.2"`, `value="127.0.0.53"`, `value="2001:db8::53"`} {
		if strings.Contains(dns, m) {
			t.Errorf("formulaire DNS avec %s", m)
		}
	}
}

// TestScanGarde : le résultat d'un scan est gardé scellé et affiché en
// table ; l'historique du boîtier le liste.
func TestScanGarde(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "scan", url.Values{"profil": {"ssh-telnet"}, "cible": {"192.0.2.0/24"}})
	b.recevoir(1, agentproto.TOutilFin, agentproto.OutilFin{ID: id, Resultat: &agentproto.ResultatOutil{Type: "scan", Debut: 1796227200, Fin: 1796227260,
		Hotes: []agentproto.HoteScan{{IP: "192.0.2.2", MAC: "00:11:22:33:44:55", Fabricant: "Cisco", Nom: "sw1", Ports: []int{22, 443}, Banniere: "SSH-2.0-Cisco-1.25"}}}})
	var resultat []byte
	b.d.DB.QueryRow(`SELECT resultat FROM outils_executions WHERE id = ?`, id).Scan(&resultat)
	if len(resultat) == 0 || strings.Contains(string(resultat), "00:11:22:33:44:55") {
		t.Fatal("scan absent ou en clair")
	}
	corps := servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools/runs/"+id, nil)).Body.String()
	for _, m := range []string{"<table", "00:11:22:33:44:55", "Cisco", "sw1", "22, 443", "SSH-2.0-Cisco-1.25"} {
		if !strings.Contains(corps, m) {
			t.Errorf("résultat : manque %q", m)
		}
	}
	corps = servir(b.hub(lea), httptest.NewRequest("GET", "/devices/1/tools", nil)).Body.String()
	if !strings.Contains(corps, `href="/devices/1/tools/runs/`+id+`"`) || !strings.Contains(corps, "192.0.2.0/24") {
		t.Error("historique sans le scan")
	}
}

// TestOutilsAutreSite : ni page, ni lancement, ni résultat, ni flux, ni
// arrêt, ni capture d'un boîtier invisible ; une exécution d'un autre
// boîtier ne se lit pas par l'URL de celui-ci.
func TestOutilsAutreSite(t *testing.T) {
	b := nouveauBanc(t)
	id := b.lancer(lea, 1, "ping", url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}})
	for _, u := range []string{"/devices/1/tools", "/devices/99/tools", "/devices/x/tools", "/devices/1/tools/runs/" + id,
		"/devices/1/tools/runs/" + id + "/events", "/devices/1/tools/runs/" + id + "/capture"} {
		if w := servir(b.hub(marc), httptest.NewRequest("GET", u, nil)); w.Code != http.StatusNotFound {
			t.Errorf("GET %s : %d", u, w.Code)
		}
	}
	for _, u := range []string{"/devices/1/tools/ping", "/devices/1/tools/runs/" + id + "/stop"} {
		if w := poster(b.hub(marc), u, url.Values{"cible": {"192.0.2.1"}, "nombre": {"4"}}); w.Code != http.StatusNotFound {
			t.Errorf("POST %s : %d", u, w.Code)
		}
	}
	if w := servir(b.hub(bruno), httptest.NewRequest("GET", "/devices/2/tools/runs/"+id, nil)); w.Code != http.StatusNotFound {
		t.Errorf("exécution par un autre boîtier : %d", w.Code)
	}
	if l := b.lancements(); len(l) != 1 {
		t.Fatalf("lancements %+v", l)
	}
}
