package boitiers

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/profils"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// boitier est un boîtier tel que lu pour le parc, la baie et la fiche.
type boitier struct {
	ID       int64
	Nom      string
	SiteID   *int64
	Site     string // "" = sans site
	IPTunnel string
	Reseau   agentproto.Reseau
	VuLe     sql.NullInt64
	EnLigne  bool
	Ports    []port
	// Profil réseau actif et son état (actif, essai, retour, echec).
	ProfilActif, ProfilEtat string
	// AgentAncien : l'agent annoncé précède agentproto.VersionAgentMin et
	// ne sert ni le shell ni les outils.
	AgentAncien bool
	// AgentSansScripts : l'agent précède agentproto.VersionAgentScripts et
	// ne sert pas les scripts.
	AgentSansScripts bool
	// AgentSansOperations : l'agent précède
	// agentproto.VersionAgentOperations et ne sert ni opérations
	// préparées ni relectures.
	AgentSansOperations bool
	// Manque liste ce qui manque pour partir chez le client (clés de
	// catalogue) ; vide : prêt à partir.
	Manque []string
}

// Pret dit si le boîtier est prêt à partir.
func (b boitier) Pret() bool { return len(b.Manque) == 0 }

// port est un port console du boîtier, avec l'équipement qui y est branché.
type port struct {
	ID, Nom    string
	Adaptateur bool
	Repond     bool
	Vitesse    int
	Serie      string
	Equipement equipement // vide si inconnu
}

type equipement struct {
	Nom, Modele, Version string
}

// Etat rend l'état du port pour ui.Unite et la fonction cable.
func (p port) Etat() string {
	switch {
	case !p.Adaptateur:
		return "absent"
	case p.Repond:
		return "repond"
	}
	return "muet"
}

// Numero rend « 1 » pour « console1 ».
func (p port) Numero() string {
	return strings.TrimPrefix(p.ID, "console")
}

// presents rend les ports dont l'adaptateur est branché.
func (b boitier) presents() []port {
	var ps []port
	for _, p := range b.Ports {
		if p.Adaptateur {
			ps = append(ps, p)
		}
	}
	return ps
}

// CoteClient rend « 192.0.2.3/24 · Siège », ou « — ».
func (b boitier) CoteClient() string {
	var parts []string
	if len(b.Reseau.Adresses) > 0 {
		parts = append(parts, b.Reseau.Adresses[0])
	}
	if b.Reseau.Profil != "" {
		parts = append(parts, b.Reseau.Profil)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

// Consoles rend une ligne par port branché : « 1 · C9200L-24P »,
// « 2 · pas de réponse » ; vide sans port.
func (b boitier) Consoles(langue string) []string {
	var l []string
	for _, p := range b.presents() {
		switch {
		case !p.Repond:
			l = append(l, p.Numero()+" · "+i18n.T(langue, "devices.consoles.no_response"))
		case p.Equipement.Modele != "":
			l = append(l, p.Numero()+" · "+p.Equipement.Modele)
		default:
			l = append(l, p.Numero()+" · "+i18n.T(langue, "devices.consoles.responds"))
		}
	}
	return l
}

// lister rend les boîtiers non révoqués visibles par u, en ligne d'abord
// puis par nom ; seul restreint la liste à un boîtier.
func lister(ctx context.Context, d *app.Deps, u *app.Utilisateur, seul *int64) ([]boitier, error) {
	filtre, args := auth.FiltreBoitiers(u, "b")
	filtre += " AND b.revoque_le IS NULL"
	if seul != nil {
		filtre += " AND b.id = ?"
		args = append(args, *seul)
	}
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.ip_tunnel, ''), IFNULL(b.reseau_json, ''), b.vu_le,
		IFNULL(b.profil_actif, ''), IFNULL(b.profil_etat, ''), IFNULL(b.version_agent, '')
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id WHERE `+filtre, args...)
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
		if err := rows.Scan(&b.ID, &b.Nom, &site, &b.Site, &b.IPTunnel, &reseau, &b.VuLe, &b.ProfilActif, &b.ProfilEtat, &version); err != nil {
			return nil, err
		}
		b.AgentAncien = agentproto.AgentTropAncien(version)
		b.AgentSansScripts = agentproto.AgentSansScripts(version)
		b.AgentSansOperations = agentproto.AgentSansOperations(version)
		if site.Valid {
			b.SiteID = &site.Int64
		}
		if reseau != "" {
			json.Unmarshal([]byte(reseau), &b.Reseau) // un réseau illisible s'affiche vide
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
		IFNULL(p.vitesse, 0), IFNULL(p.serie, ''), IFNULL(e.nom, ''), IFNULL(e.modele, ''), IFNULL(e.version, '')
		FROM ports_console p JOIN boitiers b ON b.id = p.boitier_id
		LEFT JOIN equipements e ON e.serie = p.serie AND p.serie <> ''
		WHERE `+filtre, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p port
		if err := rows.Scan(&id, &p.ID, &p.Nom, &p.Adaptateur, &p.Repond, &p.Vitesse, &p.Serie,
			&p.Equipement.Nom, &p.Equipement.Modele, &p.Equipement.Version); err != nil {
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
		if bs[i].Manque, err = profils.PretAPartir(ctx, d, bs[i].ID); err != nil {
			return nil, err
		}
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

// comparerPorts range console2 avant console10.
func comparerPorts(a, b string) int {
	na, ea := strconv.Atoi(strings.TrimPrefix(a, "console"))
	nb, eb := strconv.Atoi(strings.TrimPrefix(b, "console"))
	if ea == nil && eb == nil && na != nb {
		return cmp.Compare(na, nb)
	}
	return cmp.Compare(a, b)
}

func pageParc(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	bs, err := lister(r.Context(), d, app.UtilisateurDe(r.Context()), nil)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "parc", ui.Page{Titre: i18n.TC(r.Context(), "devices.list.title"), Nav: "boitiers", Donnees: bs})
}
