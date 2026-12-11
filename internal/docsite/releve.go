package docsite

import (
	"context"
	"encoding/hex"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/oui"
	"github.com/Ops-Lorva/relais/internal/outils"
)

// releve is the last survey of a network: the scan that a box of the
// site ran on its subnet, started on demand.
type releve struct {
	Existe             bool
	Hotes              []Hote
	Le                 int64
	BoitierID          int64
	Boitier, Execution string
	// PortsLe: date of the last port scan, 0 without a scan.
	PortsLe int64
}

// Chemin returns the address of the scan's result.
func (v releve) Chemin() string {
	return "/devices/" + strconv.FormatInt(v.BoitierID, 10) + "/tools/runs/" + v.Execution
}

// relevable says whether r's subnet lends itself to a survey: IPv4, a /22
// at most.
func relevable(r Reseau) bool {
	p, err := netip.ParsePrefix(r.SousReseau)
	return err == nil && p.Addr().Is4() && p.Bits() >= outils.PrefixeScanMin
}

// lireReleve returns the last survey of network r, empty if there is none.
func lireReleve(ctx context.Context, d *app.Deps, r Reseau) (releve, error) {
	// A survey is made by a box: a client reads the documented addresses only.
	if !relevable(r) || forClient(ctx) {
		return releve{}, nil
	}
	x, ok, err := outils.DernierReleve(ctx, d, r.SiteID, r.SousReseau)
	if err != nil || !ok {
		return releve{}, err
	}
	v := releve{Existe: true, Le: x.Le, BoitierID: x.BoitierID, Boitier: x.Boitier, Execution: x.Execution}
	ports := map[string][]int{}
	if a, ok, err := outils.DerniersPorts(ctx, d, r.SiteID, r.SousReseau); err != nil {
		return releve{}, err
	} else if ok {
		v.PortsLe = a.Le
		for _, h := range a.Hotes {
			ports[h.IP] = h.Ports
		}
	}
	oubliees, err := adressesOubliees(ctx, d, r.ID)
	if err != nil {
		return releve{}, err
	}
	for _, h := range x.Hotes {
		// Forgotten since this survey: it only comes back when seen by another.
		if le, ok := oubliees[h.IP]; ok && le >= x.Le {
			continue
		}
		x := Hote{IP: h.IP, MAC: h.MAC, Fabricant: h.Fabricant, Nom: h.Nom, Ports: ports[h.IP], Description: h.Description, Genre: h.Genre}
		if x.Fabricant == "" {
			// The box scanner's database is dated; the hub's registry fills in.
			x.Fabricant = oui.Fabricant(x.MAC)
		}
		v.Hotes = append(v.Hotes, x)
	}
	// In a survey run on a network of the box, every host has a MAC except
	// the box itself, which the scanner lists without one: the only host
	// without a MAC among others that have one.
	sans := -1
	for k, h := range v.Hotes {
		if h.MAC == "" {
			if sans >= 0 {
				return v, nil
			}
			sans = k
		}
	}
	if sans >= 0 && len(v.Hotes) > 1 {
		v.Hotes[sans].Boitier, v.Hotes[sans].Nom = true, v.Boitier
	}
	return v, nil
}

// adressesOubliees returns the network's discarded addresses and their date.
func adressesOubliees(ctx context.Context, d *app.Deps, reseauID int64) (map[string]int64, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT adresse, oublie_le FROM site_adresses_oubliees WHERE reseau_id = ?`, reseauID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int64{}
	for rows.Next() {
		var a string
		var le int64
		if err := rows.Scan(&a, &le); err != nil {
			return nil, err
		}
		m[a] = le
	}
	return m, rows.Err()
}

// boitierChoix is a box of the site that can run a survey.
type boitierChoix struct {
	ID  int64
	Nom string
}

// boitiersEnLigne returns the site's online boxes that can run a survey.
func boitiersEnLigne(ctx context.Context, d *app.Deps, siteID int64) ([]boitierChoix, error) {
	if d.Agents == nil {
		return nil, nil
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT id, nom FROM boitiers WHERE site_id = ? AND revoque_le IS NULL ORDER BY nom`, siteID)
	if err != nil {
		return nil, err
	}
	// Read every row and release the connection before asking the gateway:
	// CanSurvey queries the database for an offline box, and the store has a
	// single connection, so asking inside the loop would block the whole hub.
	var all []boitierChoix
	for rows.Next() {
		var b boitierChoix
		if err := rows.Scan(&b.ID, &b.Nom); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var l []boitierChoix
	for _, b := range all {
		if d.Agents.EnLigne(b.ID) && outils.CanSurvey(d, b.ID) {
			l = append(l, b)
		}
	}
	return l, nil
}

