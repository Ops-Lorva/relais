package sites

import (
	"database/sql"
	"net/http"
	"slices"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
	"github.com/Ops-Lorva/relais/internal/utilisateurs"
)

// acces is a row of the Accès tab: an account and through what it sees
// the site (all sites, a group, a direct access, or the default site,
// open to all technicians). An account that sees it through several
// paths has one row per path; at the default site, only one. Client
// accounts are not among them: they have their own section.
type acces struct {
	ID          int64
	Nom, Role   string
	Actif       bool
	Tous        bool
	Techniciens bool
	GroupeID    int64
	Groupe      string
}

type vueAcces struct {
	Tete   fiche.TeteSite
	Lignes []acces
	// Clients: the client accounts granted the site; Invite, the
	// invitation that has just gone out (Lien: shown this one time only);
	// Ko: Message is an error; Email, the address typed.
	Clients []utilisateurs.Client
	Invite  *utilisateurs.ClientInvited
	Ko      bool
	Email   string
	// Langue: the new client's language, the inviter's by default; Langues,
	// those offered, each named in its own language.
	Langue  string
	Langues []langueClient
	// Desactives: ?disabled=1, disabled accounts listed too; NbDesactives
	// counts them, the filter is offered only when there are some.
	Desactives   bool
	NbDesactives int
}

// langueClient is a language of the invitation form.
type langueClient struct{ Code, Nom string }

// pageAcces serves GET /sites/{id}/access.
func pageAcces(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherAcces(w, r, d, http.StatusOK, "", vueAcces{})
}

// afficherAcces renders the Accès tab with a message and, in v, the
// Clients section's outcome.
func afficherAcces(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, v vueAcces) {
	t, ok := tete(w, r, d, "access")
	if !ok {
		return
	}
	v.Tete = t
	// Per account: all sites, then the groups by name, then the direct
	// access. Default site: every other account, "all technicians".
	autres := `SELECT u.id, u.nom, u.role, u.actif, 0, 0, IFNULL(o.groupe_id, 0), IFNULL(g.nom, '') FROM sites_ouverts o
			JOIN utilisateurs u ON u.id = o.utilisateur_id LEFT JOIN groupes_sites g ON g.id = o.groupe_id
			WHERE o.site_id = ? AND u.role <> 'admin' AND u.tous_sites = 0 AND u.client = 0`
	args := []any{t.ID}
	if t.ParDefaut {
		autres = `SELECT u.id, u.nom, u.role, u.actif, 0, 1, 0, '' FROM utilisateurs u
			WHERE u.role <> 'admin' AND u.tous_sites = 0 AND u.client = 0`
		args = nil
	}
	if err := parcourir(r.Context(), d, `SELECT id, nom, role, actif, tous, techniciens, groupe_id, groupe FROM (
		SELECT u.id, u.nom, u.role, u.actif, 1 AS tous, 0 AS techniciens, 0 AS groupe_id, '' AS groupe FROM utilisateurs u
			WHERE (u.role = 'admin' OR u.tous_sites = 1) AND u.client = 0
		UNION ALL
		`+autres+`
		) ORDER BY nom COLLATE NOCASE, id, tous DESC, groupe = '', groupe COLLATE NOCASE`, args, func(rows *sql.Rows) error {
		var a acces
		if err := rows.Scan(&a.ID, &a.Nom, &a.Role, &a.Actif, &a.Tous, &a.Techniciens, &a.GroupeID, &a.Groupe); err != nil {
			return err
		}
		v.Lignes = append(v.Lignes, a)
		return nil
	}); err != nil {
		erreurInterne(w, r, err)
		return
	}
	var err error
	if v.Clients, err = utilisateurs.SiteClients(r.Context(), d, t.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Desactives = r.URL.Query().Get("disabled") == "1"
	desactives := map[int64]bool{}
	v.Lignes = slices.DeleteFunc(v.Lignes, func(a acces) bool {
		if !a.Actif {
			desactives[a.ID] = true
		}
		return !a.Actif && !v.Desactives
	})
	v.Clients = slices.DeleteFunc(v.Clients, func(c utilisateurs.Client) bool {
		if !c.Actif {
			desactives[c.ID] = true
		}
		return !c.Actif && !v.Desactives
	})
	v.NbDesactives = len(desactives)
	if !slices.Contains(i18n.Langues, v.Langue) {
		v.Langue = i18n.LangueDe(r.Context())
	}
	for _, l := range i18n.Langues {
		v.Langues = append(v.Langues, langueClient{Code: l, Nom: i18n.T(l, "profile.language.name")})
	}
	ui.Afficher(w, r, gabarits, "acces", ui.Page{Code: code, Titre: t.Nom, Nav: "sites", Message: message, Donnees: v})
}
