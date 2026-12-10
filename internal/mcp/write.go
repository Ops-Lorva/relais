package mcp

// The tools that write a site's documentation. Each one checks the site
// as the read tools do, then the right of the matching page
// (site.documenter; for files, fichiers.site on a site the account can
// act on), and goes through the functions of that page: same validation,
// same journal entries. No tool deletes anything, and a credential is
// only referenced by its id: none sets or returns a value.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/bibliotheque"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/sites"
)

// maxFileSize bounds the decoded content of an uploaded file.
const maxFileSize = 512 << 10

// writeResult is the result of a write tool: what the model reads, and the
// target written to the journal (never the arguments: a file's content
// stays out of it).
type writeResult struct {
	result any
	target string
}

const (
	errRack       = errOutil("rack not found")
	errNothing    = errOutil("invalid arguments: nothing to update")
	errElevation  = errOutil("refused: the configs folder holds sensitive files and requires a session elevation (second factor), which an API key cannot give; upload it from the hub")
	errFileExists = errOutil("a file with this name already exists in this folder")
	errFileName   = errOutil("invalid arguments: invalid file name")
)

// Sides of a port, as a model names them.
var sides = map[string]string{"front": docsite.FaceAvant, "rear": docsite.FaceArriere}

// Port modes, as a model names them.
var portModes = map[string]string{"access": "acces", "trunk": "trunk", "": ""}

func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func boundedInt(description string, min, max int) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": description}
}

func enumOf(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": description}
}

