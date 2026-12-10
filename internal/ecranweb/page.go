package ecranweb

import (
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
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
	if t.Passerelle != "" && u.Peut(droits.WebLibre) {
		v.Propositions = append(v.Propositions, t.Passerelle)
	}
	if l, err := connexions.Liste(ctx, e.d, id); err == nil {
		for _, c := range l {
			if c.Adresse != "" && c.Adresse != t.Passerelle {
				v.Propositions = append(v.Propositions, c.Adresse)
			}
		}
	}
	ui.Afficher(w, r, gabarits, "web", ui.Page{Titre: t.Nom + " · " + i18n.TC(ctx, "web.title"), Nav: "boitiers", Donnees: v})
}
