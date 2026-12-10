// Package majagent updates the boxes' agent from the hub: available
// versions (agent-* Releases or uploaded .deb), signature, progressive
// deployment (auto policy) or box by box (manual), tracked through
// maj.etat.
//
// A package is only served to a box (GET /agent/v1/updates/{id}) if it is
// signed, of the box's architecture and of the version targeted for it
// (boitiers.version_cible, set when maj.agent is sent).
package majagent

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/reglages"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

var (
	// ErrIntrouvable: unknown version, package, deployment or box.
	ErrIntrouvable = errors.New("majagent: introuvable")
	// ErrSommes: package absent from the APT repository's signed index, or
	// different (internal/depotapt).
	ErrSommes = errors.New("majagent: paquet non authentifié par le dépôt APT signé")
	// ErrPaquet: name (relais-agent_<version>_<arch>.deb), version,
	// architecture or content refused.
	ErrPaquet = errors.New("majagent: paquet refusé")
	// ErrPaquetExiste: another package of the same version and architecture
	// is already kept.
	ErrPaquetExiste = errors.New("majagent: paquet déjà présent, différent")
	// ErrNonSigne: no signed package for this version.
	ErrNonSigne = errors.New("majagent: version non signée")
	// ErrHorsLigne: the box is not connected.
	ErrHorsLigne = errors.New("majagent: boîtier hors ligne")
	// ErrGitHub: list of Releases unreadable or unreachable.
	ErrGitHub = errors.New("majagent: GitHub injoignable")
	// ErrAgentAncien, ErrArchInconnue, ErrSansPaquet: the box is set aside
	// from the deployment (RaisonAgentAncien, RaisonArchInconnue,
	// RaisonSansPaquet).
	ErrAgentAncien  = errors.New("majagent: agent antérieur à 0.5.0")
	ErrArchInconnue = errors.New("majagent: architecture du boîtier inconnue")
	ErrSansPaquet   = errors.New("majagent: pas de paquet signé pour l'architecture du boîtier")
	// ErrPlusRecent: the box runs a more recent version than the
	// deployment's (RaisonPlusRecent); it would refuse to go back to it.
	ErrPlusRecent = errors.New("majagent: le boîtier tourne une version plus récente")
	// ErrLite: a lite box is never updated by the hub (RaisonLite).
	ErrLite = errors.New("majagent: lite box, updated on its server")
)

// Timeouts of the progressive deployment (decision 7).
const (
	// DelaiLot: wait without failure after the last sending or the last
	// success before the next batch.
	DelaiLot = 10 * time.Minute
	// TailleLot: boxes per batch after the first.
	TailleLot = 5
	// DelaiSansReponse: an online box that reports nothing during this delay
	// has failed.
	DelaiSansReponse = 30 * time.Minute
	// pas: frequency of Demarrer.
	pas = 30 * time.Second
)

func logf(format string, args ...any) { log.Printf("majagent: "+format, args...) }

// service holds a hub's deployments: sendings, reported states and
// cached list of Releases.
type service struct {
	d          *app.Deps
	maintenant func() time.Time

	mu sync.Mutex // one deployment step at a time

	cache struct {
		sync.Mutex
		le       time.Time
		releases []Release
		err      error
	}
}

// services holds the service of each Deps: Register and Demarrer share
// the same one.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

// demarrer returns d's service, created and subscribed to the boxes on
// the first call.
func demarrer(d *app.Deps) *service {
	services.Lock()
	defer services.Unlock()
	if s := services.m[d]; s != nil {
		return s
	}
	s := &service{d: d, maintenant: time.Now}
	services.m[d] = s
	if d.Agents != nil {
		d.Agents.SurMessage(agentproto.TMajEtat, s.recevoirEtat)
		d.Agents.SurConnexion(s.connexion)
	}
	return s
}

func init() { reglages.CarteAgent = carte }

// Register mounts /settings/devices/versions and the actions of
// /settings/agent (admin), and listens to maj.etat.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := demarrer(d)
	avec := func(h func(http.ResponseWriter, *http.Request, *service)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, s) }
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *service)) http.HandlerFunc {
		return gerer(auth.ExigerElevation(d, avec(h)))
	}
	mux.HandleFunc("GET /settings/agent", gerer(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/devices", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("GET /settings/devices/versions", gerer(avec(pageVersions)))
	// Retrieving and uploading make nothing deployable without a signature:
	// no elevation (the multipart form would not carry it).
	mux.HandleFunc("POST /settings/agent/fetch", gerer(avec(recupererHTTP)))
	mux.HandleFunc("POST /settings/agent/upload", gerer(avec(televerserHTTP)))
	mux.HandleFunc("POST /settings/agent/sign", eleve(signerHTTP))
	mux.HandleFunc("POST /settings/agent/deploy", eleve(lancerHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/resume", eleve(reprendreHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/stop", eleve(arreterHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/devices/{boitier}/update", eleve(mettreAJourHTTP))
}

// Demarrer moves the deployments in progress forward (batches, stop at
// the first failure) until the end of ctx.
func Demarrer(ctx context.Context, d *app.Deps) {
	s := demarrer(d)
	go func() {
		t := time.NewTicker(pas)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.avancer(ctx)
			}
		}
	}()
}

// journaliser writes a log line; an error is only noted.
func journaliser(ctx context.Context, d *app.Deps, u *app.Utilisateur, boitierID *int64, action, detail string) {
	var id *int64
	nom := "système"
	if u != nil {
		id, nom = &u.ID, u.Nom
	}
	if err := journal.Ecrire(ctx, d.DB, id, nom, boitierID, action, detail); err != nil {
		logf("journal : %v", err)
	}
}