// networkProperties: the fields of a network, for creation and update.
func networkProperties(extra map[string]any) map[string]any {
	p := map[string]any{"site_id": proprieteSite,
		"name":       str("Network name."),
		"vlan":       boundedInt("VLAN id, 0 for none.", 0, 4094),
		"subnet":     str("IPv4 or IPv6 subnet with its prefix length, like 192.0.2.0/24; empty for none."),
		"gateway":    str("Gateway address, in the subnet; empty for none."),
		"dhcp_start": str("First address of the DHCP range; empty, with dhcp_end, for none."),
		"dhcp_end":   str("Last address of the DHCP range."),
		"note":       str("Free note."),
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

var surveyProperty = map[string]any{"type": "object", "additionalProperties": false,
	"description": "Nightly survey of the network: the discovery scan of its subnet (IPv4, a /22 at most) by a box of the site, every night at time in the hub's time zone. A missed night (box offline or busy, hub stopped) is skipped, not caught up.",
	"properties": map[string]any{
		"time":   str("Time, HH:MM; empty for never."),
		"box_id": entierPositif("Box of the site that runs it (get_site_overview); a lite box only if it announces the scan."),
	}}

var interfacesProperty = map[string]any{"type": "array", "maxItems": 64, "description": "Logical interfaces (VLAN interface, router leg), each with a name and an address.",
	"items": schema(map[string]any{"name": str("Interface name, like Vlan10."), "label": str("Free label."), "address": str("IP address.")})}

// equipmentProperties: the fields of the equipment sheet.
func equipmentProperties(extra map[string]any) map[string]any {
	p := map[string]any{"site_id": proprieteSite,
		"name":          str("Equipment name."),
		"type":          map[string]any{"type": "string", "enum": typesListe(), "description": "Equipment type."},
		"brand":         str("Brand."),
		"model":         str("Model. A model of the hub's catalogue (followed brands) also sets the brand, the port count and the port connectors; ports already documented beyond those of the model stay."),
		"serial":        str("Serial number."),
		"mac":           str("MAC address."),
		"note":          str("Free note."),
		"port_count":    boundedInt("Number of ports. Lowering it unplugs and clears the ports that disappear. A modular patch panel's is set by its slots.", 0, docsite.PortsMax),
		"slots":         slotsProperty,
		"credential_id": map[string]any{"type": "integer", "minimum": 0, "description": "Id of a credential of the site to attach (as credential_id of get_equipment), 0 to detach. Its values are never readable here."},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

var equipmentIDProperty = entierPositif("Equipment id, as returned by list_equipment.")

var portProperty = entierPositif("Port number, from 1 to the equipment's port_count.")

var portNameProperty = str("Port name of a modular patch panel, like D-07 (name of get_equipment), instead of the number.")

var slotsProperty = map[string]any{"type": "array", "maxItems": 48,
	"description": "Patch panels only: the slots of a modular panel, in order, replacing the whole list. Each slot is empty (port_count 0) or holds one cassette; the panel's ports are those of its cassettes, named <slot>-<n> (A-1, D-07). A slot keeps its ports and cables when it keeps its name or gives it as previous_name; the ports of a removed or shrunk cassette are unplugged on both ends. [] makes the panel flat again, without ports; a flat panel's ports keep their numbers when it gets its first slots.",
	"items": schema(map[string]any{
		"name":          str("Slot name, like A; unique on the panel, 16 characters at most."),
		"previous_name": str("Current name of a renamed slot."),
		"port_count":    boundedInt("Ports of the slot's cassette, 0 for an empty slot.", 0, docsite.PortsMax),
		"medium":        enumOf("Medium of the cassette's ports; default rj45.", "rj45", "fibre-simplex", "fibre-duplex", ""),
		"destination":   str("Where the cassette's cable goes, like a room; 80 characters at most.")}, "name")}

var sideProperty = enumOf("Side of the port: rear only exists on a patch panel. Default: front.", "front", "rear")

// writeCatalogue: the write tools, after the read tools in tools/list.
var writeCatalogue = []outil{
	{Name: "create_network", Title: "Create network", writes: true, repeatable: true,
		Description: "Document a new network of a site. Returns it as get_network does.",
		InputSchema: schema(networkProperties(nil), "site_id", "name"), faire: createNetwork},
	{Name: "update_network", Title: "Update network", writes: true,
		Description: "Change fields of a documented network; omitted fields stay as they are, an empty string clears one. automatic_survey sets its nightly survey, which only refreshes the addresses seen (no record is created, no port scan); it requires the outils.lancer right, the other fields site.documenter. Returns the network as get_network does.",
		InputSchema: schema(networkProperties(map[string]any{"network_id": entierPositif("Network id, as returned by list_networks."), "automatic_survey": surveyProperty}), "site_id", "network_id"),
		faire:       updateNetwork},
	{Name: "create_equipment", Title: "Create equipment", writes: true, repeatable: true,
		Description: "Document a new piece of equipment of a site. Its address becomes its primary line: the port of a single-port device (camera, access point), otherwise an interface. A patch panel given slots is modular. Returns it as get_equipment does.",
		InputSchema: schema(equipmentProperties(map[string]any{"address": str("Primary IP address."), "interfaces": interfacesProperty}), "site_id", "name", "type"),
		faire:       createEquipment},
	{Name: "update_equipment", Title: "Update equipment", writes: true,
		Description: "Change fields of a documented piece of equipment, the slots of a patch panel, or its place in a rack; omitted fields stay as they are. Addresses and interfaces are changed with update_ports. Returns it as get_equipment does.",
		InputSchema: schema(equipmentProperties(map[string]any{"equipment_id": equipmentIDProperty,
			"rack_id":    map[string]any{"type": "integer", "minimum": 0, "description": "Rack of the site to place the equipment in (list_racks), 0 to take it out of its rack. Omitted with position_u: its current rack."},
			"position_u": boundedInt("Bottom unit of the equipment in the rack.", 1, 60),
			"height_u":   boundedInt("Units the equipment occupies; default: its current height.", 1, 60)}), "site_id", "equipment_id"),
		faire: updateEquipment},
	{Name: "update_ports", Title: "Update ports", writes: true,
		Description: "Document ports of one piece of equipment, in one batch: label, mode, native and tagged networks, connector, patch panel medium, address. A port is given by its number or, on a modular patch panel, its name. Omitted fields of a port stay as they are; other ports and cables are kept. The ports of a modular panel take their cassette's medium. Optionally replace the equipment's interfaces and choose its primary address. Cables are set with link_ports. Returns the equipment as get_equipment does.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite, "equipment_id": equipmentIDProperty,
			"ports": map[string]any{"type": "array", "maxItems": docsite.PortsMax, "description": "Ports to change.",
				"items": schema(map[string]any{"number": portProperty, "name": portNameProperty,
					"label":              str("Port label; empty to clear."),
					"mode":               enumOf("Switching mode; empty to clear.", "access", "trunk", ""),
					"native_network_id":  map[string]any{"type": "integer", "minimum": 0, "description": "Untagged (access or native) network of the site, 0 for none."},
					"tagged_network_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "description": "Tagged networks of the site; [] to clear."},
					"connector":          enumOf("Connector; empty to clear. Not on a patch panel.", "rj45", "sfp", ""),
					"medium":             enumOf("Medium of a patch panel port.", "rj45", "fibre-simplex", "fibre-duplex", ""),
					"address":            str("IP address held by the port; empty to clear. Not on a patch panel.")})},
			"interfaces":      interfacesProperty,
			"primary_address": str("The equipment's primary address: one of its interface or port addresses.")}, "site_id", "equipment_id"),
		faire: updatePorts},
	{Name: "link_ports", Title: "Link ports", writes: true,
		Description: "Document a cable from a port of a piece of equipment to a port of another equipment of the site (both ends are recorded), or to a free text such as an ISP line. Ports are given by number or, on a modular patch panel, by name. Whatever either port was linked to before is unplugged. Returns the equipment as get_equipment does.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite, "equipment_id": equipmentIDProperty, "port": portProperty, "port_name": portNameProperty, "side": sideProperty,
			"to_equipment_id": entierPositif("Equipment at the other end."),
			"to_port":         entierPositif("Port at the other end."),
			"to_port_name":    str("Port name at the other end, on a modular patch panel, instead of to_port."),
			"to_side":         sideProperty,
			"to_text":         str("Free text for an end that is not documented equipment, instead of to_equipment_id.")}, "site_id", "equipment_id"),
		faire: linkPorts},
	{Name: "unlink_ports", Title: "Unlink port", writes: true, destructive: true,
		Description: "Remove the cable documented on a side of a port, on both ends. Returns the equipment as get_equipment does.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite, "equipment_id": equipmentIDProperty, "port": portProperty, "port_name": portNameProperty, "side": sideProperty}, "site_id", "equipment_id"),
		faire:       unlinkPort},
	{Name: "upload_file", Title: "Upload file", writes: true, repeatable: true,
		Description: "Store a file for a site, 512 KiB at most: text in content, or binary in content_base64. The configs folder needs a session elevation and is refused here. Returns the file as list_files does.",
		InputSchema: schema(map[string]any{"site_id": proprieteSite,
			"name":           str("File name."),
			"folder":         enumOf("results (the site's root, default) or plans.", "results", "plans", "configs"),
			"content":        str("Text content."),
			"content_base64": str("Binary content, base64 encoded.")}, "site_id", "name"),
		faire: uploadFile},
}

