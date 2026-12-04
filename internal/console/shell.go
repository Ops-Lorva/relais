package console

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// pageShellDonnees est la donnée du gabarit shell.
type pageShellDonnees struct {
	ID      int64
	Nom     string
	Site    string
	EnLigne bool
	// Ancien : l'agent précède agentproto.VersionAgentMin et ne sert pas
	// le shell.
	Ancien bool
}

// Titre rend « Relais-04 · Clinique Nord » ou « Relais-04 ».
func (p pageShellDonnees) Titre() string {
	if p.Site == "" {
		return p.Nom
	}
	return p.Nom + " · " + p.Site
}

// pageShell sert GET /devices/{id}/shell : le shell du boîtier, ouvert par
// terminal.js sur /ws/terminal?type=shell. Un boîtier absent, révoqué ou
// invisible rend 404.
func pageShell(d *app.Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := pageShellDonnees{}
		var site *int64
		var version string
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			err = sql.ErrNoRows
		} else {
			err = d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), IFNULL(b.version_agent, '') FROM boitiers b
				LEFT JOIN sites s ON s.id = b.site_id WHERE b.id = ? AND b.revoque_le IS NULL`, id).Scan(&p.ID, &p.Nom, &site, &p.Site, &version)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("console: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
			return
		}
		if err != nil || !auth.PeutVoirSite(app.UtilisateurDe(ctx), site) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "console.error.not_found"))
			return
		}
		p.EnLigne = d.Agents.EnLigne(p.ID)
		p.Ancien = agentproto.AgentTropAncien(version)
		ui.Afficher(w, r, gabarits, "shell", ui.Page{Titre: p.Nom + " · Shell", Nav: "boitiers", Donnees: p})
	}
}

// Terminal dit si la page porte le terminal : boîtier en ligne, agent
// assez récent pour servir le shell.
func (p pageShellDonnees) Terminal() bool { return p.EnLigne && !p.Ancien }
