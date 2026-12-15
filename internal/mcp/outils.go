package mcp

// The server's read tools (the write tools are in write.go). Names,
// descriptions and output keys are in English: models read them. Each
// tool that takes a site refuses one the account does not see as if it
// did not exist, and applies the right of the equivalent page: a site's
// documentation and the list of its files are readable by anyone who
// sees the site.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/sites"
)

// errOutil is a refusal that the model reads: isError result, not a
// JSON-RPC error.
type errOutil string

func (e errOutil) Error() string { return string(e) }

const (
	errSite       = errOutil("site not found")
	errReseau     = errOutil("network not found")
	errEquipement = errOutil("equipment not found")
)

// outil is a tool of the catalog: its definition (tools/list) and what it
// does.
type outil struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
	faire       func(ctx context.Context, d *app.Deps, u *app.Utilisateur, args json.RawMessage) (any, error)
	// writes: the tool writes the documentation; destructive: it may undo
	// what is documented; repeatable: called twice, it writes twice (not
	// idempotent).
	writes, destructive, repeatable bool
	// openWorld: the tool acts outside the hub (a site's equipment);
	// selfJournal: its arguments are never journaled (commands.go).
	openWorld, selfJournal bool
	// droit: the right of the function the tool belongs to, when it has
	// one (the Web tab's bookmarks: web.ouvrir); without it, the tool is
	// neither listed nor served.
	droit string
}

// pour says whether u may see and call o.
func (o *outil) pour(u *app.Utilisateur) bool { return o.droit == "" || u.Peut(o.droit) }

// catalogueDe returns the tools u may see, in tools/list order.
func catalogueDe(u *app.Utilisateur) []outil {
	l := make([]outil, 0, len(catalogue))
	for k := range catalogue {
		if catalogue[k].pour(u) {
			l = append(l, catalogue[k])
		}
	}
	return l
}

// typesEquipement: the type of a device (its genre, docsite) as a model
// reads it.
var typesEquipement = map[string]string{
	"switch": "switch", "routeur": "router", "pare-feu": "firewall", "borne": "access_point", "serveur": "server",
	"enregistreur": "recorder", "camera": "camera", "panneau": "patch_panel", "onduleur": "ups",
	"multiprise": "power_strip", "autre": "other",
}

// Input schemas: strict objects, no additional properties.
func schema(proprietes map[string]any, requis ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": proprietes, "additionalProperties": false}
	if len(requis) > 0 {
		s["required"] = requis
	}
	return s
}

func entierPositif(description string) map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "description": description}
}

var proprieteSite = entierPositif("Site id, as returned by list_sites.")