// checkDocumentRight checks the site and the right to document it.
func checkDocumentRight(ctx context.Context, d *app.Deps, u *app.Utilisateur, site *int64) error {
	if _, err := siteVu(ctx, d, u, site); err != nil {
		return err
	}
	if !u.Peut(droits.SiteDocumenter) {
		return errOutil("forbidden: requires the " + droits.SiteDocumenter + " right")
	}
	return nil
}

// inputError turns an input refused by the documentation into a tool error, in
// the request's language (English).
func inputError(ctx context.Context, err error) error {
	var refused docsite.ErrSaisie
	if errors.As(err, &refused) {
		return errOutil("invalid input: " + i18n.TC(ctx, refused.Cle))
	}
	return err
}

// networkFields are the fields of a network given by the model.
type networkFields struct {
	Name      *string `json:"name"`
	VLAN      *int    `json:"vlan"`
	Subnet    *string `json:"subnet"`
	Gateway   *string `json:"gateway"`
	DHCPStart *string `json:"dhcp_start"`
	DHCPEnd   *string `json:"dhcp_end"`
	Note      *string `json:"note"`
}

// apply copies the given fields into r; false if none is given.
func (c networkFields) apply(r *docsite.Reseau) bool {
	n := 0
	for _, x := range []struct {
		v *string
		c *string
	}{{c.Name, &r.Nom}, {c.Subnet, &r.SousReseau}, {c.Gateway, &r.Passerelle}, {c.DHCPStart, &r.DHCPDebut}, {c.DHCPEnd, &r.DHCPFin}, {c.Note, &r.Note}} {
		if x.v != nil {
			*x.c = *x.v
			n++
		}
	}
	if c.VLAN != nil {
		r.VLAN = *c.VLAN
		n++
	}
	return n > 0
}

