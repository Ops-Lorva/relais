// Package mcp est le serveur MCP (Model Context Protocol) du hub : une IA
// y lit, avec la clé d'API d'un compte (paquet utilisateurs, droit
// api.cles), ce que ce compte voit de la documentation de ses sites. Rien
// ne s'y écrit, et aucune valeur d'identifiant n'en sort : une fiche
// d'équipement nomme son identifiant, c'est tout.
//
// Transport « Streamable HTTP » sans état, sur POST /mcp, réponses en
// application/json (jamais de flux SSE). Le serveur parle les deux ères du
// protocole : la révision 2026-07-28 (sans handshake, version et capacités
// du client dans le _meta de chaque requête, en-têtes MCP-Protocol-Version,
// Mcp-Method et Mcp-Name en miroir, server/discover) et les révisions
// 2025-03-26 à 2025-11-25 (initialize, puis l'en-tête de version). Aucune
// session n'est tenue : chaque requête porte sa clé.
package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/store"
)

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Versions du protocole servies. La première de versionsHeritees est
// proposée à un initialize d'une version inconnue.
const versionModerne = "2026-07-28"

var versionsHeritees = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// versionSansEntete : celle d'une requête héritée sans MCP-Protocol-Version
// (clients d'avant 2025-06-18).
const versionSansEntete = "2025-03-26"

// Clés du _meta d'une requête de la révision 2026-07-28.
const (
	metaVersion   = "io.modelcontextprotocol/protocolVersion"
	metaCapacites = "io.modelcontextprotocol/clientCapabilities"
	metaServeur   = "io.modelcontextprotocol/serverInfo"
)

// Codes d'erreur JSON-RPC : ceux de JSON-RPC 2.0 et ceux que la
// spécification MCP réserve (-32020 et suivants).
const (
	errAnalyse          = -32700
	errRequete          = -32600
	errMethode          = -32601
	errParametres       = -32602
	errInterne          = -32603
	errEntetes          = -32020 // HeaderMismatch
	errVersionInconnue  = -32022 // UnsupportedProtocolVersion
	corpsMax            = 1 << 20
	cacheOutils         = int64(time.Hour / time.Millisecond)
	nomServeur          = "relais-hub"
	instructionsServeur = "Read-only access to the site documentation of a Relais hub: sites, networks, equipment, ports, topology, racks and file lists. Credential values are never returned."
)

// Appels permis par adresse (un /64 en IPv6) et par minute, clé bonne ou
// mauvaise : une IA enchaîne les appels, un essai de clés reste borné.
const (
	appelsMax     = 120
	appelsFenetre = time.Minute
)

// Register monte POST /mcp ; toute autre méthode : 405 (ni flux GET, ni
// fin de session DELETE : le serveur est sans état).
func Register(mux *http.ServeMux, d *app.Deps) {
	s := &serveur{d: d, lim: &limiteur{}}
	mux.HandleFunc("POST /mcp", s.servir)
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", "POST")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	})
}

type serveur struct {
	d   *app.Deps
	lim *limiteur
}

// limiteur compte les appels par adresse, sur une fenêtre glissante.
type limiteur struct {
	mu     sync.Mutex
	appels map[string][]time.Time
}

func (l *limiteur) permettre(cle string, maintenant time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	limite := maintenant.Add(-appelsFenetre)
	if l.appels == nil || len(l.appels) > 10000 {
		l.appels = map[string][]time.Time{}
	}
	recents := l.appels[cle][:0]
	for _, t := range l.appels[cle] {
		if t.After(limite) {
			recents = append(recents, t)
		}
	}
	if len(recents) >= appelsMax {
		l.appels[cle] = recents
		return false
	}
	l.appels[cle] = append(recents, maintenant)
	return true
}

// message est une requête ou une notification JSON-RPC reçue. ID absent :
// notification.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// erreurRPC est l'objet error d'une réponse JSON-RPC.
type erreurRPC struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// appel est une requête authentifiée en cours de traitement.
type appel struct {
	u       *app.Utilisateur
	cleID   int64
	moderne bool
}

