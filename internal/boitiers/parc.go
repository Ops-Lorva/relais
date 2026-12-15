package boitiers

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// boitier is a box as read for the fleet, the rack and the sheet.
type boitier struct {
	ID       int64
	Nom      string
	SiteID   *int64
	Site     string // "" = no site
	IPTunnel string
	Reseau   agentproto.Reseau
	VuLe     sql.NullInt64
	EnLigne  bool
	Ports    []port
	// Active network profile and its state (actif, essai, retour, echec).
	ProfilActif, ProfilEtat string
	Version                 string
	// AMettreAJour: the agent predates agentproto.VersionAgentConnexions.
	AMettreAJour bool
	// AgentAncien: the announced agent predates agentproto.VersionAgentMin and
	// serves neither the shell nor the tools.
	AgentAncien bool
	// AgentSansScripts: the agent predates agentproto.VersionAgentScripts and
	// does not serve the scripts.
	AgentSansScripts bool
	// AgentSansOperations: the agent predates
	// agentproto.VersionAgentOperations and serves neither prepared operations
	// nor rereads.
	AgentSansOperations bool
	// Lite: lite box (agentproto.ModeLite), without scripts.
	Lite bool
}

// port is a console port of the box. NomConsole: chosen name, otherwise
// name read by the probe (host name of the plugged device), empty
// otherwise; it is the only trace of the device the hub keeps (0.7
// redesign).
type port struct {
	ID, Nom    string
	Adaptateur bool
	Repond     bool
	Vitesse    int
	Serie      string
	NomConsole string
}

// Etat returns the port's state for ui.Unite and the cable function.
func (p port) Etat() string {
	switch {
	case !p.Adaptateur:
		return "absent"
	case p.Repond:
		return "repond"
	}
	return "muet"
}

// Numero returns "1" for "console1".
func (p port) Numero() string {
	return strings.TrimPrefix(p.ID, "console")
}

// Libelle returns the port's displayed name: chosen or read name,
// otherwise "Console N".
func (p port) Libelle(langue string) string {
	if p.NomConsole != "" {
		return p.NomConsole
	}
	return i18n.T(langue, "devices.port.label", p.Numero())
}

// Adresse returns the first client-side address, or "".
func (b boitier) Adresse() string {
	if len(b.Reseau.Adresses) > 0 {
		return b.Reseau.Adresses[0]
	}
	return ""
}

// correspond says whether the box matches search q (lowercase): name,
// site, consoles, addresses.
func (b boitier) correspond(q string) bool {
	champs := append([]string{b.Nom, b.Site, b.IPTunnel}, b.Reseau.Adresses...)
	for _, p := range b.Ports {
		champs = append(champs, p.NomConsole)
	}
	for _, c := range champs {
		if strings.Contains(strings.ToLower(c), q) {
			return true
		}
	}
	return false
}