func createNetwork(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID *int64 `json:"site_id"`
		networkFields
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	if err := checkDocumentRight(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	var r docsite.Reseau
	a.apply(&r)
	return saveNetwork(ctx, d, u, *a.SiteID, r)
}

func updateNetwork(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID    *int64 `json:"site_id"`
		NetworkID *int64 `json:"network_id"`
		networkFields
		Survey *surveyInput `json:"automatic_survey"`
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	if a.Survey == nil {
		if err := checkDocumentRight(ctx, d, u, a.SiteID); err != nil {
			return nil, err
		}
	} else if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	if a.NetworkID == nil {
		return nil, errOutil("invalid arguments: network_id is required")
	}
	r, err := docsite.LireReseau(ctx, d, *a.SiteID, *a.NetworkID)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return nil, errReseau
	}
	if err != nil {
		return nil, err
	}
	fields := a.apply(&r)
	if a.Survey == nil {
		if !fields {
			return nil, errNothing
		}
		return saveNetwork(ctx, d, u, *a.SiteID, r)
	}
	// The nightly survey: the right to launch one by hand; the other
	// fields: the right to document.
	if fields && !u.Peut(droits.SiteDocumenter) {
		return nil, errOutil("forbidden: requires the " + droits.SiteDocumenter + " right")
	}
	if !u.Peut(droits.OutilsLancer) {
		return nil, errOutil("forbidden: requires the " + droits.OutilsLancer + " right")
	}
	sched := docsite.SurveySchedule{Time: a.Survey.Time, BoxID: a.Survey.BoxID}
	if err := docsite.CheckSurveySchedule(ctx, d, *a.SiteID, r, sched); err != nil {
		return nil, inputError(ctx, err)
	}
	if fields {
		if _, err := docsite.SaveNetwork(ctx, d, u, *a.SiteID, r); err != nil {
			if errors.Is(err, docsite.ErrIntrouvable) {
				return nil, errReseau
			}
			return nil, inputError(ctx, err)
		}
	}
	if err := docsite.SaveSurveySchedule(ctx, d, u, *a.SiteID, r, sched); err != nil {
		if errors.Is(err, docsite.ErrIntrouvable) {
			return nil, errReseau
		}
		return nil, inputError(ctx, err)
	}
	res, err := networkDetail(ctx, d, *a.SiteID, r.ID)
	if err != nil {
		return nil, err
	}
	return writeResult{res, fmt.Sprintf("site %d network %d (%s)", *a.SiteID, r.ID, strings.TrimSpace(r.Nom))}, nil
}

// surveyInput is the nightly survey given by the model.
type surveyInput struct {
	Time  string `json:"time"`
	BoxID int64  `json:"box_id"`
}

func saveNetwork(ctx context.Context, d *app.Deps, u *app.Utilisateur, site int64, r docsite.Reseau) (any, error) {
	id, err := docsite.SaveNetwork(ctx, d, u, site, r)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return nil, errReseau
	}
	if err != nil {
		return nil, inputError(ctx, err)
	}
	res, err := networkDetail(ctx, d, site, id)
	if err != nil {
		return nil, err
	}
	return writeResult{res, fmt.Sprintf("site %d network %d (%s)", site, id, strings.TrimSpace(r.Nom))}, nil
}

// formChoice returns the form choice of a type as a model names it.
func formChoice(t string) (string, bool) {
	for choice, name := range typesEquipement {
		if name == t && slices.Contains(docsite.TypesFormulaire, choice) {
			return choice, true
		}
	}
	return "", false
}

// equipmentFields are the fields of the equipment sheet given by the
// model.
type equipmentFields struct {
	Name         *string    `json:"name"`
	Type         *string    `json:"type"`
	Brand        *string    `json:"brand"`
	Model        *string    `json:"model"`
	Serial       *string    `json:"serial"`
	MAC          *string    `json:"mac"`
	Note         *string    `json:"note"`
	PortCount    *int       `json:"port_count"`
	CredentialID *int64     `json:"credential_id"`
	Slots        *[]slotArg `json:"slots"`
}

// slotArg is a slot of a patch panel given by the model.
type slotArg struct {
	Name         string  `json:"name"`
	PreviousName *string `json:"previous_name"`
	PortCount    int     `json:"port_count"`
	Medium       string  `json:"medium"`
	Destination  string  `json:"destination"`
}

// toSlots returns the slots given for panel e: a slot that names a
// current one, by previous_name or failing that by its name, is that one.
func toSlots(e docsite.Equipement, l []slotArg) ([]docsite.Slot, error) {
	x := []docsite.Slot{}
	for _, a := range l {
		s := docsite.Slot{Name: a.Name, Ports: a.PortCount, Medium: a.Medium, Destination: a.Destination}
		current := strings.TrimSpace(a.Name)
		if a.PreviousName != nil {
			current = strings.TrimSpace(*a.PreviousName)
		}
		k := slices.IndexFunc(e.Slots, func(y docsite.Slot) bool { return strings.EqualFold(y.Name, current) })
		switch {
		case k >= 0:
			s.ID = e.Slots[k].ID
		case a.PreviousName != nil:
			return nil, errOutil("invalid arguments: no slot named " + current)
		}
		x = append(x, s)
	}
	return x, nil
}