// servir traite POST /mcp : débit, clé, puis le message.
func (s *serveur) servir(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.lim.permettre(app.CleLimite(app.AdresseClient(r, s.d.Cfg.ProxiesFiables)), time.Now()) {
		w.Header().Set("Retry-After", "60")
		repondreErreur(w, http.StatusTooManyRequests, nil, errRequete, "too many requests", nil)
		return
	}
	u, cleID, err := s.authentifier(r)
	if err != nil {
		log.Printf("mcp: clé : %v", err)
		repondreErreur(w, http.StatusInternalServerError, nil, errInterne, "internal error", nil)
		return
	}
	if u == nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="relais"`)
		repondreErreur(w, http.StatusUnauthorized, nil, errRequete, "unauthorized", nil)
		return
	}
	if !u.Peut(droits.APICles) {
		repondreErreur(w, http.StatusForbidden, nil, errRequete, "forbidden", nil)
		return
	}
	corps, err := io.ReadAll(http.MaxBytesReader(w, r.Body, corpsMax))
	if err != nil {
		repondreErreur(w, http.StatusRequestEntityTooLarge, nil, errRequete, "request too large", nil)
		return
	}
	var m message
	dec := json.NewDecoder(bytes.NewReader(corps))
	if err := dec.Decode(&m); err != nil {
		repondreErreur(w, http.StatusBadRequest, nil, errAnalyse, "parse error", nil)
		return
	}
	if m.JSONRPC != "2.0" || m.Method == "" || dec.More() {
		repondreErreur(w, http.StatusBadRequest, idOuNul(m.ID), errRequete, "invalid request", nil)
		return
	}
	if len(m.ID) == 0 {
		// Notification (notifications/initialized…) : rien à rendre.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if bytes.Equal(m.ID, []byte("null")) {
		repondreErreur(w, http.StatusBadRequest, nil, errRequete, "invalid request", nil)
		return
	}
	if _, err := s.d.DB.ExecContext(ctx, `UPDATE cles_api SET utilise_le = ? WHERE id = ?`, time.Now().Unix(), cleID); err != nil {
		log.Printf("mcp: clé %d : %v", cleID, err)
	}
	a := &appel{u: u, cleID: cleID}
	s.traiter(w, r.WithContext(i18n.AvecLangue(ctx, "en")), a, m)
}

// authentifier rend le compte actif de la clé en en-tête « Authorization:
// Bearer », nil sans clé valide (inconnue, révoquée, compte désactivé).
func (s *serveur) authentifier(r *http.Request) (*app.Utilisateur, int64, error) {
	cle, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	cle = strings.TrimSpace(cle)
	if !ok || cle == "" {
		return nil, 0, nil
	}
	var id, utilisateurID int64
	err := s.d.DB.QueryRowContext(r.Context(), `SELECT id, utilisateur_id FROM cles_api WHERE hash = ? AND revoque_le IS NULL`, store.HashJeton(cle)).
		Scan(&id, &utilisateurID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	u, _, err := auth.UtilisateurActif(r.Context(), s.d, utilisateurID)
	return u, id, err
}

// traiter choisit l'ère de la requête et la sert : _meta avec une version,
// révision 2026-07-28 ; sinon une révision héritée.
func (s *serveur) traiter(w http.ResponseWriter, r *http.Request, a *appel, m message) {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
		Name *string                    `json:"name"`
	}
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			repondreErreur(w, http.StatusBadRequest, m.ID, errParametres, "invalid params", nil)
			return
		}
	}
	var version string
	if v, ok := p.Meta[metaVersion]; ok {
		if json.Unmarshal(v, &version) != nil || version == "" {
			repondreErreur(w, http.StatusBadRequest, m.ID, errParametres, "invalid "+metaVersion, nil)
			return
		}
		a.moderne = true
		s.traiterModerne(w, r, a, m, version, p.Meta, p.Name)
		return
	}
	if m.Method == "initialize" {
		s.initialiser(w, m)
		return
	}
	version = r.Header.Get("MCP-Protocol-Version")
	if version == "" {
		version = versionSansEntete
	}
	switch {
	case slices.Contains(versionsHeritees, version):
	case version == versionModerne:
		repondreErreur(w, http.StatusBadRequest, m.ID, errParametres, "missing _meta."+metaVersion, nil)
		return
	default:
		repondreErreur(w, http.StatusBadRequest, m.ID, errVersionInconnue, "unsupported protocol version", versionsInconnue(version))
		return
	}
	switch m.Method {
	case "ping":
		repondre(w, m.ID, map[string]any{})
	case "tools/list":
		repondre(w, m.ID, map[string]any{"tools": catalogue})
	case "tools/call":
		s.appelerOutil(w, r, a, m)
	default:
		repondreErreur(w, http.StatusOK, m.ID, errMethode, "method not found", nil)
	}
}

// traiterModerne sert une requête de la révision 2026-07-28 : en-têtes
// miroirs contrôlés contre le corps, puis server/discover, tools/list ou
// tools/call.
func (s *serveur) traiterModerne(w http.ResponseWriter, r *http.Request, a *appel, m message, version string, meta map[string]json.RawMessage, nom *string) {
	if r.Header.Get("MCP-Protocol-Version") != version {
		repondreErreur(w, http.StatusBadRequest, m.ID, errEntetes, "header mismatch: MCP-Protocol-Version", nil)
		return
	}
	if version != versionModerne {
		repondreErreur(w, http.StatusBadRequest, m.ID, errVersionInconnue, "unsupported protocol version", versionsInconnue(version))
		return
	}
	if r.Header.Get("Mcp-Method") != m.Method {
		repondreErreur(w, http.StatusBadRequest, m.ID, errEntetes, "header mismatch: Mcp-Method", nil)
		return
	}
	if _, ok := meta[metaCapacites]; !ok {
		repondreErreur(w, http.StatusBadRequest, m.ID, errParametres, "missing _meta."+metaCapacites, nil)
		return
	}
	if m.Method == "tools/call" {
		entete, ok := decoderEntete(r.Header.Get("Mcp-Name"))
		if !ok || nom == nil || entete != *nom {
			repondreErreur(w, http.StatusBadRequest, m.ID, errEntetes, "header mismatch: Mcp-Name", nil)
			return
		}
	}
	switch m.Method {
	case "server/discover":
		repondre(w, m.ID, map[string]any{
			"resultType":        "complete",
			"supportedVersions": append([]string{versionModerne}, versionsHeritees...),
			"capabilities":      map[string]any{"tools": map[string]any{}},
			"instructions":      instructionsServeur,
			"ttlMs":             cacheOutils,
			"cacheScope":        "private",
			"_meta":             metaReponse(),
		})
	case "tools/list":
		repondre(w, m.ID, map[string]any{"resultType": "complete", "tools": catalogue, "ttlMs": cacheOutils, "cacheScope": "private", "_meta": metaReponse()})
	case "tools/call":
		s.appelerOutil(w, r, a, m)
	default:
		repondreErreur(w, http.StatusNotFound, m.ID, errMethode, "method not found", nil)
	}
}

// initialiser répond à initialize (révisions héritées) : la version
// demandée si elle est servie, sinon la plus récente des héritées.
func (s *serveur) initialiser(w http.ResponseWriter, m message) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(m.Params, &p) != nil || p.ProtocolVersion == "" {
		repondreErreur(w, http.StatusOK, m.ID, errParametres, "invalid params: protocolVersion", nil)
		return
	}
	version := p.ProtocolVersion
	if !slices.Contains(versionsHeritees, version) {
		version = versionsHeritees[0]
	}
	repondre(w, m.ID, map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      infoServeur(),
		"instructions":    instructionsServeur,
	})
}

func infoServeur() map[string]string {
	return map[string]string{"name": nomServeur, "version": app.Version}
}

func metaReponse() map[string]any { return map[string]any{metaServeur: infoServeur()} }

// versionsInconnue est le data d'une UnsupportedProtocolVersionError.
func versionsInconnue(demandee string) map[string]any {
	return map[string]any{"supported": append([]string{versionModerne}, versionsHeritees...), "requested": demandee}
}

// decoderEntete lit une valeur d'en-tête MCP, en clair ou en base64
// (« =?base64?…?= ») ; faux si elle est absente ou illisible.
func decoderEntete(v string) (string, bool) {
	if v == "" {
		return "", false
	}
	if b, ok := strings.CutPrefix(v, "=?base64?"); ok {
		b, ok = strings.CutSuffix(b, "?=")
		if !ok {
			return "", false
		}
		x, err := base64.StdEncoding.DecodeString(b)
		return string(x), err == nil
	}
	return v, true
}

// appelerOutil sert tools/call : outil inconnu ou requête mal formée,
// erreur JSON-RPC ; tout le reste (arguments refusés, site invisible),
// résultat isError que le modèle peut lire et corriger.
func (s *serveur) appelerOutil(w http.ResponseWriter, r *http.Request, a *appel, m message) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(m.Params, &p) != nil || p.Name == "" {
		repondreErreur(w, statutErreur(a, http.StatusBadRequest), m.ID, errParametres, "invalid params", nil)
		return
	}
	o, ok := outilsParNom[p.Name]
	if !ok {
		repondreErreur(w, statutErreur(a, http.StatusOK), m.ID, errParametres, "unknown tool: "+p.Name, nil)
		return
	}
	if len(p.Arguments) == 0 || bytes.Equal(p.Arguments, []byte("null")) {
		p.Arguments = []byte("{}")
	}
	ctx := r.Context()
	res, err := o.faire(ctx, s.d, a.u, p.Arguments)
	var refus errOutil
	switch {
	case errors.As(err, &refus):
		s.resultat(w, a, m.ID, string(refus), true)
		return
	case err != nil:
		log.Printf("mcp: %s : %v", p.Name, err)
		s.resultat(w, a, m.ID, "internal error", true)
		return
	}
	b, err := enJSON(res)
	if err != nil {
		log.Printf("mcp: %s : %v", p.Name, err)
		s.resultat(w, a, m.ID, "internal error", true)
		return
	}
	s.journaliser(ctx, a, p.Name, p.Arguments)
	s.resultat(w, a, m.ID, string(bytes.TrimSuffix(b, []byte("\n"))), false)
}

// statutErreur : la révision 2026-07-28 rend les erreurs de requête avec
// un statut HTTP parlant ; les révisions héritées, en 200.
func statutErreur(a *appel, moderne int) int {
	if a.moderne {
		return moderne
	}
	return http.StatusOK
}

// resultat écrit le résultat d'un outil : un seul bloc texte.
func (s *serveur) resultat(w http.ResponseWriter, a *appel, id json.RawMessage, texte string, erreur bool) {
	res := map[string]any{"content": []map[string]string{{"type": "text", "text": texte}}, "isError": erreur}
	if a.moderne {
		res["resultType"], res["_meta"] = "complete", metaReponse()
	}
	repondre(w, id, res)
}

// journaliser note l'appel réussi d'un outil : qui, par quelle clé, quoi.
func (s *serveur) journaliser(ctx context.Context, a *appel, nom string, args json.RawMessage) {
	detail := "#" + strconv.FormatInt(a.cleID, 10) + " " + nom
	var compact bytes.Buffer
	if json.Compact(&compact, args) == nil && compact.Len() > 2 && compact.Len() <= 200 {
		detail += " " + compact.String()
	}
	if err := journalEcrire(ctx, s.d, a.u, detail); err != nil {
		log.Printf("mcp: journal : %v", err)
	}
}

func repondre(w http.ResponseWriter, id json.RawMessage, resultat any) {
	ecrire(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": resultat})
}

func repondreErreur(w http.ResponseWriter, statut int, id json.RawMessage, code int, texte string, data any) {
	corps := map[string]any{"jsonrpc": "2.0", "error": erreurRPC{Code: code, Message: texte, Data: data}}
	if len(id) > 0 {
		corps["id"] = id
	}
	ecrire(w, statut, corps)
}

// idOuNul rend l'id d'un message refusé s'il est lisible, nil sinon.
func idOuNul(id json.RawMessage) json.RawMessage {
	if len(id) == 0 || bytes.Equal(id, []byte("null")) {
		return nil
	}
	return id
}

func ecrire(w http.ResponseWriter, statut int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	b, err := enJSON(v)
	if err != nil {
		log.Printf("mcp: réponse : %v", err)
		statut, b = http.StatusInternalServerError, []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
	}
	w.WriteHeader(statut)
	w.Write(b)
}

// enJSON encode v en JSON compact, sans échapper <, > et & : le texte
// part tel quel au modèle.
func enJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return b.Bytes(), err
}
