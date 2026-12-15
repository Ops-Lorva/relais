package mcp

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/app/apptest"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/store"
)

// Keys of the test bench's accounts: Léa (group "IA terrain", site 1
// only), Marc (shipped Technicien group, without the keys right), Ada
// (admin), Noé (group "IA doc": keys, documentation and files, site 1
// only).
const (
	cleLea  = "rls_cle-de-lea"
	cleMarc = "rls_cle-de-marc"
	cleAda  = "rls_cle-de-ada"
	cleNoe  = "rls_cle-de-noe"
)

// Sealed values of SW-01's credential: never in a response.
const (
	secretUtilisateur = "admin-secret-42"
	secretMdp         = "MotDePasse!9"
)

// banc returns a hub with the MCP server behind the site middleware, and
// its documentation: Clinique Nord (1) and Cabinet Est (2).
func banc(t *testing.T) (*app.Deps, http.Handler, [][]byte) {
	t.Helper()
	d := apptest.Deps(t)
	var scelles [][]byte
	for _, v := range []string{secretUtilisateur, secretMdp} {
		b, err := d.Cles.Sceller([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		scelles = append(scelles, b)
	}
	for _, q := range []string{
		`INSERT INTO sites (id, nom, adresse, contact, notes) VALUES (1, 'Clinique Nord', '1 rue du Port', 'Accueil', 'Baie au sous-sol'), (2, 'Cabinet Est', '', '', '')`,
		`INSERT INTO groupes_droits (id, nom, cree_le) VALUES (50, 'IA terrain', 1), (51, 'IA doc', 1)`,
		`INSERT INTO groupe_droits (groupe_id, droit, accorde_le) VALUES (50, 'api.cles', 1), (50, 'identifiants.voir', 1),
			(51, 'api.cles', 1), (51, 'site.documenter', 1), (51, 'fichiers.site', 1)`,
		`INSERT INTO utilisateurs (id, email, nom, role, groupe_droits_id, tous_sites, mdp_hash, cree_le) VALUES
			(1, 'ada@exemple.fr', 'Ada', 'admin', 1, 1, '!', 1),
			(2, 'lea@exemple.fr', 'Léa', 'technicien', 50, 0, '!', 1),
			(3, 'marc@exemple.fr', 'Marc', 'technicien', 2, 1, '!', 1),
			(4, 'noe@exemple.fr', 'Noé', 'technicien', 51, 0, '!', 1)`,
		`INSERT INTO utilisateur_sites (utilisateur_id, site_id) VALUES (2, 1), (4, 1)`,
		`INSERT INTO boitiers (id, nom, site_id) VALUES (1, 'Relais-01', 1), (2, 'Relais-02', 2), (3, 'Relais-03', 1)`,
		`INSERT INTO site_reseaux (id, site_id, nom, vlan, sous_reseau, passerelle, dhcp_debut, dhcp_fin, cree_le, modifie_le) VALUES
			(10, 1, 'LAN', 10, '192.168.10.0/24', '192.168.10.1', '192.168.10.100', '192.168.10.200', 1, 1),
			(11, 1, 'Caméras', 20, '10.20.0.0/24', '10.20.0.1', '', '', 1, 1),
			(12, 2, 'LAN Est', NULL, '192.168.50.0/24', '', '', '', 1, 1)`,
		`INSERT INTO site_reservations (reseau_id, adresse, libelle, cree_le) VALUES (10, '192.168.10.50', 'Imprimante accueil', 1)`,
		`INSERT INTO identifiants (id, nom, portee, site_id, utilisateur, mdp, cree_le, modifie_le) VALUES (7, 'Admin switchs', 'site', 1, ?, ?, 1, 1)`,
		`INSERT INTO site_baies (id, site_id, nom, hauteur, emplacement, cree_le, modifie_le) VALUES (30, 1, 'Baie A', 42, 'Sous-sol', 1, 1), (31, 2, 'Baie Est', 12, '', 1, 1)`,
		`INSERT INTO site_equipements (id, site_id, nom, type, marque, modele, numero_serie, adresse, mac, ports, identifiant_id, note, baie_id, position_u, hauteur_u, cree_le, modifie_le) VALUES
			(20, 1, 'FW-01', 'pare-feu', 'Acme', 'F100', '', '192.168.10.1', '', 4, NULL, '', 30, 20, 1, 1, 1),
			(21, 1, 'SW-01', 'switch', 'Acme', 'S24', 'SN-0042', '192.168.10.2', 'aa:bb:cc:00:00:02', 24, 7, 'Cœur de réseau', 30, 10, 1, 1, 1),
			(22, 1, 'CAM-01', 'camera', '', '', '', '10.20.0.10', '', 1, NULL, '', NULL, NULL, 1, 1, 1),
			(23, 2, 'SW-EST', 'switch', '', '', '', '192.168.50.2', '', 8, NULL, '', NULL, NULL, 1, 1, 1)`,
		`INSERT INTO site_ports (equipement_id, numero, face, libelle, reseau_id, vers_equipement_id, vers_port, vers_face, vers_texte, connecteur, mode, reseaux_tagues) VALUES
			(20, 1, 'avant', 'WAN', NULL, NULL, NULL, NULL, 'Internet', 'rj45', '', ''),
			(20, 2, 'avant', '', 10, 21, 1, 'avant', '', 'rj45', 'trunk', '11'),
			(21, 1, 'avant', 'Uplink FW', 10, 20, 2, 'avant', '', 'sfp', 'trunk', '11'),
			(21, 5, 'avant', 'Caméra hall', 11, 22, 1, 'avant', '', 'rj45', 'acces', ''),
			(22, 1, 'avant', '', 11, 21, 5, 'avant', '', '', '', '')`,
		`INSERT INTO dossiers (id, parent_id, nom, site_id, sensible, cree_le) VALUES (40, NULL, 'Clinique Nord', 1, 0, 1), (41, 40, 'Plans', 1, 0, 1), (42, NULL, 'Cabinet Est', 2, 0, 1)`,
		`INSERT INTO fichiers (id, dossier_id, nom, taille, ajoute_le, chemin) VALUES (60, 41, 'plan-rdc.pdf', 2048, 1765000000, 'x'), (61, 42, 'plan-est.pdf', 10, 1765000000, 'y')`,
	} {
		args := []any{}
		if strings.Contains(q, "INSERT INTO identifiants") {
			args = []any{scelles[0], scelles[1]}
		}
		if _, err := d.DB.Exec(q, args...); err != nil {
			t.Fatalf("%s : %v", q, err)
		}
	}
	for id, cle := range map[int64]string{1: cleAda, 2: cleLea, 3: cleMarc, 4: cleNoe} {
		if _, err := d.DB.Exec(`INSERT INTO cles_api (utilisateur_id, nom, hash, cree_le) VALUES (?, 'Poste', ?, 1)`, id, store.HashJeton(cle)); err != nil {
			t.Fatal(err)
		}
	}
	d.Agents.(*apptest.FauxAgents).Connecter(1)
	mux := http.NewServeMux()
	Register(mux, d)
	return d, auth.Middleware(d, mux), scelles
}

// reponse is a JSON-RPC response read.
type reponse struct {
	Code   int
	Result map[string]any
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	Brut string
}

// poster sends corps to POST /mcp with the given key and headers.
func poster(h http.Handler, cle string, corps any, entetes map[string]string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(corps)
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(string(b)))
	r.RemoteAddr = "192.0.2.10:40000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if cle != "" {
		r.Header.Set("Authorization", "Bearer "+cle)
	}
	for k, v := range entetes {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func lire(t *testing.T, w *httptest.ResponseRecorder) reponse {
	t.Helper()
	x := reponse{Code: w.Code, Brut: w.Body.String()}
	var m struct {
		JSONRPC string         `json:"jsonrpc"`
		Result  map[string]any `json:"result"`
		Error   *struct {
			Code    int             `json:"code"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m.JSONRPC != "2.0" {
		t.Fatalf("réponse illisible (%d) : %q", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type %q", ct)
	}
	x.Result, x.Error = m.Result, m.Error
	return x
}

// moderne sends a revision 2026-07-28 request: _meta and mirrored
// headers.
func moderne(t *testing.T, h http.Handler, cle, methode string, params map[string]any) reponse {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "banc", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	entetes := map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": methode}
	if n, ok := params["name"].(string); ok {
		entetes["Mcp-Name"] = n
	}
	return lire(t, poster(h, cle, map[string]any{"jsonrpc": "2.0", "id": 1, "method": methode, "params": params}, entetes))
}

// appeler calls a tool and returns the text of its result and isError.
func appeler(t *testing.T, h http.Handler, cle, nom string, args map[string]any) (string, bool) {
	t.Helper()
	x := moderne(t, h, cle, "tools/call", map[string]any{"name": nom, "arguments": args})
	if x.Code != http.StatusOK || x.Error != nil {
		t.Fatalf("%s : statut %d, %s", nom, x.Code, x.Brut)
	}
	contenu, _ := x.Result["content"].([]any)
	if len(contenu) != 1 {
		t.Fatalf("%s : contenu %v", nom, x.Result)
	}
	bloc := contenu[0].(map[string]any)
	if bloc["type"] != "text" {
		t.Fatalf("%s : bloc %v", nom, bloc)
	}
	erreur, _ := x.Result["isError"].(bool)
	return bloc["text"].(string), erreur
}

// donnees returns the text of a successful tool, decoded.
func donnees(t *testing.T, h http.Handler, cle, nom string, args map[string]any) map[string]any {
	t.Helper()
	texte, erreur := appeler(t, h, cle, nom, args)
	if erreur {
		t.Fatalf("%s %v : erreur %q", nom, args, texte)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(texte), &m); err != nil {
		t.Fatalf("%s : %q", nom, texte)
	}
	return m
}

// TestRefus: without a key, unknown or revoked key, disabled account: 401
// with WWW-Authenticate; account without the keys right: 403. A hub page
// does not open with a key.
func TestRefus(t *testing.T) {
	d, h, _ := banc(t)
	corps := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "banc", "version": "1"}}}
	for _, cle := range []string{"", "rls_inconnue"} {
		w := poster(h, cle, corps, nil)
		if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("clé %q : statut %d, %v", cle, w.Code, w.Header())
		}
	}
	if w := poster(h, cleMarc, corps, nil); w.Code != http.StatusForbidden {
		t.Errorf("sans le droit : statut %d", w.Code)
	}
	if w := poster(h, cleLea, corps, nil); w.Code != http.StatusOK {
		t.Fatalf("Léa : statut %d %s", w.Code, w.Body.String())
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 0 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if w := poster(h, cleLea, corps, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("compte désactivé : statut %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE utilisateurs SET actif = 1 WHERE id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(`UPDATE cles_api SET revoque_le = 2 WHERE utilisateur_id = 2`); err != nil {
		t.Fatal(err)
	}
	if w := poster(h, cleLea, corps, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("clé révoquée : statut %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/sites/1/equipment", nil)
	r.Header.Set("Authorization", "Bearer "+cleAda)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Errorf("page par clé : statut %d", w.Code)
	}
}

// TestMethodesHTTP: only POST serves; GET and DELETE: 405.
func TestMethodesHTTP(t *testing.T) {
	_, h, _ := banc(t)
	for _, m := range []string{"GET", "DELETE"} {
		r := httptest.NewRequest(m, "/mcp", nil)
		r.Header.Set("Authorization", "Bearer "+cleLea)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
			t.Errorf("%s : statut %d", m, w.Code)
		}
	}
}

// TestOrigine: an MCP client sends neither Origin nor Sec-Fetch-Site and
// passes; a page from another origin that posts with the key is refused.
func TestOrigine(t *testing.T) {
	_, h, _ := banc(t)
	corps := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	if w := poster(h, cleLea, corps, map[string]string{"MCP-Protocol-Version": "2025-11-25"}); w.Code != http.StatusOK {
		t.Fatalf("client sans Origin : statut %d %s", w.Code, w.Body.String())
	}
	for _, e := range []map[string]string{{"Origin": "https://ailleurs.example"}, {"Sec-Fetch-Site": "cross-site"}} {
		e["MCP-Protocol-Version"] = "2025-11-25"
		if w := poster(h, cleLea, corps, e); w.Code != http.StatusForbidden {
			t.Errorf("%v : statut %d", e, w.Code)
		}
	}
}

// TestHerite: a revision 2025-11-25 client opens with initialize, then
// calls without a session.
func TestHerite(t *testing.T) {
	_, h, _ := banc(t)
	x := lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": "a", "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "banc", "version": "1"}}}, nil))
	if x.Error != nil || x.Result["protocolVersion"] != "2025-11-25" {
		t.Fatalf("initialize : %s", x.Brut)
	}
	if info, _ := x.Result["serverInfo"].(map[string]any); info["name"] != "relais-hub" {
		t.Errorf("serverInfo : %v", x.Result)
	}
	if c, _ := x.Result["capabilities"].(map[string]any); c["tools"] == nil {
		t.Errorf("capacités : %v", x.Result)
	}
	// An unknown version is offered the most recent of the legacy ones.
	x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2024-01-01", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "banc", "version": "1"}}}, nil))
	if x.Result["protocolVersion"] != "2025-11-25" {
		t.Errorf("version proposée : %s", x.Brut)
	}
	w := poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, map[string]string{"MCP-Protocol-Version": "2025-11-25"})
	if w.Code != http.StatusAccepted || w.Body.Len() != 0 || w.Header().Get("Mcp-Session-Id") != "" {
		t.Errorf("notification : statut %d %q", w.Code, w.Body.String())
	}
	entetes := map[string]string{"MCP-Protocol-Version": "2025-11-25"}
	if x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"}, entetes)); x.Error != nil || x.Result == nil {
		t.Errorf("ping : %s", x.Brut)
	}
	x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/list"}, entetes))
	// Léa has no web.ouvrir: no web bookmarks tool.
	if outils, _ := x.Result["tools"].([]any); len(outils) != len(nomsOutils)-1 {
		t.Errorf("tools/list : %s", x.Brut)
	}
	x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "list_sites", "arguments": map[string]any{}}}, entetes))
	if contenu, _ := x.Result["content"].([]any); len(contenu) != 1 || !strings.Contains(x.Brut, "Clinique Nord") {
		t.Errorf("tools/call : %s", x.Brut)
	}
	// Without a header: 2025-03-26, still served.
	if x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 6, "method": "ping"}, nil)); x.Error != nil {
		t.Errorf("sans en-tête : %s", x.Brut)
	}
	if x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "inconnue"}, entetes)); x.Error == nil || x.Error.Code != -32601 {
		t.Errorf("méthode inconnue : %s", x.Brut)
	}
	if x = lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "ping"}, map[string]string{"MCP-Protocol-Version": "1900-01-01"})); x.Code != http.StatusBadRequest || x.Error == nil {
		t.Errorf("version inconnue : %d %s", x.Code, x.Brut)
	}
}

// TestModerne: revision 2026-07-28, without handshake; versions, mirrored
// headers and unknown methods as the transport requires.
func TestModerne(t *testing.T) {
	_, h, _ := banc(t)
	x := moderne(t, h, cleLea, "server/discover", nil)
	if x.Code != http.StatusOK || x.Error != nil || x.Result["resultType"] != "complete" {
		t.Fatalf("discover : %d %s", x.Code, x.Brut)
	}
	versions, _ := x.Result["supportedVersions"].([]any)
	if !slices.Contains(versions, any("2026-07-28")) || !slices.Contains(versions, any("2025-11-25")) {
		t.Errorf("versions : %v", versions)
	}
	if _, ok := x.Result["ttlMs"].(float64); !ok || x.Result["cacheScope"] != "private" {
		t.Errorf("cache : %v", x.Result)
	}
	if meta, _ := x.Result["_meta"].(map[string]any); meta["io.modelcontextprotocol/serverInfo"] == nil {
		t.Errorf("serverInfo : %v", x.Result)
	}

	x = moderne(t, h, cleLea, "tools/list", nil)
	outils, _ := x.Result["tools"].([]any)
	var noms []string
	for _, o := range outils {
		m := o.(map[string]any)
		noms = append(noms, m["name"].(string))
		s, _ := m["inputSchema"].(map[string]any)
		if s["type"] != "object" || s["additionalProperties"] != false || m["description"] == "" {
			t.Errorf("%s : %v", m["name"], m)
		}
		if a, _ := m["annotations"].(map[string]any); a["readOnlyHint"] != !slices.Contains(append(commandWriteTools, writeTools...), m["name"].(string)) {
			t.Errorf("%s : annotations %v", m["name"], m["annotations"])
		}
	}
	sansFavoris := slices.DeleteFunc(slices.Clone(nomsOutils), func(n string) bool { return n == "list_web_bookmarks" })
	if !slices.Equal(noms, sansFavoris) || x.Result["resultType"] != "complete" || x.Result["ttlMs"] == nil {
		t.Errorf("tools/list : %v %v", noms, x.Result)
	}

	envoyer := func(methode string, meta map[string]any, entetes map[string]string) reponse {
		params := map[string]any{"_meta": meta}
		return lire(t, poster(h, cleLea, map[string]any{"jsonrpc": "2.0", "id": 9, "method": methode, "params": params}, entetes))
	}
	meta := func(v string) map[string]any {
		return map[string]any{"io.modelcontextprotocol/protocolVersion": v, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}
	}
	if x = envoyer("server/discover", meta("1900-01-01"), map[string]string{"MCP-Protocol-Version": "1900-01-01", "Mcp-Method": "server/discover"}); x.Code != http.StatusBadRequest || x.Error == nil || x.Error.Code != -32022 || !strings.Contains(string(x.Error.Data), `"2026-07-28"`) {
		t.Errorf("version inconnue : %d %s", x.Code, x.Brut)
	}
	if x = envoyer("server/discover", meta("2026-07-28"), map[string]string{"MCP-Protocol-Version": "2025-11-25", "Mcp-Method": "server/discover"}); x.Code != http.StatusBadRequest || x.Error == nil || x.Error.Code != -32020 {
		t.Errorf("version discordante : %d %s", x.Code, x.Brut)
	}
	if x = envoyer("tools/list", meta("2026-07-28"), map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "server/discover"}); x.Code != http.StatusBadRequest || x.Error == nil || x.Error.Code != -32020 {
		t.Errorf("Mcp-Method discordant : %d %s", x.Code, x.Brut)
	}
	if x = envoyer("tools/list", map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}, map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/list"}); x.Code != http.StatusBadRequest || x.Error == nil || x.Error.Code != -32602 {
		t.Errorf("sans clientCapabilities : %d %s", x.Code, x.Brut)
	}
	if x = moderne(t, h, cleLea, "ping", nil); x.Code != http.StatusNotFound || x.Error == nil || x.Error.Code != -32601 {
		t.Errorf("ping retiré : %d %s", x.Code, x.Brut)
	}
	// Mcp-Name: in clear or in base64, it must name the tool of the body.
	appel := map[string]any{"jsonrpc": "2.0", "id": 10, "method": "tools/call", "params": map[string]any{"name": "list_sites", "arguments": map[string]any{}, "_meta": meta("2026-07-28")}}
	base := map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call"}
	for nom, attendu := range map[string]int{"list_racks": http.StatusBadRequest, "": http.StatusBadRequest,
		"=?base64?" + base64.StdEncoding.EncodeToString([]byte("list_sites")) + "?=": http.StatusOK} {
		e := map[string]string{"Mcp-Name": nom}
		for k, v := range base {
			e[k] = v
		}
		if nom == "" {
			delete(e, "Mcp-Name")
		}
		if w := poster(h, cleLea, appel, e); w.Code != attendu {
			t.Errorf("Mcp-Name %q : statut %d %s", nom, w.Code, w.Body.String())
		}
	}
	// Unknown tool: protocol error; arguments refused: tool error.
	if x = moderne(t, h, cleLea, "tools/call", map[string]any{"name": "delete_site", "arguments": map[string]any{}}); x.Error == nil || x.Error.Code != -32602 {
		t.Errorf("outil inconnu : %s", x.Brut)
	}
	for _, args := range []map[string]any{{}, {"site_id": "1"}, {"site_id": 1, "extra": true}, {"site_id": 1.5}} {
		if texte, erreur := appeler(t, h, cleLea, "list_networks", args); !erreur || texte == "" {
			t.Errorf("arguments %v : %q %v", args, texte, erreur)
		}
	}
}

// TestOutils: one call per tool, on the site that Léa sees.
func TestOutils(t *testing.T) {
	d, h, _ := banc(t)

	m := donnees(t, h, cleLea, "list_sites", nil)
	if b, _ := json.Marshal(m); string(b) != `{"sites":[{"id":1,"name":"Clinique Nord"}]}` {
		t.Errorf("list_sites : %s", b)
	}
	if b, _ := json.Marshal(donnees(t, h, cleAda, "list_sites", nil)); !strings.Contains(string(b), "Cabinet Est") {
		t.Errorf("list_sites (admin) : %s", b)
	}

	m = donnees(t, h, cleLea, "get_site_overview", map[string]any{"site_id": 1})
	b, _ := json.Marshal(m)
	for _, attendu := range []string{`"name":"Clinique Nord"`, `"address":"1 rue du Port"`, `"boxes":2`, `"boxes_online":1`, `"networks":2`, `"equipment":3`, `"racks":1`, `"files":1`,
		`{"id":1,"name":"Relais-01","online":true}`, `{"id":3,"name":"Relais-03","online":false}`} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("get_site_overview sans %s : %s", attendu, b)
		}
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "list_networks", map[string]any{"site_id": 1}))
	if !strings.Contains(string(b), `"name":"LAN","subnet":"192.168.10.0/24","vlan":10`) || !strings.Contains(string(b), `"name":"Caméras"`) || strings.Contains(string(b), "LAN Est") {
		t.Errorf("list_networks : %s", b)
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "get_network", map[string]any{"site_id": 1, "network_id": 10}))
	for _, attendu := range []string{`"gateway":"192.168.10.1"`, `"dhcp_start":"192.168.10.100"`, `{"address":"192.168.10.1","equipment_id":20,"name":"FW-01","state":"gateway"}`,
		`{"address":"192.168.10.2","equipment_id":21,"name":"SW-01","state":"equipment"}`, `{"address":"192.168.10.50","name":"Imprimante accueil","state":"reserved"}`} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("get_network sans %s : %s", attendu, b)
		}
	}
	if texte, erreur := appeler(t, h, cleLea, "get_network", map[string]any{"site_id": 1, "network_id": 12}); !erreur || texte != "network not found" {
		t.Errorf("réseau d'un autre site : %q %v", texte, erreur)
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "list_equipment", map[string]any{"site_id": 1}))
	if !strings.Contains(string(b), `"name":"CAM-01"`) || !strings.Contains(string(b), `"type":"firewall"`) || strings.Contains(string(b), "SW-EST") {
		t.Errorf("list_equipment : %s", b)
	}
	b, _ = json.Marshal(donnees(t, h, cleLea, "list_equipment", map[string]any{"site_id": 1, "type": "switch", "query": "sn-0042"}))
	if !strings.Contains(string(b), `"name":"SW-01"`) || strings.Contains(string(b), "FW-01") || strings.Contains(string(b), "CAM-01") {
		t.Errorf("list_equipment filtré : %s", b)
	}
	if _, erreur := appeler(t, h, cleLea, "list_equipment", map[string]any{"site_id": 1, "type": "toaster"}); !erreur {
		t.Error("type inconnu accepté")
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "get_equipment", map[string]any{"site_id": 1, "equipment_id": 21}))
	for _, attendu := range []string{`"credential":"Admin switchs"`, `"serial":"SN-0042"`, `"rack":{"height_u":1,"id":30,"name":"Baie A","position_u":10}`,
		`"number":1`, `"label":"Uplink FW"`, `"mode":"trunk"`, `"native_network":{"id":10,"name":"LAN","vlan":10}`, `"tagged_networks":[{"id":11,"name":"Caméras","vlan":20}]`,
		`"connected_to":{"equipment":"FW-01","equipment_id":20,"port":2}`, `"connected_to":{"equipment":"CAM-01","equipment_id":22,"port":1}`, `"port_count":24`} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("get_equipment sans %s : %s", attendu, b)
		}
	}
	b, _ = json.Marshal(donnees(t, h, cleLea, "get_equipment", map[string]any{"site_id": 1, "equipment_id": 20}))
	if !strings.Contains(string(b), `"connected_to":{"text":"Internet"}`) {
		t.Errorf("get_equipment FW-01 : %s", b)
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "get_topology", map[string]any{"site_id": 1}))
	for _, attendu := range []string{`"a":"FW-01"`, `"a_port":2`, `"b":"SW-01"`, `"b_port":1`, `{"equipment":"FW-01","port":1,"to":"Internet"}`, `{"count":1,"equipment":"SW-01"}`} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("get_topology sans %s : %s", attendu, b)
		}
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "list_racks", map[string]any{"site_id": 1}))
	if !strings.Contains(string(b), `{"equipment_count":2,"height_u":42,"id":30,"location":"Sous-sol","name":"Baie A","used_u":2}`) || strings.Contains(string(b), "Baie Est") {
		t.Errorf("list_racks : %s", b)
	}

	b, _ = json.Marshal(donnees(t, h, cleLea, "list_files", map[string]any{"site_id": 1}))
	if !strings.Contains(string(b), `"name":"plan-rdc.pdf"`) || !strings.Contains(string(b), `"size":2048`) || !strings.Contains(string(b), `"folder":"Documentation"`) || strings.Contains(string(b), "plan-est") {
		t.Errorf("list_files : %s", b)
	}

	// The key is used: utilise_le set; each tool call in the journal, without
	// the key.
	if n := entier(t, d, `SELECT COUNT(*) FROM cles_api WHERE utilisateur_id = 2 AND utilise_le IS NOT NULL`); n != 1 {
		t.Error("utilise_le non posé")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE action = 'journal.mcp_tool_called' AND acteur_id = 2 AND detail LIKE '%get_equipment%'`); n == 0 {
		t.Error("appel d'outil absent du journal")
	}
	if n := entier(t, d, `SELECT COUNT(*) FROM journal WHERE instr(detail, ?) > 0`, cleLea); n != 0 {
		t.Error("clé au journal")
	}
}

// TestSiteInvisible: a site that the account does not see answers like a
// non-existent site, for each tool that takes a site.
func TestSiteInvisible(t *testing.T) {
	_, h, _ := banc(t)
	for _, nom := range nomsOutils {
		if nom == "list_sites" || slices.Contains(commandTools, nom) {
			// Command tools: TestRunCommandsRefusals, TestCommandTargetsAndMode.
			continue
		}
		args := map[string]any{"site_id": 2}
		inexistant := map[string]any{"site_id": 999}
		switch nom {
		case "get_network":
			args["network_id"], inexistant["network_id"] = 12, 12
		case "get_equipment":
			args["equipment_id"], inexistant["equipment_id"] = 23, 23
		}
		// Write tools: valid arguments on Cabinet Est (2).
		for k, v := range writeArgs(nom) {
			args[k], inexistant[k] = v, v
		}
		if outilsParNom[nom].droit != "" {
			// A function right Léa does not have: TestListWebBookmarks.
			continue
		}
		texte, erreur := appeler(t, h, cleLea, nom, args)
		texte2, erreur2 := appeler(t, h, cleLea, nom, inexistant)
		if !erreur || !erreur2 || texte != texte2 || texte != "site not found" {
			t.Errorf("%s : %q %v / %q %v", nom, texte, erreur, texte2, erreur2)
		}
		// The right to document does not open a site the account does not see.
		if writeArgs(nom) != nil {
			if texte, erreur := appeler(t, h, cleNoe, nom, args); !erreur || texte != "site not found" {
				t.Errorf("%s (Noé) : %q %v", nom, texte, erreur)
			}
		}
		if _, erreur := appeler(t, h, cleAda, nom, args); erreur {
			t.Errorf("%s : refusé à l'admin", nom)
		}
	}
}

// TestAucuneValeurDIdentifiant: a device's sheet names its credential and
// nothing else, even for an account that can see its values in the hub.
func TestAucuneValeurDIdentifiant(t *testing.T) {
	_, h, scelles := banc(t)
	for _, cle := range []string{cleLea, cleAda} {
		w := poster(h, cle, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "get_equipment", "arguments": map[string]any{"site_id": 1, "equipment_id": 21}}},
			map[string]string{"MCP-Protocol-Version": "2025-11-25"})
		corps := w.Body.String()
		if !strings.Contains(corps, "Admin switchs") {
			t.Fatalf("identifiant non nommé : %s", corps)
		}
		interdits := []string{secretUtilisateur, secretMdp, "password", "username"}
		for _, s := range scelles {
			interdits = append(interdits, base64.StdEncoding.EncodeToString(s), hex.EncodeToString(s))
		}
		for _, x := range interdits {
			if strings.Contains(corps, x) {
				t.Errorf("réponse avec %q : %s", x, corps)
			}
		}
	}
}

// TestLimite: beyond the rate allowed per address, 429.
func TestLimite(t *testing.T) {
	_, h, _ := banc(t)
	corps := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	var dernier int
	for range appelsMax + 1 {
		dernier = poster(h, "rls_inconnue", corps, nil).Code
	}
	if dernier != http.StatusTooManyRequests {
		t.Errorf("statut %d", dernier)
	}
}

func entier(t *testing.T, d *app.Deps, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := d.DB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTopologiePanneauEtBoucle: a link through a panel, and a secondary
// link (loop), returned in the direction of the device that carries them.
func TestTopologiePanneauEtBoucle(t *testing.T) {
	d, h, _ := banc(t)
	for _, q := range []string{
		`INSERT INTO site_equipements (id, site_id, nom, type, ports, cree_le, modifie_le) VALUES (24, 1, 'PP-01', 'panneau', 24, 1, 1), (25, 1, 'SW-02', 'switch', 24, 1, 1)`,
		`INSERT INTO site_ports (equipement_id, numero, face, vers_equipement_id, vers_port, vers_face) VALUES
			(21, 2, 'avant', 24, 1, 'avant'), (24, 1, 'avant', 21, 2, 'avant'),
			(24, 1, 'arriere', 25, 24, 'avant'), (25, 24, 'avant', 24, 1, 'arriere'),
			(20, 3, 'avant', 25, 23, 'avant'), (25, 23, 'avant', 20, 3, 'avant')`,
	} {
		if _, err := d.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(donnees(t, h, cleLea, "get_topology", map[string]any{"site_id": 1}))
	for _, attendu := range []string{
		`{"a":"FW-01","a_id":20,"a_port":3,"b":"SW-02","b_id":25,"b_port":23}`,
		`{"a":"SW-02","a_id":25,"a_port":24,"b":"SW-01","b_id":21,"b_port":2,"via":["PP-01"]}`,
	} {
		if !strings.Contains(string(b), attendu) {
			t.Errorf("get_topology sans %s : %s", attendu, b)
		}
	}
	if strings.Contains(string(b), `"a":"PP-01"`) || strings.Contains(string(b), `"b":"PP-01"`) {
		t.Errorf("panneau en bout de lien : %s", b)
	}
}

// TestRefusJournalises: a refused call (401 without a valid key, 403
// without the right) is written to the journal with the client's
// address, bounded per address and minute.
func TestRefusJournalises(t *testing.T) {
	journal.OublierEchecs()
	t.Cleanup(journal.OublierEchecs)
	d, h, _ := banc(t)
	corps := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
	poster(h, "rls_inconnue", corps, nil)
	poster(h, "rls_autre", corps, nil)
	poster(h, cleMarc, corps, nil)
	rows, err := d.DB.Query(`SELECT IFNULL(acteur_id, 0), acteur, detail FROM journal WHERE action = 'journal.mcp_refused' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var l []string
	for rows.Next() {
		var id int64
		var acteur, detail string
		rows.Scan(&id, &acteur, &detail)
		l = append(l, strconv.FormatInt(id, 10)+"|"+acteur+"|"+detail)
	}
	if len(l) != 2 || l[0] != "0||192.0.2.10 · 401" || !strings.HasPrefix(l[1], "3|Marc|192.0.2.10 · 403 · #") {
		t.Fatalf("journal : %q", l)
	}
}

// TestCleExpiree: a key past its expiry is refused as an unknown one;
// before it, it serves.
func TestCleExpiree(t *testing.T) {
	d, h, _ := banc(t)
	corps := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "banc", "version": "1"}}}
	if _, err := d.DB.Exec(`UPDATE cles_api SET expires_at = ? WHERE utilisateur_id = 2`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := poster(h, cleLea, corps, nil); w.Code != http.StatusOK {
		t.Fatalf("avant l'expiration : %d", w.Code)
	}
	if _, err := d.DB.Exec(`UPDATE cles_api SET expires_at = ? WHERE utilisateur_id = 2`, time.Now().Add(-time.Second).Unix()); err != nil {
		t.Fatal(err)
	}
	if w := poster(h, cleLea, corps, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("clé expirée : %d", w.Code)
	}
}