// saveSlots writes the slots given, if any, to device id.
func saveSlots(ctx context.Context, d *app.Deps, u *app.Utilisateur, site, id int64, l *[]slotArg) error {
	if l == nil {
		return nil
	}
	e, err := docsite.LireEquipement(ctx, d, site, id)
	if err != nil {
		return err
	}
	if e.Type != "panneau" {
		return errOutil("invalid arguments: slots are for a patch panel")
	}
	slots, err := toSlots(e, *l)
	if err != nil {
		return err
	}
	if err := docsite.SaveSlots(ctx, d, u, site, e, slots); err != nil {
		return inputError(ctx, err)
	}
	return nil
}

// apply copies the given fields into e; returns how many there are.
func (c equipmentFields) apply(e *docsite.Equipement) (int, error) {
	n := 0
	if c.Type != nil {
		choice, ok := formChoice(*c.Type)
		if !ok {
			return 0, errOutil("invalid arguments: unknown type " + *c.Type)
		}
		e.Type, e.Support = docsite.TypeEtSupport(choice)
		e.Variante = docsite.VarianteDuChoix(choice)
		n++
	}
	for _, x := range []struct {
		v *string
		c *string
	}{{c.Name, &e.Nom}, {c.Brand, &e.Marque}, {c.Model, &e.Modele}, {c.Serial, &e.NumeroSerie}, {c.MAC, &e.MAC}, {c.Note, &e.Note}} {
		if x.v != nil {
			*x.c = *x.v
			n++
		}
	}
	if c.PortCount != nil {
		e.Ports = *c.PortCount
		n++
	}
	if c.CredentialID != nil {
		e.IdentifiantID = *c.CredentialID
		n++
	}
	return n, nil
}

// interfaceArg is a logical interface given by the model.
type interfaceArg struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Address string `json:"address"`
}

func toInterfaces(l []interfaceArg) []docsite.Interface {
	x := []docsite.Interface{}
	for _, i := range l {
		x = append(x, docsite.Interface{Nom: i.Name, Libelle: i.Label, Adresse: i.Address})
	}
	return x
}

func createEquipment(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID     *int64         `json:"site_id"`
		Address    *string        `json:"address"`
		Interfaces []interfaceArg `json:"interfaces"`
		equipmentFields
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	if err := checkDocumentRight(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	if a.Type == nil {
		return nil, errOutil("invalid arguments: type is required")
	}
	var e docsite.Equipement
	if _, err := a.apply(&e); err != nil {
		return nil, err
	}
	if a.Address != nil {
		e.Adresse = *a.Address
	}
	e.Interfaces = toInterfaces(a.Interfaces)
	if a.Slots != nil && e.Type != "panneau" {
		return nil, errOutil("invalid arguments: slots are for a patch panel")
	}
	id, err := docsite.SaveEquipment(ctx, d, u, *a.SiteID, e, a.PortCount != nil)
	if err != nil {
		return nil, inputError(ctx, err)
	}
	if err := saveSlots(ctx, d, u, *a.SiteID, id, a.Slots); err != nil {
		var refusal errOutil
		if errors.As(err, &refusal) {
			err = errOutil(fmt.Sprintf("equipment %d created, slots refused: %s", id, refusal))
		}
		return nil, err
	}
	return equipmentResult(ctx, d, *a.SiteID, id, "")
}

func updateEquipment(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID      *int64 `json:"site_id"`
		EquipmentID *int64 `json:"equipment_id"`
		RackID      *int64 `json:"rack_id"`
		PositionU   *int   `json:"position_u"`
		HeightU     *int   `json:"height_u"`
		equipmentFields
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	e, err := equipmentToDocument(ctx, d, u, a.SiteID, a.EquipmentID)
	if err != nil {
		return nil, err
	}
	site := *a.SiteID
	n, err := a.apply(&e)
	if err != nil {
		return nil, err
	}
	// The rack: the one given, or the current one for a position alone.
	placement := a.RackID != nil || a.PositionU != nil || a.HeightU != nil
	rack := e.BaieID
	if a.RackID != nil {
		rack = *a.RackID
	}
	switch {
	case !placement && n == 0 && a.Slots == nil:
		return nil, errNothing
	case a.Slots != nil && e.Type != "panneau":
		return nil, errOutil("invalid arguments: slots are for a patch panel")
	case placement && rack == 0 && (a.PositionU != nil || a.HeightU != nil):
		return nil, errOutil("invalid arguments: rack_id is required to place equipment that is in no rack")
	case placement && rack != 0 && rack != e.BaieID && a.PositionU == nil:
		return nil, errOutil("invalid arguments: position_u is required to place equipment in a rack")
	}
	if n > 0 {
		if _, err := docsite.SaveEquipment(ctx, d, u, site, e, a.PortCount != nil); err != nil {
			return nil, inputError(ctx, err)
		}
	}
	if err := saveSlots(ctx, d, u, site, e.ID, a.Slots); err != nil {
		var refusal errOutil
		if n > 0 && errors.As(err, &refusal) {
			err = errOutil("equipment fields saved, slots refused: " + string(refusal))
		}
		return nil, err
	}
	if placement {
		if err := placeEquipment(ctx, d, u, site, e.ID, rack, a.PositionU, a.HeightU); err != nil {
			var refusal errOutil
			if n > 0 && errors.As(err, &refusal) {
				err = errOutil("equipment fields saved, rack placement refused: " + string(refusal))
			}
			return nil, err
		}
	}
	return equipmentResult(ctx, d, site, e.ID, "")
}

// placeEquipment puts device id into the given rack (0: out of any rack).
func placeEquipment(ctx context.Context, d *app.Deps, u *app.Utilisateur, site, id, rack int64, position, height *int) error {
	e, err := docsite.LireEquipement(ctx, d, site, id)
	if err != nil {
		return err
	}
	if rack == 0 {
		return docsite.TakeOutOfRack(ctx, d, u, site, e)
	}
	p, h := e.PositionU, max(e.HauteurU, 1)
	if position != nil {
		p = *position
	}
	if height != nil {
		h = *height
	}
	err = docsite.PlaceInRack(ctx, d, u, site, rack, e.ID, p, h)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return errRack
	}
	return inputError(ctx, err)
}

