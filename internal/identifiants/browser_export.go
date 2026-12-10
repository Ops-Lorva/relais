package identifiants

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
)

// The browser export: a site's username/password credentials as a CSV
// file that a browser's password manager imports, one row per web origin
// of each documented device that uses the credential, so that the browser
// fills the right login on each device's page. Same right and elevation
// as a reveal; built in memory, never kept on the hub; one journal line
// per export, without any value. Never offered to the MCP.

// WebAddress is an address of a documented device. Scanned: the last port
// scan of its network read it; Ports: the open TCP ports it read.
type WebAddress struct {
	IP      string
	Scanned bool
	Ports   []int
}

// WebTarget is a documented device of a site attached to a vault
// credential, with its addresses (primary first).
type WebTarget struct {
	Device       string
	CredentialID int64
	Addresses    []WebAddress
}

// WebTargets returns the documented devices of a site that are attached
// to a credential. It is set by the docsite package, which identifiants
// cannot import (docsite imports identifiants); nil, no device is known.
var WebTargets func(ctx context.Context, d *app.Deps, siteID int64) ([]WebTarget, error)

// webPorts: the TCP ports a device's web page is usually served on, with
// their scheme.
var webPorts = map[int]string{
	80: "http", 81: "http", 8000: "http", 8008: "http", 8080: "http", 8081: "http", 8888: "http",
	443: "https", 4443: "https", 8443: "https", 9443: "https", 10443: "https",
}

// webOrigins returns the origins (scheme, host, port) on which a browser
// matches the login page of address a: one per open web port the scan
// read, by port; https then http when none is known. An unreadable
// address: none.
func webOrigins(a WebAddress) []string {
	ip, err := netip.ParseAddr(a.IP)
	if err != nil {
		return nil
	}
	hote := ip.String()
	if ip.Is6() {
		hote = "[" + hote + "]"
	}
	var l []string
	if a.Scanned {
		ports := slices.Clone(a.Ports)
		slices.Sort(ports)
		for _, p := range slices.Compact(ports) {
			schema, ok := webPorts[p]
			if !ok {
				continue
			}
			if (schema == "http" && p == 80) || (schema == "https" && p == 443) {
				l = append(l, schema+"://"+hote)
			} else {
				l = append(l, schema+"://"+hote+":"+strconv.Itoa(p))
			}
		}
	}
	if len(l) == 0 {
		l = []string{"https://" + hote, "http://" + hote}
	}
	return l
}

// BrowserFormats: the file formats offered, in order (label:
// credentials.export.format.<format>).
var BrowserFormats = []string{"chrome", "firefox", "safari"}

// browserRow is a row of the file, whatever its format.
type browserRow struct {
	name, origin, user, pass, note string
}

// browserHeaders: the header each browser's importer expects.
var browserHeaders = map[string][]string{
	"chrome":  {"name", "url", "username", "password", "note"},
	"firefox": {"url", "username", "password", "httpRealm", "formActionOrigin", "guid", "timeCreated", "timeLastUsed", "timePasswordChanged"},
	"safari":  {"Title", "URL", "Username", "Password", "Notes", "OTPAuth"},
}

// fields returns the row in format f's columns. Firefox keeps the origin
// alone; an empty formActionOrigin matches any form of that origin.
func (r browserRow) fields(f string) []string {
	switch f {
	case "firefox":
		return []string{r.origin, r.user, r.pass, "", "", "", "", "", ""}
	case "safari":
		return []string{r.name, r.origin + "/", r.user, r.pass, r.note, ""}
	}
	return []string{r.name, r.origin + "/", r.user, r.pass, r.note}
}

