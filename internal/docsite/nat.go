package docsite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/app"
)

// Kinds of NAT rule, in form order.
const (
	NATPortForward = "port-forward"
	NATOneToOne    = "one-to-one"
	NATOutbound    = "outbound"
)

var NATKinds = []string{NATPortForward, NATOneToOne, NATOutbound}

// NATProtocols: "any" is not offered for a port forward, whose ports
// need TCP or UDP.
var NATProtocols = []string{"tcp", "udp", "tcp-udp", "any"}

// natRulesMax bounds the rules of a device.
const natRulesMax = 256

// Lengths of a rule's fields, in characters. An address or a port longer
// than its bound is refused as invalid.
const (
	natNameMax    = 80
	natOutsideMax = 60
	natPortMax    = 16
	natAddressMax = 64
	natSourcesMax = 1024
	natNoteMax    = 2000
)

// CarriesNAT says whether the device documents NAT rules: a router or a
// firewall.
func (e Equipement) CarriesNAT() bool { return e.Type == "routeur" || e.Type == "pare-feu" }

// NATRule is a NAT rule documented on a router or firewall. Only the
// fields of its Kind are filled in (see validate). Target, TargetName:
// the site's device holding InternalAddress, resolved on read (zero:
// none).
type NATRule struct {
	ID, EquipmentID                             int64
	Name, Kind, Protocol, Outside               string
	ExternalPort, InternalAddress, InternalPort string
	AllowedSource                               string
	SourceNetwork, TranslatedAddress            string
	Enabled                                     bool
	Note                                        string
	Target                                      int64
	TargetName                                  string
}

// natChoice is an option of a rule's outside end: one of the firewall's
// lines.
type natChoice struct {
	Value, Label string
	Selected     bool
}

// OutsideChoices returns the values offered as a rule's outside end: the
// device's lines (interfaces, then ports' addresses), by address, by name
// for an interface without one. current, the rule's value: selected; the
// interface's name kept if the rule names it; first if no longer
// documented. Nil without any line: the field stays free.
func (e Equipement) OutsideChoices(current string) []natChoice {
	var l []natChoice
	add := func(name, address string) {
		c := natChoice{Value: cmp.Or(address, name), Label: name}
		switch {
		case name != "" && address != "":
			c.Label = name + " — " + address
		case name == "":
			c.Label = address
		}
		if current != "" && current == name {
			c.Value = name
		}
		if slices.ContainsFunc(l, func(x natChoice) bool { return x.Value == c.Value }) {
			return
		}
		c.Selected = current != "" && c.Value == current
		l = append(l, c)
	}
	for _, i := range e.Interfaces {
		add(i.Nom, i.Adresse)
	}
	for _, i := range e.AdressesPorts {
		add("", i.Adresse)
	}
	if e.Adresse != "" {
		add("", e.Adresse)
	}
	if len(l) > 0 && current != "" && !slices.ContainsFunc(l, func(x natChoice) bool { return x.Selected }) {
		l = append([]natChoice{{current, current, true}}, l...)
	}
	return l
}

// documentsOutside says whether value is one of the device's lines: an
// address it holds or an interface's name.
func (e Equipement) documentsOutside(value string) bool {
	return slices.Contains(e.Adresses(), value) || slices.ContainsFunc(e.Interfaces, func(i Interface) bool { return i.Nom != "" && i.Nom == value })
}

// PublicAddress returns a rule's outside end as an address: the address of
// the device's interface it names, if it has one; as is otherwise.
func (e Equipement) PublicAddress(outside string) string {
	if _, err := netip.ParseAddr(outside); err == nil {
		return outside
	}
	for _, i := range e.Interfaces {
		if i.Adresse != "" && strings.EqualFold(i.Nom, outside) {
			return i.Adresse
		}
	}
	return outside
}

// hostPort returns address a followed by port p, IPv6 in brackets.
func hostPort(a, p string) string {
	if p == "" {
		return a
	}
	if strings.Contains(a, ":") {
		a = "[" + a + "]"
	}
	return a + ":" + p
}

// Outer returns the rule's outside end as shown: interface or public
// address and external port; the source network of an outbound rule.
func (r NATRule) Outer() string {
	if r.Kind == NATOutbound {
		return r.SourceNetwork
	}
	return hostPort(r.Outside, r.ExternalPort)
}

// Inner returns the inside end: the internal address and port (the
// external one if not given); empty for an outbound rule, whose
// translated address is TranslatedAddress.
func (r NATRule) Inner() string {
	switch r.Kind {
	case NATPortForward:
		return hostPort(r.InternalAddress, cmp.Or(r.InternalPort, r.ExternalPort))
	case NATOneToOne:
		return r.InternalAddress
	}
	return ""
}