// equipmentToDocument checks the site, the right to document it and the
// device; returns the device.
func equipmentToDocument(ctx context.Context, d *app.Deps, u *app.Utilisateur, site, id *int64) (docsite.Equipement, error) {
	if err := checkDocumentRight(ctx, d, u, site); err != nil {
		return docsite.Equipement{}, err
	}
	if id == nil {
		return docsite.Equipement{}, errOutil("invalid arguments: equipment_id is required")
	}
	e, err := docsite.LireEquipement(ctx, d, *site, *id)
	if errors.Is(err, docsite.ErrIntrouvable) {
		return e, errEquipement
	}
	return e, err
}

// equipmentResult returns device id as get_equipment does, with the
// journal's target.
func equipmentResult(ctx context.Context, d *app.Deps, site, id int64, detail string) (any, error) {
	res, err := equipmentDetail(ctx, d, site, id)
	if err != nil {
		return nil, err
	}
	e, err := docsite.LireEquipement(ctx, d, site, id)
	if err != nil {
		return nil, err
	}
	target := fmt.Sprintf("site %d equipment %d", site, id)
	if detail != "" {
		target += " " + detail
	}
	return writeResult{res, target + " (" + e.Nom + ")"}, nil
}

// currentPorts returns the "Ports et interfaces" list of device e as it is,
// for the ports form's write.
func currentPorts(ctx context.Context, d *app.Deps, e docsite.Equipement) (docsite.SaisiePorts, error) {
	ports, err := docsite.PortsDe(ctx, d, e)
	return docsite.SaisiePorts{Interfaces: e.Interfaces, Ports: ports, Principale: e.Adresse}, err
}

// portArg is the change of a port given by the model.
type portArg struct {
	Number           *int     `json:"number"`
	Name             *string  `json:"name"`
	Label            *string  `json:"label"`
	Mode             *string  `json:"mode"`
	NativeNetworkID  *int64   `json:"native_network_id"`
	TaggedNetworkIDs *[]int64 `json:"tagged_network_ids"`
	Connector        *string  `json:"connector"`
	Medium           *string  `json:"medium"`
	Address          *string  `json:"address"`
}

// checkPort checks port number n, or the port named name, of device e.
func checkPort(e docsite.Equipement, n *int, name *string) (int, error) {
	if name != nil {
		if n != nil {
			return 0, errOutil("invalid arguments: give a port's number or its name, not both")
		}
		k := e.PortNumber(*name)
		if k == 0 || !e.Modular() {
			return 0, errOutil("invalid arguments: " + e.Nom + " has no port named " + strings.TrimSpace(*name))
		}
		return k, nil
	}
	if n == nil {
		return 0, errOutil("invalid arguments: port number is required")
	}
	if *n < 1 || *n > e.Ports {
		return 0, errOutil("invalid arguments: port " + strconv.Itoa(*n) + " does not exist (port_count " + strconv.Itoa(e.Ports) + ")")
	}
	return *n, nil
}