// typesParFabricant: manufacturers that only make one kind of device,
// recognised in the name read by the survey (in lower case).
var typesParFabricant = []struct{ motif, typ string }{
	{"axis communications", "camera"}, {"hikvision", "camera"}, {"dahua", "camera"}, {"hanwha", "camera"},
	{"vivotek", "camera"}, {"mobotix", "camera"}, {"avigilon", "camera"}, {"uniview", "camera"},
	{"arecont", "camera"}, {"pelco", "camera"}, {"geovision", "camera"}, {"reolink", "camera"}, {"amcrest", "camera"},
	{"american power conversion", "onduleur"},
	// Network manufacturers: on a site, their managed devices are first of
	// all switches. The type remains editable on the sheet.
	{"cisco", "switch"}, {"netgear", "switch"}, {"hewlett packard enterprise", "switch"}, {"aruba", "switch"}, {"juniper", "switch"},
	{"extreme networks", "switch"}, {"brocade", "switch"}, {"allied telesis", "switch"}, {"arista", "switch"},
}

// suffixesMarque: legal forms and filler words removed from a
// manufacturer's name as the registry gives it.
var suffixesMarque = []string{"co.", "co", "ltd.", "ltd", "inc.", "inc", "ab", "corp.", "corp", "corporation", "limited", "llc", "gmbh",
	"ag", "s.a.", "sa", "bv", "technology", "technologies", "communications", "systems", "digital", "international", "electronics", "networks"}

// marquesConnues: manufacturers whose common name is not the start of
// their company name.
var marquesConnues = []struct{ motif, marque string }{
	{"hikvision", "Hikvision"}, {"dahua", "Dahua"}, {"hewlett packard", "HPE"}, {"tp-link", "TP-Link"}, {"american power conversion", "APC"},
}

// marqueCourte returns the common name of a manufacturer: "Axis" for
// "Axis Communications AB", "Cisco" for "Cisco Systems, Inc".
func marqueCourte(fabricant string) string {
	f := strings.ToLower(fabricant)
	for _, m := range marquesConnues {
		if strings.Contains(f, m.motif) {
			return m.marque
		}
	}
	mots := strings.Fields(strings.NewReplacer(",", " ", "(", " ", ")", " ").Replace(fabricant))
	for len(mots) > 1 && slices.Contains(suffixesMarque, strings.ToLower(mots[len(mots)-1])) {
		mots = mots[:len(mots)-1]
	}
	return strings.Join(mots, " ")
}

var groupeAnnonce = regexp.MustCompile(` Group \d+$`)

// modeleAnnonce derives a model from what the host says about itself. Its
// service name often ends with its MAC address ("ACME M100 -
// 00005E005301") and starts with its brand, already on the sheet; the
// SNMP description of a network device is a sentence, whose beginning is
// enough.
func modeleAnnonce(description, marque, genre string) string {
	d := description
	if k := strings.LastIndex(d, " - "); k > 0 {
		fin := strings.NewReplacer(":", "", "-", "").Replace(d[k+3:])
		if _, err := hex.DecodeString(fin); err == nil && len(fin) == 12 {
			d = strings.TrimSpace(d[:k])
		}
	}
	d = groupeAnnonce.ReplaceAllString(d, "")
	if genre == "reseau" {
		segments := strings.Split(d, ",")
		d = strings.TrimSpace(segments[0])
		if strings.HasSuffix(d, "IOS Software") && len(segments) > 1 {
			d = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.Split(segments[1], "(")[0]), "Software"))
		}
	}
	if m := strings.Fields(marque); len(m) > 0 {
		if debut, reste, ok := strings.Cut(d, " "); ok && strings.EqualFold(debut, m[0]) {
			d = strings.TrimSpace(reste)
		} else if debut, reste, ok := strings.Cut(d, "-"); ok && strings.EqualFold(debut, m[0]) {
			d = reste
		}
	}
	return d
}

var nomMachinal = regexp.MustCompile(`^[0-9A-Fa-f]{12}$`)

// nomDuReleve discards a host name that is only the MAC address.
func nomDuReleve(nom string) string {
	if nomMachinal.MatchString(nom) {
		return ""
	}
	return nom
}

// typeDuReleve returns the type suggested, in order, by: what the box
// recognised of the host, its manufacturer, its open ports. An RTSP
// stream is a camera, a file share or a remote desktop a server; a device
// that answers SNMP is a switch, unless its description says otherwise.
func typeDuReleve(fabricant string, ports []int, genre, description string) string {
	switch genre {
	case "camera":
		return "camera"
	case "reseau":
		d := strings.ToLower(description)
		switch {
		case strings.Contains(d, "firewall"):
			return "pare-feu"
		case strings.Contains(d, "router"):
			return "routeur"
		case strings.Contains(d, "ups") || strings.Contains(d, "uninterruptible"):
			return "onduleur"
		case strings.Contains(d, "printer") || strings.Contains(d, "jetdirect"):
			return "autre"
		}
		return "switch"
	}
	if t := typeDuFabricant(fabricant); t != "autre" {
		return t
	}
	for _, p := range ports {
		if p == 554 || p == 8554 {
			return "camera"
		}
	}
	for _, p := range ports {
		if p == 445 || p == 3389 {
			return "serveur"
		}
	}
	return "autre"
}

// typeDuFabricant returns the device type that the manufacturer
// suggests, "autre" when it makes everything.
func typeDuFabricant(fabricant string) string {
	f := strings.ToLower(fabricant)
	for _, x := range typesParFabricant {
		if strings.Contains(f, x.motif) {
			return x.typ
		}
	}
	return "autre"
}