// Exposed returns what the rule opens from outside: "TCP/443" for a port
// forward, the public address for a 1:1 NAT.
func (r NATRule) Exposed() string {
	if r.Kind == NATOneToOne {
		return r.Outside
	}
	return ProtocolLabel(r.Protocol) + "/" + r.ExternalPort
}

// PortHint returns the internal port shown when none is given: the
// external port if valid (an input may not be), else an example.
func (r NATRule) PortHint() string {
	if p, ok := portRange(r.ExternalPort); ok && utf8.RuneCountInString(r.ExternalPort) <= natPortMax {
		return p.String()
	}
	return "443"
}

// ProtocolLabel returns the protocol as written in a rule: TCP, UDP,
// TCP+UDP; "any" is translated by the pages.
func ProtocolLabel(p string) string {
	return strings.ToUpper(strings.ReplaceAll(p, "-", "+"))
}

// ports is a port or a range of ports.
type ports struct{ first, last int }

func (p ports) String() string {
	if p.first == p.last {
		return strconv.Itoa(p.first)
	}
	return strconv.Itoa(p.first) + "-" + strconv.Itoa(p.last)
}

// portRange reads a port ("443") or a range ("8000-8010"), from 1 to
// 65535, in order.
func portRange(s string) (ports, bool) {
	a, b, isRange := strings.Cut(s, "-")
	n := func(x string) int {
		v, err := strconv.Atoi(strings.TrimSpace(x))
		if err != nil || v < 1 || v > 65535 {
			return 0
		}
		return v
	}
	p := ports{n(a), n(a)}
	if isRange {
		p.last = n(b)
	}
	return p, p.first != 0 && p.last != 0 && p.first <= p.last
}

// addressList reads addresses and subnets separated by commas or spaces;
// returns them normalized, separated by ", ".
func addressList(s string) (string, bool) {
	var l []string
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		v, ok := addressOrPrefix(x)
		if !ok {
			return "", false
		}
		if !slices.Contains(l, v) {
			l = append(l, v)
		}
	}
	return strings.Join(l, ", "), true
}

// addressOrPrefix normalizes an address or a subnet (its network address).
func addressOrPrefix(s string) (string, bool) {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.String(), true
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return "", false
	}
	return p.Masked().String(), true
}

// validate checks and normalizes the rule; the fields its kind does not
// use are emptied.
func (r *NATRule) validate() error {
	for _, c := range []*string{&r.Name, &r.Protocol, &r.Outside, &r.ExternalPort, &r.InternalAddress, &r.InternalPort,
		&r.AllowedSource, &r.SourceNetwork, &r.TranslatedAddress, &r.Note} {
		*c = strings.TrimSpace(*c)
	}
	long := func(s string, n int) bool { return utf8.RuneCountInString(s) > n }
	if r.Name == "" {
		return ErrSaisie{"sitedoc.error.name"}
	}
	if long(r.Name, natNameMax) {
		return ErrSaisie{"sitedoc.error.nat_name"}
	}
	if long(r.Note, natNoteMax) {
		return ErrSaisie{"sitedoc.error.nat_note"}
	}
	if !slices.Contains(NATKinds, r.Kind) {
		return ErrSaisie{"sitedoc.error.nat_kind"}
	}
	if r.Protocol == "" {
		r.Protocol = "any"
	}
	if !slices.Contains(NATProtocols, r.Protocol) {
		return ErrSaisie{"sitedoc.error.nat_protocol"}
	}
	if long(r.Outside, natOutsideMax) {
		return ErrSaisie{"sitedoc.error.nat_outside"}
	}
	if a, err := netip.ParseAddr(r.Outside); err == nil {
		r.Outside = a.String()
	}
	switch r.Kind {
	case NATPortForward:
		r.SourceNetwork, r.TranslatedAddress = "", ""
		if r.Protocol == "any" {
			return ErrSaisie{"sitedoc.error.nat_protocol"}
		}
		if r.Outside == "" {
			return ErrSaisie{"sitedoc.error.nat_outside"}
		}
		ext, ok := portRange(r.ExternalPort)
		if !ok || long(r.ExternalPort, natPortMax) {
			return ErrSaisie{"sitedoc.error.nat_port"}
		}
		r.ExternalPort = ext.String()
		if r.InternalPort != "" {
			in, ok := portRange(r.InternalPort)
			// A range is translated to a range of the same size.
			if !ok || long(r.InternalPort, natPortMax) || (in.first != in.last && in.last-in.first != ext.last-ext.first) {
				return ErrSaisie{"sitedoc.error.nat_port"}
			}
			r.InternalPort = in.String()
		}
	case NATOneToOne:
		r.SourceNetwork, r.TranslatedAddress, r.ExternalPort, r.InternalPort, r.Protocol = "", "", "", "", "any"
		if _, err := netip.ParseAddr(r.Outside); err != nil {
			return ErrSaisie{"sitedoc.error.nat_public"}
		}
	case NATOutbound:
		r.ExternalPort, r.InternalAddress, r.InternalPort, r.AllowedSource = "", "", "", ""
		v, ok := addressOrPrefix(r.SourceNetwork)
		if !ok || long(r.SourceNetwork, natAddressMax) {
			return ErrSaisie{"sitedoc.error.nat_network"}
		}
		r.SourceNetwork = v
		if r.TranslatedAddress != "" {
			a, err := netip.ParseAddr(r.TranslatedAddress)
			if err != nil || long(r.TranslatedAddress, natAddressMax) {
				return ErrSaisie{"sitedoc.error.address"}
			}
			r.TranslatedAddress = a.String()
		}
		return nil
	}
	a, err := netip.ParseAddr(r.InternalAddress)
	if err != nil || long(r.InternalAddress, natAddressMax) {
		return ErrSaisie{"sitedoc.error.nat_inside"}
	}
	r.InternalAddress = a.String()
	// The cap applies to the normalized list, the one that is stored and
	// shown again in the form: a stored rule must always save back unchanged.
	// The raw input gets a looser bound so parsing stays cheap.
	if long(r.AllowedSource, 4*natSourcesMax) {
		return ErrSaisie{"sitedoc.error.nat_source"}
	}
	v, ok := addressList(r.AllowedSource)
	if !ok || long(v, natSourcesMax) {
		return ErrSaisie{"sitedoc.error.nat_source"}
	}
	r.AllowedSource = v
	return nil
}