func updatePorts(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID         *int64          `json:"site_id"`
		EquipmentID    *int64          `json:"equipment_id"`
		Ports          []portArg       `json:"ports"`
		Interfaces     *[]interfaceArg `json:"interfaces"`
		PrimaryAddress *string         `json:"primary_address"`
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	e, err := equipmentToDocument(ctx, d, u, a.SiteID, a.EquipmentID)
	if err != nil {
		return nil, err
	}
	if len(a.Ports) == 0 && a.Interfaces == nil && a.PrimaryAddress == nil {
		return nil, errNothing
	}
	x, err := currentPorts(ctx, d, e)
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	for _, c := range a.Ports {
		n, err := checkPort(e, c.Number, c.Name)
		if err != nil {
			return nil, err
		}
		if seen[n] {
			return nil, errOutil("invalid arguments: port " + strconv.Itoa(n) + " given twice")
		}
		seen[n] = true
		p := &x.Ports[n-1]
		if c.Mode != nil {
			m, ok := portModes[*c.Mode]
			if !ok {
				return nil, errOutil("invalid arguments: unknown mode " + *c.Mode)
			}
			p.Mode = m
		}
		for _, f := range []struct {
			v *string
			c *string
		}{{c.Label, &p.Libelle}, {c.Connector, &p.Connecteur}, {c.Medium, &p.Support}, {c.Address, &p.Adresse}} {
			if f.v != nil {
				*f.c = *f.v
			}
		}
		if c.NativeNetworkID != nil {
			p.ReseauID = *c.NativeNetworkID
		}
		if c.TaggedNetworkIDs != nil {
			p.Tagues = *c.TaggedNetworkIDs
		}
	}
	if a.Interfaces != nil {
		x.Interfaces = toInterfaces(*a.Interfaces)
	}
	if a.PrimaryAddress != nil {
		x.Principale = *a.PrimaryAddress
	}
	if err := docsite.SavePorts(ctx, d, u, *a.SiteID, e, x); err != nil {
		return nil, inputError(ctx, err)
	}
	return equipmentResult(ctx, d, *a.SiteID, e.ID, "")
}

// sideOf reads the side of a port of device e (default: front).
func sideOf(e docsite.Equipement, side *string) (string, error) {
	name := "front"
	if side != nil {
		name = *side
	}
	f, ok := sides[name]
	if !ok {
		return "", errOutil("invalid arguments: unknown side " + name)
	}
	if !slices.Contains(docsite.Faces(e.Type), f) {
		return "", errOutil("invalid arguments: " + e.Nom + " has no " + name + " side")
	}
	return f, nil
}

// linkOf returns the link of side face of port p.
func linkOf(p *docsite.Port, face string) *docsite.Lien {
	if face == docsite.FaceArriere {
		return &p.Arriere
	}
	return &p.Avant
}

func linkPorts(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID        *int64  `json:"site_id"`
		EquipmentID   *int64  `json:"equipment_id"`
		Port          *int    `json:"port"`
		PortName      *string `json:"port_name"`
		Side          *string `json:"side"`
		ToEquipmentID *int64  `json:"to_equipment_id"`
		ToPort        *int    `json:"to_port"`
		ToPortName    *string `json:"to_port_name"`
		ToSide        *string `json:"to_side"`
		ToText        *string `json:"to_text"`
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	e, err := equipmentToDocument(ctx, d, u, a.SiteID, a.EquipmentID)
	if err != nil {
		return nil, err
	}
	n, err := checkPort(e, a.Port, a.PortName)
	if err != nil {
		return nil, err
	}
	face, err := sideOf(e, a.Side)
	if err != nil {
		return nil, err
	}
	var l docsite.Lien
	var to string
	switch {
	case (a.ToEquipmentID == nil) == (a.ToText == nil):
		return nil, errOutil("invalid arguments: give either to_equipment_id and to_port, or to_text")
	case a.ToText != nil:
		l.Texte = strings.TrimSpace(*a.ToText)
		if l.Texte == "" {
			return nil, errOutil("invalid arguments: to_text is empty")
		}
		to = strconv.Quote(l.Texte)
	default:
		if (a.ToPort == nil) == (a.ToPortName == nil) || (a.ToSide != nil && sides[*a.ToSide] == "") {
			return nil, errOutil("invalid arguments: to_port or to_port_name is required, to_side is front or rear")
		}
		l.ID, l.Face = *a.ToEquipmentID, docsite.FaceAvant
		if a.ToPort != nil {
			l.Port = *a.ToPort
		} else {
			other, err := docsite.LireEquipement(ctx, d, *a.SiteID, l.ID)
			if errors.Is(err, docsite.ErrIntrouvable) {
				return nil, errEquipement
			}
			if err != nil {
				return nil, err
			}
			if l.Port, err = checkPort(other, nil, a.ToPortName); err != nil {
				return nil, err
			}
		}
		if a.ToSide != nil {
			l.Face = sides[*a.ToSide]
		}
		to = fmt.Sprintf("equipment %d port %d", l.ID, l.Port)
		if l.Face == docsite.FaceArriere {
			to += " rear"
		}
	}
	x, err := currentPorts(ctx, d, e)
	if err != nil {
		return nil, err
	}
	*linkOf(&x.Ports[n-1], face) = l
	if err := docsite.SavePorts(ctx, d, u, *a.SiteID, e, x); err != nil {
		return nil, inputError(ctx, err)
	}
	return equipmentResult(ctx, d, *a.SiteID, e.ID, portSide(n, face)+" to "+to)
}

