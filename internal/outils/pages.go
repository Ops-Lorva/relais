package outils

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	ciblesRecentes = 5  // user's recent targets offered
	hotesProposes  = 64 // hosts of the last scan offered
)

// vueOutils is the data of the outils template.
type vueOutils struct {
	Tete    fiche.TeteBoitier
	Boitier boitier
	// Tool shown (ping, traceroute, dns, scan, capture) and selector.
	Outil      string
	Segments   []segment
	EnLigne    bool
	Interfaces []agentproto.InterfaceReseau
	Durees     []duree
	Profils    []string
	Nombres    []int
	Reseaux    []string // box networks, scan targets
	Cibles     []cible  // gateway, neighbours, hosts of the last scan, recent
	DNS        []string // DNS servers accepted by the box
	Historique []ligneExecution
}

type cible struct{ Adresse, Libelle string }

// segment is a button of the tool selector.
type segment struct {
	URL, Outil string
	On         bool
}

// ordreOutils: the tab's tools, in selector order.
var ordreOutils = []string{"ping", "traceroute", "dns", "scan", "capture"}

// offered says whether the box serves tool: always for a full box; for an
// online lite box, only an announced tool (agentproto.ToolCapability).
// Offline, nothing is known: the launch is refused anyway.
func (h *hub) offered(boitierID int64, tool string) bool {
	if !h.d.Agents.Lite(boitierID) || !h.d.Agents.EnLigne(boitierID) {
		return true
	}
	return app.HasCapability(h.d.Agents.Capabilities(boitierID), agentproto.ToolCapability(tool))
}

// outilDe returns the requested tool if it is known, ping otherwise.
func outilDe(t string) string {
	if slices.Contains(ordreOutils, t) {
		return t
	}
	return ordreOutils[0]
}

// teteOutils reads the sheet's header, Tools tab; ok false: response
// already written.
func (h *hub) teteOutils(w http.ResponseWriter, r *http.Request, b boitier) (fiche.TeteBoitier, bool) {
	ctx := r.Context()
	t, err := fiche.Boitier(ctx, h.d, app.UtilisateurDe(ctx), b.ID)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "tools.error.not_found"))
		return t, false
	}
	if err != nil {
		erreurInterne(w, r, err)
		return t, false
	}
	t.Onglet = "tools"
	return t, true
}

// duree is an offered capture duration: N seconds, minutes or hours.
type duree struct {
	Secondes, N int
	Unite       string // "s" | "min" | "h"
}

func durees() []duree {
	l := make([]duree, len(dureesCapture))
	for i, s := range dureesCapture {
		switch {
		case s%3600 == 0:
			l[i] = duree{s, s / 3600, "h"}
		case s%60 == 0:
			l[i] = duree{s, s / 60, "min"}
		default:
			l[i] = duree{s, s, "s"}
		}
	}
	return l
}

// page serves GET /devices/{id}/tools.
func (h *hub) page(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	h.afficherPage(w, r, b, http.StatusOK, "")
}

// afficherPage renders the tools page, with an error message if there is
// one.
func (h *hub) afficherPage(w http.ResponseWriter, r *http.Request, b boitier, code int, message string) {
	ctx := r.Context()
	t, ok := h.teteOutils(w, r, b)
	if !ok {
		return
	}
	v := vueOutils{Tete: t, Boitier: b, EnLigne: h.d.Agents.EnLigne(b.ID), Interfaces: b.Reseau.Interfaces,
		Durees: durees(), Profils: profilsScan, Nombres: nombresPing}
	// After a refusal, the posted tool; otherwise the one from ?t=.
	v.Outil = outilDe(r.URL.Query().Get("t"))
	if o := r.PathValue("outil"); o != "" {
		v.Outil = outilDe(o)
	}
	var offerts []string
	for _, o := range ordreOutils {
		if h.offered(b.ID, o) {
			offerts = append(offerts, o)
		}
	}
	if len(offerts) > 0 && !slices.Contains(offerts, v.Outil) {
		v.Outil = offerts[0]
	}
	for _, o := range offerts {
		v.Segments = append(v.Segments, segment{URL: "/devices/" + strconv.FormatInt(b.ID, 10) + "/tools?t=" + o, Outil: o, On: o == v.Outil})
	}
	var err error
	if v.Historique, err = historique(ctx, h.d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Reseaux = reseaux(b.Reseau)
	v.DNS = serveursDNS(b.Reseau)
	if v.Cibles, err = h.cibles(ctx, b, app.UtilisateurDe(ctx)); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "outils", ui.Page{Titre: b.Nom + " · " + i18n.TC(ctx, "tools.title"), Nav: "boitiers", Donnees: v, Message: message, Code: code})
}

