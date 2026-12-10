package tunnel

// /settings/network page: tunnel network, hub key, peers and
// renumbering. The package does not import auth (which may import tunnel
// for the installation wizard): admin access is checked here.

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabarits embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var pages = ui.Analyser(gabarits, "gabarits/*.html")

// Register mounts /settings/network (admin).
func Register(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /settings/network", admin(func(w http.ResponseWriter, r *http.Request) {
		afficherReseau(w, r, d, vueReseau{}, http.StatusOK, "")
	}))
	mux.HandleFunc("POST /settings/network", admin(func(w http.ResponseWriter, r *http.Request) { changerReseau(w, r, d) }))
}

func admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !app.UtilisateurDe(r.Context()).Peut(droits.ReglagesGerer) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(r.Context(), "auth.error.forbidden"))
			return
		}
		h(w, r)
	}
}

// tunnelDe returns the hub's tunnel; failing that (other packages'
// tests), an inactive tunnel on the same database.
func tunnelDe(d *app.Deps) *Tunnel {
	if t, ok := d.Tunnel.(*Tunnel); ok {
		return t
	}
	t, _ := New(d)
	return t
}

// vuePage is the page's data.
type vueReseau struct {
	Actif       bool
	Courant     string
	ClePublique string
	PointAcces  string
	Port        int
	Pairs       []pairVu
	Renum       EtatRenumerotation
	Saisi       string   // network from the form
	Proposes    []string // offered free networks
	Conflits    []conflitVu
	Rebond      *VueRebond // nil: no "Rebond SSH" card
}

// VueRebond is the page's "Rebond SSH" card.
type VueRebond struct {
	Coupe     bool   // RELAIS_SSH_LISTEN=off
	Ecoute    string // address of the open listener, empty if there is none
	Empreinte string // of the host key, SHA256:…
	Adresse   string // chosen published address, empty: Defaut
	Defaut    string // default published address
	Port      string // listening port
}

// Rebond renders the "Rebond SSH" card. It is set by the bastion package,
// which tunnel cannot import (bastion imports auth, which imports tunnel);
// nil, the page has no card.
var Rebond func(ctx context.Context, d *app.Deps) (*VueRebond, error)

type pairVu struct {
	ID        int64
	Nom, IP   string
	Handshake time.Time // zero: never
}

type conflitVu struct {
	Reseau, Source string
}

// EnAttente returns the names of the boxes that have not switched over.
func (v vueReseau) EnAttente() string { return strings.Join(v.Renum.Attente, ", ") }

// Afficher displays the page with an error message (empty: none).
func Afficher(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	afficherReseau(w, r, d, vueReseau{}, code, message)
}

func afficherReseau(w http.ResponseWriter, r *http.Request, d *app.Deps, v vueReseau, code int, message string) {
	ctx := r.Context()
	t := tunnelDe(d)
	courant, _, err := t.Reseaux(ctx)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v.Actif, v.Courant, v.ClePublique = t.Actif(), courant.String(), t.ClePublique()
	v.PointAcces, v.Port = d.Cfg.WGEndpoint, d.Cfg.WGPort
	if v.Saisi == "" {
		v.Saisi = v.Courant
	}
	if p, err := Proposer(ctx, d); err == nil && p != courant {
		v.Proposes = append(v.Proposes, p.String())
	}
	if v.Renum, err = t.Renumerotation(ctx); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if v.Pairs, err = listerPairs(ctx, d, t); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if Rebond != nil {
		if v.Rebond, err = Rebond(ctx, d); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	ui.Afficher(w, r, pages, "reseau", ui.Page{Code: code, Titre: i18n.TC(ctx, "ui.settings.network"), Nav: "reglages", Donnees: v, Message: message})
}

// listerPairs returns the non-revoked boxes that have a tunnel address,
// with their peer's last handshake; not the lite boxes, which have no
// peer.
func listerPairs(ctx context.Context, d *app.Deps, t *Tunnel) ([]pairVu, error) {
	etats := t.EtatPairs()
	lignes, err := d.DB.QueryContext(ctx, `
		SELECT id, nom, ip_tunnel FROM boitiers
		WHERE revoque_le IS NULL AND ip_tunnel IS NOT NULL AND ip_tunnel <> '' AND mode != ? ORDER BY nom COLLATE NOCASE`, agentproto.ModeLite)
	if err != nil {
		return nil, err
	}
	defer lignes.Close()
	var r []pairVu
	for lignes.Next() {
		var id int64
		var p pairVu
		if err := lignes.Scan(&id, &p.Nom, &p.IP); err != nil {
			return nil, err
		}
		p.ID, p.Handshake = id, etats[id].DernierHandshake
		r = append(r, p)
	}
	return r, lignes.Err()
}

// changerReseau serves POST /settings/network. A network that overlaps a
// known network is only written with force=1 ("Changer quand même").
func changerReseau(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	saisi := strings.TrimSpace(r.PostFormValue("network"))
	v := vueReseau{Saisi: saisi}
	p, err := netip.ParsePrefix(saisi)
	if err == nil {
		err = ValiderReseau(p)
	}
	if err != nil {
		afficherReseau(w, r, d, v, http.StatusBadRequest, i18n.TC(ctx, "settings.network.error.invalid"))
		return
	}
	if r.PostFormValue("force") != "1" {
		conflits, err := Chevauchements(ctx, d, p)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		if len(conflits) > 0 {
			for _, c := range conflits {
				v.Conflits = append(v.Conflits, conflitVu{Reseau: c.Reseau.String(), Source: SourceLisible(ctx, c.Source)})
			}
			afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.overlap"))
			return
		}
	}
	t := tunnelDe(d)
	avant, _, err := t.Reseaux(ctx)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	err = t.ChangerReseau(ctx, u, p)
	switch {
	case errors.Is(err, ErrRenumerotationEnCours):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.in_progress"))
		return
	case errors.Is(err, ErrInactif):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.inactive"))
		return
	case errors.Is(err, ErrReseauPlein):
		afficherReseau(w, r, d, v, http.StatusConflict, i18n.TC(ctx, "settings.network.error.full"))
		return
	case err != nil:
		erreurInterne(w, r, err)
		return
	}
	if p != avant {
		if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.tunnel_network_changed", avant.String()+" → "+p.String()); err != nil {
			log.Printf("tunnel: journal : %v", err)
		}
		d.Evenements.Publier(evenements.Evenement{
			Type: evenements.ReglagesModifies, ActeurID: &u.ID, Acteur: u.Nom,
			Detail: map[string]string{"tunnel_reseau": p.String()},
		})
	}
	http.Redirect(w, r, "/settings/network", http.StatusSeeOther)
}

// SourceLisible translates a conflict's source ("hote", "conteneur",
// "boitier:<nom>").
func SourceLisible(ctx context.Context, s string) string {
	switch {
	case s == "hote":
		return i18n.TC(ctx, "settings.network.conflict.host")
	case s == "conteneur":
		return i18n.TC(ctx, "settings.network.conflict.container")
	case strings.HasPrefix(s, "boitier:"):
		return i18n.TC(ctx, "settings.network.conflict.device", strings.TrimPrefix(s, "boitier:"))
	}
	return s
}

// Avancement returns "faits/total".
func (e EtatRenumerotation) Avancement() string {
	return strconv.Itoa(e.Faits) + "/" + strconv.Itoa(e.Total)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("tunnel: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
