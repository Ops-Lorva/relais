package ecranweb

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/docsite"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vuePage is the data of the web template.
type vuePage struct {
	Tete fiche.TeteBoitier
	// Pret: the box is online and its agent serves the web screen; otherwise
	// HorsLigne or AgentAncien says why.
	Pret, HorsLigne, AgentAncien bool
	// Adresse: input taken from ?url=, opened on arrival.
	Adresse string
	// Propositions: the box's gateway and declared addresses.
	Propositions []string
	// Favoris: the site's bookmarks; Suggestions: the web addresses of its
	// device sheets not already bookmarked; Marquer: the account may add
	// and remove bookmarks (site.documenter).
	Favoris, Suggestions []docsite.WebBookmark
	Marquer              bool
	// Saisir: the account may have the site's credentials typed
	// (identifiants.voir); Identifiants: those holding a password, names
	// only.
	Saisir       bool
	Identifiants []choixIdentifiant
}

// choixIdentifiant is a credential the screen can type: its name, and the
// addresses of the device sheets and of the boxes' declared connections it
// is attached to (host, or [host]:port), the only ones offered on their
// pages.
type choixIdentifiant struct {
	ID    int64
	Nom   string
	Hotes string
}

// page serves GET /devices/{id}/web[?url=<adresse>].
func (e *ecrans) page(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
		return
	}
	t, err := fiche.Boitier(ctx, e.d, u, id)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
		return
	}
	if err != nil {
		log.Printf("ecranweb: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return
	}
	if !u.Peut(droits.WebOuvrir) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	// A lite box has no web screen of its own: the page refuses it, even
	// called directly, unless the hub renders it.
	op := e.opener(ctx, id, t.Lite || e.d.Agents.Lite(id), t.Version)
	if op == nil {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "web.error.lite"))
		return
	}
	t.Onglet = "web"
	// The agent's own web screen only counts when the box renders it.
	v := vuePage{Tete: t, HorsLigne: !t.EnLigne, AgentAncien: op.engine() == engineBox && agentproto.AgentSansWeb(t.Version)}
	v.Pret = !v.HorsLigne && !v.AgentAncien
	if c, ok := agentproto.CibleWeb(r.URL.Query().Get("url")); ok {
		v.Adresse = c
	}
	if t.Passerelle != "" {
		v.Propositions = append(v.Propositions, t.Passerelle)
	}
	if l, err := connexions.Liste(ctx, e.d, id); err == nil {
		for _, c := range l {
			if c.Adresse != "" && c.Adresse != t.Passerelle {
				v.Propositions = append(v.Propositions, c.Adresse)
			}
		}
	}
	if t.SiteID != nil {
		e.site(ctx, u, *t.SiteID, &v)
	}
	ui.Afficher(w, r, gabarits, "web", ui.Page{Titre: t.Nom + " · " + i18n.TC(ctx, "web.title"), Nav: "boitiers", Donnees: v})
}

// site fills in the bookmarks and the credentials of site id; a read
// error leaves them out, logged.
func (e *ecrans) site(ctx context.Context, u *app.Utilisateur, id int64, v *vuePage) {
	l, err := docsite.WebBookmarks(ctx, e.d, id)
	if err != nil {
		log.Printf("ecranweb: bookmarks of site %d: %v", id, err)
	}
	v.Favoris = l
	v.Marquer = u.Peut(droits.SiteDocumenter)
	sugg, err := docsite.WebSuggestions(ctx, e.d, id)
	if err != nil {
		log.Printf("ecranweb: devices of site %d: %v", id, err)
	}
	for _, s := range sugg {
		if !slices.ContainsFunc(l, func(b docsite.WebBookmark) bool { return b.URL == s.URL }) {
			v.Suggestions = append(v.Suggestions, s)
		}
	}
	if !u.Peut(droits.IdentifiantsVoir) {
		return
	}
	choix, err := e.identifiants(ctx, u, id)
	if err != nil {
		log.Printf("ecranweb: credentials of site %d: %v", id, err)
		return
	}
	v.Saisir = true
	v.Identifiants = choix
}

// identifiants returns the credentials of site id that u may have typed,
// each with the hosts it is attached to: the device sheets' addresses,
// the declared connections' hosts.
func (e *ecrans) identifiants(ctx context.Context, u *app.Utilisateur, id int64) ([]choixIdentifiant, error) {
	choix, err := identifiants.FillChoices(ctx, e.d, u, id)
	if err != nil {
		return nil, err
	}
	hotes := map[int64][]string{}
	if eqs, err := docsite.Equipements(ctx, e.d, id); err == nil {
		for _, q := range eqs {
			if q.IdentifiantID == 0 {
				continue
			}
			for _, a := range append(append([]docsite.Interface{{Adresse: q.Adresse}}, q.Interfaces...), q.AdressesPorts...) {
				if a.Adresse != "" && !slices.Contains(hotes[q.IdentifiantID], a.Adresse) {
					hotes[q.IdentifiantID] = append(hotes[q.IdentifiantID], a.Adresse)
				}
			}
		}
	}
	// The declared connections of the site's boxes: their host only, their
	// port being the console's.
	rows, err := e.d.DB.QueryContext(ctx, `SELECT c.credential_id, c.adresse FROM connexions_declarees c JOIN boitiers b ON b.id = c.boitier_id
		WHERE b.site_id = ? AND b.revoque_le IS NULL AND c.retiree_le IS NULL AND c.credential_id IS NOT NULL ORDER BY c.id`, id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cred int64
			var adresse string
			if rows.Scan(&cred, &adresse) != nil {
				continue
			}
			if a, err := netip.ParseAddr(adresse); err == nil && !slices.Contains(hotes[cred], a.String()) {
				hotes[cred] = append(hotes[cred], a.String())
			}
		}
	} else {
		log.Printf("ecranweb: connections of site %d: %v", id, err)
	}
	var l []choixIdentifiant
	for _, c := range choix {
		l = append(l, choixIdentifiant{ID: c.ID, Nom: c.Name, Hotes: strings.Join(hotes[c.ID], " ")})
	}
	return l, nil
}

// offre says whether u has a credential of site to offer for origin: one
// attached to its host (as the tab's list, web.js); never without
// identifiants.voir.
func (e *ecrans) offre(ctx context.Context, u *app.Utilisateur, site *int64, origin string) bool {
	if site == nil || !u.Peut(droits.IdentifiantsVoir) {
		return false
	}
	o, err := url.Parse(origin)
	if err != nil {
		return false
	}
	l, err := e.identifiants(ctx, u, *site)
	if err != nil {
		log.Printf("ecranweb: credentials of site %d: %v", *site, err)
		// Unknown: the technician decides.
		return true
	}
	for _, c := range l {
		for _, h := range strings.Fields(c.Hotes) {
			if couvre(h, o) {
				return true
			}
		}
	}
	return false
}

// couvre says whether entry (host, host:port, [host]:port) names the host
// of u, and its port when it has one; hosts compared in canonical form.
func couvre(entry string, u *url.URL) bool {
	h, p := entry, ""
	if strings.HasPrefix(entry, "[") {
		end := strings.Index(entry, "]")
		if end < 0 {
			return false
		}
		h = entry[1:end]
		p = strings.TrimPrefix(entry[end+1:], ":")
	} else if strings.Count(entry, ":") == 1 {
		h, p, _ = strings.Cut(entry, ":")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	h = canonique(h)
	return h != "" && h == canonique(u.Hostname()) && (p == "" || p == port)
}

// canonique: host in canonical form (an address's, or lower case).
func canonique(h string) string {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Unmap().String()
	}
	return strings.ToLower(h)
}