// catalogue is the list of tools, in tools/list order.
var catalogue = []outil{
	{Name: "list_sites", Title: "List sites",
		Description: "List the sites the API key's account can see, with their ids. Start here: every other tool takes a site_id.",
		InputSchema: schema(map[string]any{}), faire: listerSites},
	{Name: "get_site_overview", Title: "Site overview",
		Description: "Overview of a site: name, address, contact and notes, counts of documented items, and the Relais boxes installed there with their online state.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: apercuSite},
	{Name: "list_networks", Title: "List networks",
		Description: "List the documented networks of a site: VLAN, subnet, gateway, DHCP range, and the nightly survey when one is set (time in the hub's time zone, box).",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: listerReseaux},
	{Name: "get_network", Title: "Network details",
		Description: "Details of one network of a site: VLAN, subnet, gateway, DHCP range, nightly survey when one is set, address usage, and every documented address (gateway, equipment, reservations).",
		InputSchema: schema(map[string]any{"site_id": proprieteSite, "network_id": entierPositif("Network id, as returned by list_networks.")}, "site_id", "network_id"),
		faire:       lireReseau},
	{Name: "list_equipment", Title: "List equipment",
		Description: "List the documented equipment of a site, optionally filtered by type and by a text query (name, brand, model, serial number, IP or MAC address; case-insensitive).",
		InputSchema: schema(map[string]any{"site_id": proprieteSite,
			"type":  map[string]any{"type": "string", "enum": typesListe(), "description": "Only equipment of this type."},
			"query": map[string]any{"type": "string", "maxLength": 100, "description": "Text to look for."}}, "site_id"),
		faire: listerEquipements},
	{Name: "get_equipment", Title: "Equipment details",
		Description: "Details of one piece of equipment: identity, addresses, interfaces, rack position, the name of its linked credential (never its values) and its documented ports with label, mode, native and tagged networks, and what is connected on the other side. A router or firewall also lists its documented NAT rules; any equipment lists the enabled rules of the site's routers and firewalls that expose it (exposed_by), with the public address and port it is reached at (public).",
		InputSchema: schema(map[string]any{"site_id": proprieteSite, "equipment_id": entierPositif("Equipment id, as returned by list_equipment.")}, "site_id", "equipment_id"),
		faire:       lireEquipement},
	{Name: "get_topology", Title: "Site topology",
		Description: "Links between the infrastructure equipment of a site (firewalls, routers, switches, access points), as documented on their ports, through patch panels; external ends (such as an ISP line), client counts per equipment, and infrastructure equipment without any link.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: lireTopologie},
	{Name: "list_racks", Title: "List racks",
		Description: "List the racks of a site with their height, used units and equipment count.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: listerBaies},
	{Name: "list_web_bookmarks", Title: "List web bookmarks",
		Description: "List the web bookmarks of a site: the addresses (http or https, IP address) its technicians open in the Web tab of its Relais boxes, with their names.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: listWebBookmarks, droit: droits.WebOuvrir},
	{Name: "list_files", Title: "List files",
		Description: "List the files stored for a site (name, folder, size, date added), most recent first. File contents are not available.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: listerFichiers},
	{Name: "list_credentials", Title: "List credentials",
		Description: "List the vault credentials of a site: id, name, scope and which fields are set (user name, password, enable, SSH key, SNMP). Values are never available, not even the user name; use the id to attach a credential to equipment.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite}, "site_id"), faire: listCredentials},
}

func init() { catalogue = append(catalogue, writeCatalogue...) }

// nomsOutils and outilsParNom: the catalog, by order and by name.
var (
	nomsOutils   []string
	outilsParNom = map[string]*outil{}
)

func init() {
	for k := range catalogue {
		o := &catalogue[k]
		o.Annotations = map[string]any{"readOnlyHint": !o.writes, "destructiveHint": o.destructive, "idempotentHint": !o.repeatable, "openWorldHint": o.openWorld}
		nomsOutils = append(nomsOutils, o.Name)
		outilsParNom[o.Name] = o
	}
}

func typesListe() []string {
	var l []string
	for _, t := range docsite.TypesFormulaire {
		l = append(l, typesEquipement[t])
	}
	return l
}

// lireArguments decodes the arguments into v, without unknown fields.
func lireArguments(brut json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(brut))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errOutil("invalid arguments: " + strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// argsSite are the arguments of a tool that only takes the site.
type argsSite struct {
	SiteID *int64 `json:"site_id"`
}

// siteVu checks the site: existing and visible to u; otherwise errSite,
// without saying which of the two.
func siteVu(ctx context.Context, d *app.Deps, u *app.Utilisateur, id *int64) (sites.Site, error) {
	if id == nil {
		return sites.Site{}, errOutil("invalid arguments: site_id is required")
	}
	if !auth.PeutVoirSite(u, id) {
		return sites.Site{}, errSite
	}
	s, err := sites.LireSite(ctx, d, *id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errSite
	}
	return s, err
}

// lireSite decodes arguments reduced to the site and checks it.
func lireSite(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (int64, error) {
	var a argsSite
	if err := lireArguments(brut, &a); err != nil {
		return 0, err
	}
	if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return 0, err
	}
	return *a.SiteID, nil
}

func listerSites(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	if err := lireArguments(brut, &struct{}{}); err != nil {
		return nil, err
	}
	vus, err := sites.Visibles(ctx, d, u)
	if err != nil {
		return nil, err
	}
	type site struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		ParDefaut bool   `json:"default,omitempty"`
	}
	l := []site{}
	for _, s := range vus {
		l = append(l, site{s.ID, s.Nom, s.ParDefaut})
	}
	return map[string]any{"sites": l}, nil
}

func apercuSite(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	var a argsSite
	if err := lireArguments(brut, &a); err != nil {
		return nil, err
	}
	s, err := siteVu(ctx, d, u, a.SiteID)
	if err != nil {
		return nil, err
	}
	t, err := fiche.Site(ctx, d, u, *a.SiteID)
	if errors.Is(err, fiche.ErrIntrouvable) {
		return nil, errSite
	}
	if err != nil {
		return nil, err
	}
	boitiers, err := sites.BoitiersDuSite(ctx, d, *a.SiteID)
	if err != nil {
		return nil, err
	}
	type boitier struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Online bool   `json:"online"`
	}
	l := []boitier{}
	for _, b := range boitiers {
		l = append(l, boitier{b.ID, b.Nom, b.EnLigne})
	}
	return struct {
		ID      int64          `json:"id"`
		Name    string         `json:"name"`
		Address string         `json:"address,omitempty"`
		Contact string         `json:"contact,omitempty"`
		Notes   string         `json:"notes,omitempty"`
		Counts  map[string]int `json:"counts"`
		Boxes   []boitier      `json:"boxes"`
	}{*a.SiteID, s.Nom, s.Adresse, s.Contact, s.Notes, map[string]int{
		"boxes": t.Boitiers, "boxes_online": t.EnLigne, "networks": t.Reseaux, "equipment": t.Equipements,
		"racks": t.Baies, "files": t.Fichiers, "credentials": t.Identifiants,
	}, l}, nil
}

// reseau is a network as a model reads it.
type reseau struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	VLAN      int    `json:"vlan,omitempty"`
	Subnet    string `json:"subnet,omitempty"`
	Gateway   string `json:"gateway,omitempty"`
	DHCPStart string `json:"dhcp_start,omitempty"`
	DHCPEnd   string `json:"dhcp_end,omitempty"`
	Note      string `json:"note,omitempty"`
	// AutomaticSurvey: the nightly survey, nil if there is none.
	AutomaticSurvey *automaticSurvey `json:"automatic_survey,omitempty"`
}

// automaticSurvey is a network's nightly survey as a model reads it.
type automaticSurvey struct {
	Time  string `json:"time"`
	BoxID int64  `json:"box_id"`
	Box   string `json:"box,omitempty"`
}

func versReseau(r docsite.Reseau) reseau {
	x := reseau{r.ID, r.Nom, r.VLAN, r.SousReseau, r.Passerelle, r.DHCPDebut, r.DHCPFin, r.Note, nil}
	if r.Survey.Enabled() {
		x.AutomaticSurvey = &automaticSurvey{r.Survey.Time, r.Survey.BoxID, r.Survey.BoxName}
	}
	return x
}

func listerReseaux(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, brut)
	if err != nil {
		return nil, err
	}
	l, err := docsite.Reseaux(ctx, d, site)
	if err != nil {
		return nil, err
	}
	x := []reseau{}
	for _, r := range l {
		x = append(x, versReseau(r))
	}
	return map[string]any{"networks": x}, nil
}

// etatsAdresse: the state of a documented address, as a model reads it.
var etatsAdresse = map[string]string{docsite.EtatPasserelle: "gateway", docsite.EtatEquipement: "equipment", docsite.EtatReservee: "reserved"}

func lireReseau(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	var a struct {
		SiteID    *int64 `json:"site_id"`
		NetworkID *int64 `json:"network_id"`
	}
	if err := lireArguments(brut, &a); err != nil {
		return nil, err
	}
	if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	if a.NetworkID == nil {
		return nil, errOutil("invalid arguments: network_id is required")
	}
	return networkDetail(ctx, d, *a.SiteID, *a.NetworkID)
}

// networkDetail returns network id of the site as get_network does.
func networkDetail(ctx context.Context, d *app.Deps, siteID, id int64) (any, error) {
	r, err := docsite.LireReseau(ctx, d, siteID, id)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return nil, errReseau
	}
	if err != nil {
		return nil, err
	}
	equipements, err := docsite.Equipements(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	reservations, err := docsite.Reservations(ctx, d, r.ID)
	if err != nil {
		return nil, err
	}
	// Without a survey: what is documented, not what a box has seen.
	o := docsite.Occuper(r, equipements, reservations, nil)
	type adresse struct {
		Address     string `json:"address"`
		State       string `json:"state"`
		Name        string `json:"name,omitempty"`
		EquipmentID int64  `json:"equipment_id,omitempty"`
	}
	l := []adresse{}
	for _, x := range o.Connues {
		l = append(l, adresse{x.Adresse, etatsAdresse[x.Etat], x.Nom, x.EquipementID})
	}
	return struct {
		reseau
		Usage     map[string]int `json:"usage,omitempty"`
		Addresses []adresse      `json:"addresses"`
	}{versReseau(r), usage(o), l}, nil
}

// usage returns the network's occupancy, nil without an IPv4 subnet.
func usage(o docsite.Occupation) map[string]int {
	if o.Total == 0 {
		return nil
	}
	return map[string]int{"total": o.Total, "used": o.Prises, "dhcp_free": o.DHCP, "free": o.Libres}
}

func listerEquipements(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	var a struct {
		SiteID *int64  `json:"site_id"`
		Type   *string `json:"type"`
		Query  *string `json:"query"`
	}
	if err := lireArguments(brut, &a); err != nil {
		return nil, err
	}
	if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	if a.Type != nil && !slices.Contains(typesListe(), *a.Type) {
		return nil, errOutil("invalid arguments: unknown type " + *a.Type)
	}
	q := ""
	if a.Query != nil {
		q = strings.ToLower(strings.TrimSpace(*a.Query))
	}
	l, err := docsite.Equipements(ctx, d, *a.SiteID)
	if err != nil {
		return nil, err
	}
	type equipement struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		Brand   string `json:"brand,omitempty"`
		Model   string `json:"model,omitempty"`
		Address string `json:"address,omitempty"`
		Rack    string `json:"rack,omitempty"`
	}
	x := []equipement{}
	for _, e := range l {
		typ := typeDe(e)
		if a.Type != nil && typ != *a.Type {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(strings.Join(append([]string{e.Nom, e.Marque, e.Modele, e.NumeroSerie, e.MAC}, e.Adresses()...), " ")), q) {
			continue
		}
		x = append(x, equipement{e.ID, e.Nom, typ, e.Marque, e.Modele, e.Principale(), e.Baie})
	}
	return map[string]any{"equipment": x}, nil
}

func typeDe(e docsite.Equipement) string {
	if t, ok := typesEquipement[e.Genre()]; ok {
		return t
	}
	return typesEquipement["autre"]
}

// reseauRef names a network of the site in a port sheet.
type reseauRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name,omitempty"`
	VLAN int    `json:"vlan,omitempty"`
}

// lienRef is what is plugged into a side of a port.
type lienRef struct {
	EquipmentID int64  `json:"equipment_id,omitempty"`
	Equipment   string `json:"equipment,omitempty"`
	Port        int    `json:"port,omitempty"`
	PortName    string `json:"port_name,omitempty"`
	Face        string `json:"face,omitempty"`
	Text        string `json:"text,omitempty"`
}

func versLien(l docsite.Lien) *lienRef {
	if l.Vide() {
		return nil
	}
	if l.ID == 0 {
		return &lienRef{Text: l.Texte}
	}
	x := &lienRef{EquipmentID: l.ID, Equipment: l.Nom, Port: l.Port}
	// The name of a modular panel's port.
	if l.PortNom != strconv.Itoa(l.Port) {
		x.PortName = l.PortNom
	}
	if l.Face == docsite.FaceArriere {
		x.Face = "rear"
	}
	return x
}

func lireEquipement(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	var a struct {
		SiteID      *int64 `json:"site_id"`
		EquipmentID *int64 `json:"equipment_id"`
	}
	if err := lireArguments(brut, &a); err != nil {
		return nil, err
	}
	if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	if a.EquipmentID == nil {
		return nil, errOutil("invalid arguments: equipment_id is required")
	}
	return equipmentDetail(ctx, d, *a.SiteID, *a.EquipmentID)
}

// equipmentDetail returns device id of the site as get_equipment does.
func equipmentDetail(ctx context.Context, d *app.Deps, siteID, id int64) (any, error) {
	e, err := docsite.LireEquipement(ctx, d, siteID, id)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return nil, errEquipement
	}
	if err != nil {
		return nil, err
	}
	ports, err := docsite.PortsDe(ctx, d, e)
	if err != nil {
		return nil, err
	}
	reseaux, err := docsite.Reseaux(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	refReseau := func(id int64) reseauRef {
		if k := slices.IndexFunc(reseaux, func(r docsite.Reseau) bool { return r.ID == id }); k >= 0 {
			return reseauRef{id, reseaux[k].Nom, reseaux[k].VLAN}
		}
		return reseauRef{ID: id}
	}
	type port struct {
		Number          int         `json:"number"`
		Name            string      `json:"name,omitempty"`
		Label           string      `json:"label,omitempty"`
		Connector       string      `json:"connector,omitempty"`
		Medium          string      `json:"medium,omitempty"`
		Mode            string      `json:"mode,omitempty"`
		Address         string      `json:"address,omitempty"`
		NativeNetwork   *reseauRef  `json:"native_network,omitempty"`
		TaggedNetworks  []reseauRef `json:"tagged_networks,omitempty"`
		ConnectedTo     *lienRef    `json:"connected_to,omitempty"`
		RearConnectedTo *lienRef    `json:"rear_connected_to,omitempty"`
	}
	modes := map[string]string{"acces": "access", "trunk": "trunk"}
	lp := []port{}
	for _, p := range ports {
		// An undocumented port teaches nothing (the connector comes from the
		// template): only the filled-in ports are returned.
		if p.Libelle == "" && p.ReseauID == 0 && len(p.Tagues) == 0 && p.Mode == "" && p.Adresse == "" && p.Avant.Vide() && p.Arriere.Vide() {
			continue
		}
		x := port{Number: p.Numero, Label: p.Libelle, Connector: p.Connecteur, Medium: p.Support, Mode: modes[p.Mode], Address: p.Adresse,
			ConnectedTo: versLien(p.Avant), RearConnectedTo: versLien(p.Arriere)}
		if e.Modular() {
			x.Name = e.PortName(p.Numero)
		}
		if p.ReseauID != 0 {
			r := refReseau(p.ReseauID)
			x.NativeNetwork = &r
		}
		for _, id := range p.Tagues {
			x.TaggedNetworks = append(x.TaggedNetworks, refReseau(id))
		}
		lp = append(lp, x)
	}
	type iface struct {
		Name    string `json:"name,omitempty"`
		Label   string `json:"label,omitempty"`
		Address string `json:"address,omitempty"`
	}
	li := []iface{}
	for _, i := range e.Interfaces {
		li = append(li, iface{i.Nom, i.Libelle, i.Adresse})
	}
	type baie struct {
		ID        int64  `json:"id"`
		Name      string `json:"name"`
		PositionU int    `json:"position_u,omitempty"`
		HeightU   int    `json:"height_u"`
	}
	// The slots of a modular panel; FirstPort: the number of its cassette's
	// first port.
	type slot struct {
		Name        string `json:"name"`
		PortCount   int    `json:"port_count,omitempty"`
		Medium      string `json:"medium,omitempty"`
		Destination string `json:"destination,omitempty"`
		FirstPort   int    `json:"first_port,omitempty"`
	}
	var ls []slot
	if e.Modular() {
		starts := e.SlotStarts()
		for k, x := range e.Slots {
			s := slot{x.Name, x.Ports, x.Medium, x.Destination, 0}
			if x.Ports > 0 {
				s.FirstPort = starts[k]
			}
			ls = append(ls, s)
		}
	}
	var b *baie
	if e.BaieID != 0 {
		b = &baie{e.BaieID, e.Baie, e.PositionU, e.HauteurU}
	}
	// Credential: the name and id of the attached credential, never its
	// values, whatever the account's right over them.
	var credentialID int64
	if e.Identifiant != "" {
		credentialID = e.IdentifiantID
	}
	// NAT rules, documented by hand on a router or firewall; the device each
	// one leads to, when the site has one at its internal address.
	type natRule struct {
		ID                  int64  `json:"id"`
		Name                string `json:"name"`
		Kind                string `json:"kind"`
		Protocol            string `json:"protocol"`
		Outside             string `json:"outside,omitempty"`
		ExternalPort        string `json:"external_port,omitempty"`
		InternalAddress     string `json:"internal_address,omitempty"`
		InternalEquipmentID int64  `json:"internal_equipment_id,omitempty"`
		InternalEquipment   string `json:"internal_equipment,omitempty"`
		InternalPort        string `json:"internal_port,omitempty"`
		AllowedSource       string `json:"allowed_source,omitempty"`
		SourceNetwork       string `json:"source_network,omitempty"`
		TranslatedAddress   string `json:"translated_address,omitempty"`
		Enabled             bool   `json:"enabled"`
		Note                string `json:"note,omitempty"`
	}
	type exposure struct {
		EquipmentID int64  `json:"equipment_id"`
		Equipment   string `json:"equipment"`
		RuleID      int64  `json:"rule_id"`
		Rule        string `json:"rule"`
		Exposed     string `json:"exposed"`
		Public      string `json:"public"`
	}
	all, err := docsite.Equipements(ctx, d, siteID)
	if err != nil {
		return nil, err
	}
	var ln []natRule
	if e.CarriesNAT() {
		rules, err := docsite.NATRules(ctx, d, e, all)
		if err != nil {
			return nil, err
		}
		for _, r := range rules {
			ln = append(ln, natRule{r.ID, r.Name, r.Kind, r.Protocol, r.Outside, r.ExternalPort, r.InternalAddress, r.Target, r.TargetName,
				r.InternalPort, r.AllowedSource, r.SourceNetwork, r.TranslatedAddress, r.Enabled, r.Note})
		}
	}
	exposures, err := docsite.Exposures(ctx, d, e, all)
	if err != nil {
		return nil, err
	}
	var lx []exposure
	for _, x := range exposures {
		lx = append(lx, exposure{x.EquipmentID, x.By, x.ID, x.Name, x.Exposed(), x.Public()})
	}
	return struct {
		ID           int64      `json:"id"`
		Name         string     `json:"name"`
		Type         string     `json:"type"`
		Brand        string     `json:"brand,omitempty"`
		Model        string     `json:"model,omitempty"`
		Serial       string     `json:"serial,omitempty"`
		Address      string     `json:"address,omitempty"`
		Addresses    []string   `json:"addresses,omitempty"`
		MAC          string     `json:"mac,omitempty"`
		Note         string     `json:"note,omitempty"`
		Credential   string     `json:"credential,omitempty"`
		CredentialID int64      `json:"credential_id,omitempty"`
		Rack         *baie      `json:"rack,omitempty"`
		Interfaces   []iface    `json:"interfaces,omitempty"`
		PortCount    int        `json:"port_count"`
		Slots        []slot     `json:"slots,omitempty"`
		Ports        []port     `json:"ports"`
		NATRules     []natRule  `json:"nat_rules,omitempty"`
		ExposedBy    []exposure `json:"exposed_by,omitempty"`
	}{e.ID, e.Nom, typeDe(e), e.Marque, e.Modele, e.NumeroSerie, e.Principale(), e.Adresses(), e.MAC, e.Note, e.Identifiant, credentialID, b, li, e.Ports, ls, lp, ln, lx}, nil
}

func lireTopologie(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, brut)
	if err != nil {
		return nil, err
	}
	t, err := docsite.TopologieDuSite(ctx, d, site)
	if err != nil {
		return nil, err
	}
	// A link connects port APort of A to port BPort of B; Via: the panels
	// crossed, from A to B.
	type lien struct {
		A         string   `json:"a"`
		AID       int64    `json:"a_id"`
		APort     int      `json:"a_port,omitempty"`
		B         string   `json:"b"`
		BID       int64    `json:"b_id"`
		BPort     int      `json:"b_port,omitempty"`
		Via       []string `json:"via,omitempty"`
		Medium    string   `json:"medium,omitempty"`
		Connector string   `json:"connector,omitempty"`
	}
	type externe struct {
		Equipment string   `json:"equipment"`
		Port      int      `json:"port,omitempty"`
		To        string   `json:"to"`
		Via       []string `json:"via,omitempty"`
	}
	type clients struct {
		Equipment string `json:"equipment"`
		Count     int    `json:"count"`
	}
	x := struct {
		Links    []lien    `json:"links"`
		External []externe `json:"external"`
		Clients  []clients `json:"clients"`
		Unlinked []string  `json:"unlinked"`
	}{[]lien{}, []externe{}, []clients{}, []string{}}
	var parcourir func(n docsite.NoeudTopo)
	parcourir = func(n docsite.NoeudTopo) {
		if n.Clients > 0 {
			x.Clients = append(x.Clients, clients{n.Nom, n.Clients})
		}
		// Upstream of the root, the link is reversed (port in Bas, panels from
		// the far end); a secondary link starts from Vers: they are put back in
		// the node's direction.
		for _, a := range n.Amont {
			x.External = append(x.External, externe{n.Nom, a.Lien.Bas, a.Texte, retournes(a.Lien.Via)})
		}
		for _, l := range n.Aussi {
			x.Links = append(x.Links, lien{n.Nom, n.ID, l.Bas, l.Vers, l.VersID, l.Haut, retournes(l.Via), l.Support, l.Connecteur})
		}
		for _, e := range n.Enfants {
			if e.Texte != "" {
				x.External = append(x.External, externe{n.Nom, e.Lien.Haut, e.Texte, e.Lien.Via})
				continue
			}
			x.Links = append(x.Links, lien{n.Nom, n.ID, e.Lien.Haut, e.Nom, e.ID, e.Lien.Bas, e.Lien.Via, e.Lien.Support, e.Lien.Connecteur})
			parcourir(e)
		}
	}
	for _, a := range t.Arbres {
		parcourir(a)
	}
	for _, e := range t.SansLien {
		x.Unlinked = append(x.Unlinked, e.Nom)
	}
	return x, nil
}