// csvField quotes a field as RFC 4180 does when it holds a comma, a
// quote, a CR or an LF, or starts or ends with a blank; otherwise it is
// written as is. Never a formula prefix nor any trimming: the file is for
// a browser's importer, not a spreadsheet, and a password must come out
// byte for byte.
func csvField(s string) string {
	if s == "" || (!strings.ContainsAny(s, ",\"\r\n") && strings.TrimSpace(s) == s) {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// writeCSVLine writes the fields as a CSV line ended by CRLF.
func writeCSVLine(b *bytes.Buffer, fields []string) {
	for k, f := range fields {
		if k > 0 {
			b.WriteByte(',')
		}
		b.WriteString(csvField(f))
	}
	b.WriteString("\r\n")
}

// browserFile is an export: its content (to clear after use) and its
// counts: credentials exported, rows, username/password credentials left
// out for want of a device with an address.
type browserFile struct {
	Body                       []byte
	Credentials, Rows, Skipped int
}

// browserExport builds the file of site siteID in format f, for u under
// elevation with the right to display values (ErrRefuse otherwise): the
// site's credentials that u sees and that hold both a username and a
// password, one row per origin of each target attached to them. Targets
// attached to another credential are ignored. The export is logged before
// any value is unsealed: no export without a trace.
func browserExport(ctx context.Context, d *app.Deps, u *app.Utilisateur, siteID int64, siteName, f string, targets []WebTarget) (browserFile, error) {
	var x browserFile
	if u == nil || !u.Peut(droits.IdentifiantsVoir) || !auth.Eleve(ctx) {
		return x, ErrRefuse
	}
	if _, ok := browserHeaders[f]; !ok {
		return x, fmt.Errorf("identifiants: format %q", f)
	}
	l, err := lister(ctx, d, u, siteID)
	if err != nil {
		return x, err
	}
	type plan struct {
		i       Identifiant
		rows    []browserRow // without values
		devices map[string]bool
	}
	var plans []*plan
	parID := map[int64]*plan{}
	for _, i := range l {
		if !i.Definis["utilisateur"] || !i.Definis["mdp"] {
			continue
		}
		p := &plan{i: i}
		plans, parID[i.ID] = append(plans, p), p
	}
	// Credentials per device, to name the rows of a device that has several.
	parDevice := map[string]map[int64]bool{}
	for _, t := range targets {
		if parID[t.CredentialID] == nil {
			continue
		}
		if parDevice[t.Device] == nil {
			parDevice[t.Device] = map[int64]bool{}
		}
		parDevice[t.Device][t.CredentialID] = true
	}
	for _, t := range targets {
		p := parID[t.CredentialID]
		if p == nil {
			continue
		}
		name := siteName + " – " + t.Device
		if len(parDevice[t.Device]) > 1 {
			name += " – " + p.i.Nom
		}
		for _, a := range t.Addresses {
			for _, o := range webOrigins(a) {
				if !slices.ContainsFunc(p.rows, func(r browserRow) bool { return r.origin == o && r.name == name }) {
					p.rows = append(p.rows, browserRow{name: name, origin: o, note: p.i.Nom})
				}
			}
		}
	}
	for _, p := range plans {
		if len(p.rows) == 0 {
			x.Skipped++
			continue
		}
		x.Credentials++
		x.Rows += len(p.rows)
	}
	detail := siteName + " · " + f + " · " + strconv.Itoa(x.Credentials) + " · " + strconv.Itoa(x.Rows) + " · " + strconv.Itoa(x.Skipped)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, actionBrowserExport, detail); err != nil {
		return x, err
	}
	var b bytes.Buffer
	writeCSVLine(&b, browserHeaders[f])
	for _, p := range plans {
		if len(p.rows) == 0 {
			continue
		}
		v, err := ouvrir(ctx, d, p.i.ID)
		if err != nil {
			clear(b.Bytes())
			return browserFile{}, err
		}
		for _, r := range p.rows {
			r.user, r.pass = v[agentproto.ChampUser], v[agentproto.ChampPass]
			writeCSVLine(&b, r.fields(f))
		}
		clear(v)
	}
	x.Body = b.Bytes()
	return x, nil
}

// actionBrowserExport is the journal action of a browser export; its
// detail: "site · format · credentials · rows · left out".
const actionBrowserExport = "journal.credentials_browser_exported"

func init() { journal.TraduireDetail(actionBrowserExport, journalDetail) }

// journalDetail returns the detail of a browser export's journal line in
// the language; an unexpected detail, as is.
func journalDetail(langue, detail string) string {
	p := strings.Split(detail, " · ")
	if len(p) < 5 {
		return detail
	}
	n := make([]int, 3)
	for k := range n {
		v, err := strconv.Atoi(p[len(p)-3+k])
		if err != nil {
			return detail
		}
		n[k] = v
	}
	f := p[len(p)-4]
	if !slices.Contains(BrowserFormats, f) {
		return detail
	}
	return strings.Join(p[:len(p)-4], " · ") + " · " + i18n.T(langue, "credentials.export.format."+f) + " · " +
		i18n.TN(langue, "credentials.export.count.credentials", n[0]) + " · " +
		i18n.TN(langue, "credentials.export.count.rows", n[1]) + " · " +
		i18n.TN(langue, "credentials.export.count.skipped", n[2])
}

// exporterNavigateur serves POST /sites/{id}/credentials/export, under
// elevation, for whoever may display values: the file of the chosen
// format, as an attachment never kept (no-store).
func exporterNavigateur(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	f := r.PostFormValue("format")
	if !slices.Contains(BrowserFormats, f) {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	var targets []WebTarget
	if WebTargets != nil {
		var err error
		if targets, err = WebTargets(ctx, d, s.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	x, err := browserExport(ctx, d, app.UtilisateurDe(ctx), s.ID, s.Nom, f, targets)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	defer clear(x.Body)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="credentials-site-`+strconv.FormatInt(s.ID, 10)+"-"+f+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err := w.Write(x.Body); err != nil {
		log.Printf("identifiants: browser export of site %d: %v", s.ID, err) // never a value
	}
}