// portSide names a side of a port for the journal.
func portSide(n int, face string) string {
	s := "port " + strconv.Itoa(n)
	if face == docsite.FaceArriere {
		s += " rear"
	}
	return s
}

func unlinkPort(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID      *int64  `json:"site_id"`
		EquipmentID *int64  `json:"equipment_id"`
		Port        *int    `json:"port"`
		PortName    *string `json:"port_name"`
		Side        *string `json:"side"`
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	e, err := equipmentToDocument(ctx, d, u, a.SiteID, a.EquipmentID)
	if err != nil {
		return nil, err
	}
	n, err := checkPort(e, a.Port, a.PortName)
	if err != nil {
		return nil, err
	}
	face, err := sideOf(e, a.Side)
	if err != nil {
		return nil, err
	}
	x, err := currentPorts(ctx, d, e)
	if err != nil {
		return nil, err
	}
	*linkOf(&x.Ports[n-1], face) = docsite.Lien{}
	if err := docsite.SavePorts(ctx, d, u, *a.SiteID, e, x); err != nil {
		return nil, inputError(ctx, err)
	}
	return equipmentResult(ctx, d, *a.SiteID, e.ID, portSide(n, face))
}

// fileFolders: the folders of a site as a model names them, and as
// the upload form posts them.
var fileFolders = map[string]string{"": "", "results": "", "plans": "plans", "configs": "configs"}

func uploadFile(ctx context.Context, d *app.Deps, u *app.Utilisateur, raw json.RawMessage) (any, error) {
	var a struct {
		SiteID        *int64  `json:"site_id"`
		Name          *string `json:"name"`
		Folder        *string `json:"folder"`
		Content       *string `json:"content"`
		ContentBase64 *string `json:"content_base64"`
	}
	if err := lireArguments(raw, &a); err != nil {
		return nil, err
	}
	if _, err := siteVu(ctx, d, u, a.SiteID); err != nil {
		return nil, err
	}
	site := *a.SiteID
	if !sites.CanUploadFiles(u, site) {
		return nil, errOutil("forbidden: requires the " + droits.FichiersSite + " right on this site")
	}
	if a.Name == nil {
		return nil, errOutil("invalid arguments: name is required")
	}
	folder := ""
	if a.Folder != nil {
		var ok bool
		if folder, ok = fileFolders[*a.Folder]; !ok {
			return nil, errOutil("invalid arguments: unknown folder " + *a.Folder)
		}
	}
	var content []byte
	switch {
	case (a.Content == nil) == (a.ContentBase64 == nil):
		return nil, errOutil("invalid arguments: give either content or content_base64")
	case a.Content != nil:
		content = []byte(*a.Content)
	default:
		var err error
		if content, err = base64.StdEncoding.DecodeString(*a.ContentBase64); err != nil {
			return nil, errOutil("invalid arguments: content_base64 is not base64")
		}
	}
	if len(content) > maxFileSize {
		return nil, errOutil("invalid arguments: a file of 512 KiB at most")
	}
	id, err := sites.AddFile(ctx, d, u, site, folder, *a.Name, bytes.NewReader(content))
	switch {
	case errors.Is(err, sites.ErrElevationRequired):
		return nil, errElevation
	case bibliotheque.EstDoublon(err):
		return nil, errFileExists
	case bibliotheque.IsInvalidName(err):
		return nil, errFileName
	case err != nil:
		return nil, err
	}
	l, err := sites.Fichiers(ctx, d, site)
	if err != nil {
		return nil, err
	}
	k := slices.IndexFunc(l, func(f sites.Fichier) bool { return f.ID == id })
	if k < 0 {
		return nil, errors.New("mcp: file stored but not listed")
	}
	return writeResult{toFile(l[k]), fmt.Sprintf("site %d file %d (%s)", site, id, l[k].Nom)}, nil
}