// retournes returns a reversed copy of l.
func retournes(l []string) []string {
	l = slices.Clone(l)
	slices.Reverse(l)
	return l
}

func listerBaies(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, brut)
	if err != nil {
		return nil, err
	}
	l, err := docsite.Baies(ctx, d, site)
	if err != nil {
		return nil, err
	}
	type baie struct {
		ID             int64  `json:"id"`
		Name           string `json:"name"`
		HeightU        int    `json:"height_u"`
		UsedU          int    `json:"used_u"`
		EquipmentCount int    `json:"equipment_count"`
		Location       string `json:"location,omitempty"`
		Note           string `json:"note,omitempty"`
	}
	x := []baie{}
	for _, b := range l {
		x = append(x, baie{b.ID, b.Nom, b.Hauteur, b.Occupes, b.Equipements, b.Emplacement, b.Note})
	}
	return map[string]any{"racks": x}, nil
}

func listWebBookmarks(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, brut)
	if err != nil {
		return nil, err
	}
	l, err := docsite.WebBookmarks(ctx, d, site)
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = []docsite.WebBookmark{}
	}
	return map[string]any{"bookmarks": l}, nil
}

func listerFichiers(ctx context.Context, d *app.Deps, u *app.Utilisateur, brut json.RawMessage) (any, error) {
	site, err := lireSite(ctx, d, u, brut)
	if err != nil {
		return nil, err
	}
	l, err := sites.Fichiers(ctx, d, site)
	if err != nil {
		return nil, err
	}
	x := []fileItem{}
	for _, f := range l {
		x = append(x, toFile(f))
	}
	return map[string]any{"files": x}, nil
}

// fileItem is a site file as a model reads it.
type fileItem struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Folder  string `json:"folder,omitempty"`
	Size    int64  `json:"size"`
	AddedAt string `json:"added_at,omitempty"`
}

func toFile(f sites.Fichier) fileItem {
	le := ""
	if f.Le > 0 {
		le = time.Unix(f.Le, 0).UTC().Format(time.RFC3339)
	}
	return fileItem{f.ID, f.Nom, f.Dossier, f.Taille, le}
}

// journalEcrire records a tool call in the audit journal.
func journalEcrire(ctx context.Context, d *app.Deps, u *app.Utilisateur, detail string) error {
	return journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.mcp_tool_called", detail)
}