// reseaux returns the box's IPv4 networks a scan can target.
func reseaux(r agentproto.Reseau) []string {
	adresses := slices.Clone(r.Adresses)
	for _, i := range r.Interfaces {
		if i.Type != "wireguard" {
			adresses = append(adresses, i.Adresses...)
		}
	}
	var l []string
	for _, a := range adresses {
		p, err := netip.ParsePrefix(a)
		if err != nil || !p.Addr().Is4() || p.Bits() < prefixeScanMin {
			continue
		}
		if s := p.Masked().String(); !slices.Contains(l, s) {
			l = append(l, s)
		}
	}
	return l
}

// serveursDNS returns the IPv4 DNS servers reported by the box, the only
// ones its DNS tool accepts, excluding loopback (the system's resolver is
// the empty choice).
func serveursDNS(r agentproto.Reseau) []string {
	var l []string
	for _, s := range r.DNS {
		if a, err := netip.ParseAddr(s); err == nil && a.Is4() && !a.IsLoopback() && !slices.Contains(l, a.String()) {
			l = append(l, a.String())
		}
	}
	return l
}

// cibles returns the offered targets: gateway, CDP/LLDP neighbours, hosts
// of the last scan, then the user's recent targets on this box.
func (h *hub) cibles(ctx context.Context, b boitier, u *app.Utilisateur) ([]cible, error) {
	var l []cible
	ajouter := func(adresse, libelle string) {
		if a, ok := cibleHote(adresse); ok && !slices.ContainsFunc(l, func(c cible) bool { return c.Adresse == a }) {
			l = append(l, cible{a, libelle})
		}
	}
	ajouter(b.Reseau.Passerelle, i18n.TC(ctx, "tools.target.gateway"))
	voisins := slices.Clone(b.Reseau.Voisins)
	if b.Reseau.Voisin != nil {
		voisins = append(voisins, *b.Reseau.Voisin)
	}
	for _, v := range voisins {
		ajouter(v.Adresse, v.Nom)
	}
	for i, x := range dernierScan(ctx, h.d, b.ID) {
		if i >= hotesProposes {
			break
		}
		ajouter(x.IP, x.Nom)
	}
	rows, err := h.d.DB.QueryContext(ctx, `SELECT params FROM outils_executions WHERE boitier_id = ? AND lance_par = ?
		AND type IN ('ping', 'traceroute', 'scan') ORDER BY lance_le DESC, rowid DESC LIMIT 50`, b.ID, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	recentes := 0
	for rows.Next() && recentes < ciblesRecentes {
		var brut []byte
		if err := rows.Scan(&brut); err != nil {
			return nil, err
		}
		var p map[string]string
		if json.Unmarshal(brut, &p) != nil {
			continue
		}
		if _, ok := cibleHote(p["cible"]); ok && !slices.ContainsFunc(l, func(c cible) bool { return c.Adresse == p["cible"] }) {
			l = append(l, cible{p["cible"], i18n.TC(ctx, "tools.target.recent")})
			recentes++
		}
	}
	return l, rows.Err()
}