// lister returns the non-revoked boxes visible to u, online first then by
// name; seul restricts the list to one box.
func lister(ctx context.Context, d *app.Deps, u *app.Utilisateur, seul *int64) ([]boitier, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	filtre += " AND b.revoque_le IS NULL"
	if seul != nil {
		filtre += " AND b.id = ?"
		args = append(args, *seul)
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.ip_tunnel, ''), IFNULL(b.reseau_json, ''), b.vu_le,
		IFNULL(b.profil_actif, ''), IFNULL(b.profil_etat, ''), IFNULL(b.version_agent, ''), b.mode = ?
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id WHERE `+filtre, append([]any{agentproto.ModeLite}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bs []boitier
	index := map[int64]int{}
	for rows.Next() {
		var b boitier
		var site sql.NullInt64
		var reseau, version string
		if err := rows.Scan(&b.ID, &b.Nom, &site, &b.Site, &b.IPTunnel, &reseau, &b.VuLe, &b.ProfilActif, &b.ProfilEtat, &version, &b.Lite); err != nil {
			return nil, err
		}
		b.Version, b.AMettreAJour = version, agentproto.AgentSansConnexions(version)
		b.AgentAncien = agentproto.AgentTropAncien(version)
		b.AgentSansScripts = agentproto.AgentSansScripts(version)
		b.AgentSansOperations = agentproto.AgentSansOperations(version)
		if site.Valid {
			b.SiteID = &site.Int64
		}
		if reseau != "" {
			json.Unmarshal([]byte(reseau), &b.Reseau) // an unreadable network displays empty
		}
		b.EnLigne = d.Agents.EnLigne(b.ID)
		index[b.ID] = len(bs)
		bs = append(bs, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(bs) == 0 {
		return nil, nil
	}

	rows, err = d.DB.QueryContext(ctx, `SELECT p.boitier_id, p.port_id, IFNULL(p.nom, ''), IFNULL(p.adaptateur, 0), IFNULL(p.repond, 0),
		IFNULL(p.vitesse, 0), IFNULL(p.serie, ''), COALESCE(p.nom_choisi, p.nom_lu, '')
		FROM ports_console p JOIN boitiers b ON b.id = p.boitier_id
		WHERE `+filtre, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p port
		if err := rows.Scan(&id, &p.ID, &p.Nom, &p.Adaptateur, &p.Repond, &p.Vitesse, &p.Serie, &p.NomConsole); err != nil {
			return nil, err
		}
		if i, ok := index[id]; ok {
			bs[i].Ports = append(bs[i].Ports, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range bs {
		slices.SortFunc(bs[i].Ports, func(a, b port) int { return comparerPorts(a.ID, b.ID) })
	}
	slices.SortStableFunc(bs, func(a, b boitier) int {
		if a.EnLigne != b.EnLigne {
			if a.EnLigne {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Nom, b.Nom)
	})
	return bs, nil
}

// comparerPorts orders console2 before console10.
func comparerPorts(a, b string) int {
	na, ea := strconv.Atoi(strings.TrimPrefix(a, "console"))
	nb, eb := strconv.Atoi(strings.TrimPrefix(b, "console"))
	if ea == nil && eb == nil && na != nb {
		return cmp.Compare(na, nb)
	}
	return cmp.Compare(a, b)
}

// vueParc is the data of the parc template.
type vueParc struct {
	Boitiers []boitier
	Total    int
	Puces    []ui.Puce
	Sites    []site
	F, Site  string // selected filters: f (on, off, maj, bureau), site (ID)
	Q        string
	Sel      *panneau
	Admin    bool
	// Console: console.ouvrir, the consoles of the list are links.
	Console bool
}

// panneau is a box's detail in the side panel (?sel=).
type panneau struct {
	boitier
	ViaTunnel  bool
	Connexions []connexion
	Activite   []activite
	// The functions the account may open from the panel: the box's shell
	// (console.ouvrir), network tools, scripts.
	Shell, Outils, Scripts bool
}

// connexion is a connection of a box, with its terminal's address.
type connexion struct {
	connexions.Connexion
	// Suggested: the platform deduced from the equipment record at this
	// address, pre-selected in the form only while none is set; never
	// used to run anything.
	Suggested string
	// Permis: the account has the right of its terminal (console.ouvrir
	// for a console, ssh.declare otherwise).
	Permis bool
}

// C returns the terminal's c parameter: "console1", "ssh:192.0.2.10".
func (c connexion) C() string {
	if c.Type == "console" {
		return strings.TrimPrefix(c.Valeur, "console:")
	}
	return c.Valeur
}

// Ouvrable says whether the connection's terminal can open, for the
// account it was read for.
func (c connexion) Ouvrable(enLigne bool) bool {
	return enLigne && c.Etat != "none" && c.Permis
}

// activite is a recent execution of the box.
type activite struct {
	Debut             int64
	Script, Connexion string
}

// lireConnexions reads the connections of box id, as u may open them.
func lireConnexions(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) ([]connexion, error) {
	l, err := connexions.Liste(ctx, d, id)
	cs := make([]connexion, len(l))
	for i, c := range l {
		droit := droits.SSHDeclare
		if c.Type == "console" {
			droit = droits.ConsoleOuvrir
		}
		cs[i] = connexion{Connexion: c, Permis: u.Peut(droit)}
	}
	return cs, err
}

// garder says whether the box passes filter f; bureau: the box is at the
// default site, with identifier bureau.
func garder(b boitier, f string, bureau int64) bool {
	switch f {
	case "on":
		return b.EnLigne
	case "off":
		return !b.EnLigne
	case "maj":
		return b.AMettreAJour
	case "bureau":
		return b.SiteID != nil && *b.SiteID == bureau
	}
	return true
}

// adresseParc returns /devices with filter f, the search and the selected
// site.
func adresseParc(f, q, site string) string {
	v := url.Values{}
	for k, x := range map[string]string{"f": f, "q": q, "site": site} {
		if x != "" {
			v.Set(k, x)
		}
	}
	if e := v.Encode(); e != "" {
		return "/devices?" + e
	}
	return "/devices"
}

func pageParc(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	bs, err := lister(ctx, d, u, nil)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ss, err := listerSites(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v := vueParc{Total: len(bs), Admin: u.Peut(droits.BoitiersGerer), Console: u.Peut(droits.ConsoleOuvrir)}
	var bureau site
	for _, s := range ss {
		if auth.PeutVoirSite(u, &s.ID) {
			v.Sites = append(v.Sites, s)
		}
		if s.ParDefaut {
			bureau = s
		}
	}
	q := r.URL.Query()
	if f := q.Get("f"); f == "on" || f == "off" || f == "maj" || f == "bureau" && bureau.ID != 0 {
		v.F = f
	}
	if s := q.Get("site"); slices.ContainsFunc(v.Sites, func(x site) bool { return strconv.FormatInt(x.ID, 10) == s }) {
		v.Site = s
	}
	if q := strings.TrimSpace(q.Get("q")); utf8.RuneCountInString(q) <= 100 {
		v.Q = q
	}
	recherche := strings.ToLower(v.Q)
	compte := map[string]int{}
	for _, b := range bs {
		for _, f := range []string{"", "on", "off", "maj", "bureau"} {
			if garder(b, f, bureau.ID) {
				compte[f]++
			}
		}
		switch {
		case !garder(b, v.F, bureau.ID),
			v.Site != "" && (b.SiteID == nil || strconv.FormatInt(*b.SiteID, 10) != v.Site),
			recherche != "" && !b.correspond(recherche):
			continue
		}
		v.Boitiers = append(v.Boitiers, b)
	}
	for _, p := range []struct{ f, cle, voyant string }{{"", "devices.filter.all", ""}, {"on", "devices.filter.online", "ok"}, {"off", "devices.filter.offline", "off"}, {"maj", "devices.filter.update", "warn"}} {
		v.Puces = append(v.Puces, ui.Puce{Libelle: i18n.TC(ctx, p.cle), URL: adresseParc(p.f, v.Q, v.Site), Compte: compte[p.f], Voyant: p.voyant, On: p.f == v.F})
	}
	if bureau.ID != 0 {
		v.Puces = append(v.Puces, ui.Puce{Libelle: bureau.Nom, URL: adresseParc("bureau", v.Q, v.Site), Compte: compte["bureau"], On: v.F == "bureau"})
	}
	if id, err := strconv.ParseInt(q.Get("sel"), 10, 64); err == nil {
		if i := slices.IndexFunc(bs, func(b boitier) bool { return b.ID == id }); i >= 0 {
			if v.Sel, err = lirePanneau(ctx, d, u, bs[i]); err != nil {
				erreurInterne(w, r, err)
				return
			}
		}
	}
	ui.Afficher(w, r, gabarits, "parc", ui.Page{Titre: i18n.TC(ctx, "devices.list.title"), Nav: "boitiers", Donnees: v})
}

// lirePanneau reads the box's connections and last two executions, for
// u.
func lirePanneau(ctx context.Context, d *app.Deps, u *app.Utilisateur, b boitier) (*panneau, error) {
	p := &panneau{boitier: b, ViaTunnel: b.EnLigne && d.Agents.ViaTunnel(b.ID),
		Shell: u.Peut(droits.ConsoleOuvrir), Outils: u.Peut(droits.OutilsLancer), Scripts: u.Peut(droits.ScriptsLancer)}
	var err error
	if p.Connexions, err = lireConnexions(ctx, d, u, b.ID); err != nil {
		return nil, err
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT IFNULL(e.debut, 0), COALESCE(s.nom, e.slug, ''), IFNULL(e.connexion, '')
		FROM executions e LEFT JOIN scripts s ON s.id = e.script_id WHERE e.boitier_id = ? ORDER BY e.debut DESC LIMIT 2`, b.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a activite
		var c string
		if err := rows.Scan(&a.Debut, &a.Script, &c); err != nil {
			return nil, err
		}
		for _, x := range p.Connexions {
			if x.Valeur == c {
				a.Connexion = x.Nom
			}
		}
		p.Activite = append(p.Activite, a)
	}
	return p, rows.Err()
}