const selectNATRules = `SELECT n.id, n.equipment_id, n.name, n.kind, n.protocol, n.outside, n.external_port, n.internal_address, n.internal_port,
	n.allowed_source, n.source_network, n.translated_address, n.enabled, n.note
	FROM site_nat_rules n JOIN site_equipements e ON e.id = n.equipment_id AND e.retire_le IS NULL
	WHERE n.retired_at IS NULL AND e.site_id = ?`

// readNATRules returns the rules of the query, their target resolved
// among the site's devices l.
func readNATRules(ctx context.Context, d *app.Deps, l []Equipement, q string, args ...any) ([]NATRule, error) {
	rows, err := d.DB.QueryContext(ctx, q+` ORDER BY n.equipment_id, n.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var x []NATRule
	for rows.Next() {
		var r NATRule
		if err := rows.Scan(&r.ID, &r.EquipmentID, &r.Name, &r.Kind, &r.Protocol, &r.Outside, &r.ExternalPort, &r.InternalAddress, &r.InternalPort,
			&r.AllowedSource, &r.SourceNetwork, &r.TranslatedAddress, &r.Enabled, &r.Note); err != nil {
			return nil, err
		}
		if r.InternalAddress != "" {
			if k := slices.IndexFunc(l, func(e Equipement) bool { return slices.Contains(e.Adresses(), r.InternalAddress) }); k >= 0 {
				r.Target, r.TargetName = l[k].ID, l[k].Nom
			}
		}
		x = append(x, r)
	}
	return x, rows.Err()
}

// NATRules returns the rules of device e, in creation order; l: the
// site's devices, to resolve their targets.
func NATRules(ctx context.Context, d *app.Deps, e Equipement, l []Equipement) ([]NATRule, error) {
	return readNATRules(ctx, d, l, selectNATRules+` AND n.equipment_id = ?`, e.SiteID, e.ID)
}

// SiteNATRules returns the rules of the site's devices not removed, by
// device.
func SiteNATRules(ctx context.Context, d *app.Deps, siteID int64, l []Equipement) ([]NATRule, error) {
	return readNATRules(ctx, d, l, selectNATRules, siteID)
}

// Exposure is an enabled rule of another router or firewall of the site
// that leads to the device: By, its device; Address, its outside end as an
// address (see PublicAddress).
type Exposure struct {
	NATRule
	By      string
	Address string
}

// Public returns where the device is reached from outside: the public
// address and the external port of a port forward, the address of a 1:1
// NAT.
func (x Exposure) Public() string {
	if x.Kind == NATOneToOne {
		return x.Address
	}
	return hostPort(x.Address, x.ExternalPort)
}

// Exposures returns the enabled port forwards and 1:1 NAT rules of the
// site's other devices that lead to device e.
func Exposures(ctx context.Context, d *app.Deps, e Equipement, l []Equipement) ([]Exposure, error) {
	rules, err := SiteNATRules(ctx, d, e.SiteID, l)
	if err != nil {
		return nil, err
	}
	var x []Exposure
	for _, r := range rules {
		if r.Target != e.ID || r.EquipmentID == e.ID || !r.Enabled || r.Kind == NATOutbound {
			continue
		}
		by, address := "", r.Outside
		if k := slices.IndexFunc(l, func(a Equipement) bool { return a.ID == r.EquipmentID }); k >= 0 {
			by, address = l[k].Nom, l[k].PublicAddress(r.Outside)
		}
		x = append(x, Exposure{r, by, address})
	}
	return x, nil
}

// saveNATRule creates (zero ID) or modifies rule r of device e, a router
// or firewall of site s; returns its id. ErrIntrouvable for another
// device, a removed rule or another device's. The device's type and its
// rule count are checked in the transaction that writes, against
// concurrent requests.
func saveNATRule(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement, r *NATRule) (int64, error) {
	if !e.CarriesNAT() {
		return 0, ErrIntrouvable
	}
	if err := r.validate(); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var typ string
	err = tx.QueryRowContext(ctx, `SELECT type FROM site_equipements WHERE id = ? AND site_id = ? AND retire_le IS NULL`, e.ID, s.ID).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !(Equipement{Type: typ}).CarriesNAT()) {
		return 0, ErrIntrouvable
	}
	if err != nil {
		return 0, err
	}
	// The outside end is one of the device's lines, or the value the rule
	// already has; free while the device documents none.
	if r.Outside != "" && len(e.OutsideChoices("")) > 0 && !e.documentsOutside(r.Outside) {
		var stored string
		if r.ID != 0 {
			err := tx.QueryRowContext(ctx, `SELECT outside FROM site_nat_rules WHERE id = ? AND equipment_id = ? AND retired_at IS NULL`, r.ID, e.ID).Scan(&stored)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
		}
		if stored != r.Outside {
			return 0, ErrSaisie{"sitedoc.error.nat_outside_choice"}
		}
	}
	id, action := r.ID, "journal.site_nat_rule_updated"
	if r.ID != 0 {
		res, err := tx.ExecContext(ctx, `UPDATE site_nat_rules SET name = ?, kind = ?, protocol = ?, outside = ?, external_port = ?, internal_address = ?, internal_port = ?,
			allowed_source = ?, source_network = ?, translated_address = ?, enabled = ?, note = ?, updated_at = ?
			WHERE id = ? AND equipment_id = ? AND retired_at IS NULL`, r.Name, r.Kind, r.Protocol, r.Outside, r.ExternalPort, r.InternalAddress, r.InternalPort,
			r.AllowedSource, r.SourceNetwork, r.TranslatedAddress, r.Enabled, r.Note, now, r.ID, e.ID)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrIntrouvable
		}
	} else {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM site_nat_rules WHERE equipment_id = ? AND retired_at IS NULL`, e.ID).Scan(&n); err != nil {
			return 0, err
		}
		if n >= natRulesMax {
			return 0, ErrSaisie{"sitedoc.error.nat_count"}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO site_nat_rules (equipment_id, name, kind, protocol, outside, external_port, internal_address, internal_port,
			allowed_source, source_network, translated_address, enabled, note, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.ID, r.Name, r.Kind, r.Protocol, r.Outside, r.ExternalPort, r.InternalAddress, r.InternalPort,
			r.AllowedSource, r.SourceNetwork, r.TranslatedAddress, r.Enabled, r.Note, now, now)
		if err != nil {
			return 0, err
		}
		if id, err = res.LastInsertId(); err != nil {
			return 0, err
		}
		action = "journal.site_nat_rule_created"
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	noter(ctx, d, u, action, e.Nom+" · "+r.Name, s)
	return id, nil
}

// retireNATRule removes rule id of device e (retired_at).
func retireNATRule(ctx context.Context, d *app.Deps, u *app.Utilisateur, s site, e Equipement, id int64) error {
	var name string
	err := d.DB.QueryRowContext(ctx, `SELECT name FROM site_nat_rules WHERE id = ? AND equipment_id = ? AND retired_at IS NULL`, id, e.ID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrIntrouvable
	}
	if err != nil {
		return err
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE site_nat_rules SET retired_at = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
		return err
	}
	noter(ctx, d, u, "journal.site_nat_rule_retired", e.Nom+" · "+name, s)
	return nil
}

// hasNATRules says whether device id has rules not removed.
func hasNATRules(ctx context.Context, tx *sql.Tx, id int64) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM site_nat_rules WHERE equipment_id = ? AND retired_at IS NULL`, id).Scan(&n)
	return n > 0, err
}
