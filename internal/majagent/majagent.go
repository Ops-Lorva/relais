// Package majagent met à jour l'agent des boîtiers depuis le hub : versions
// disponibles (Releases agent-* ou .deb téléversé), signature, déploiement
// progressif (politique auto) ou boîtier par boîtier (manuel), suivi par
// maj.etat.
//
// Un paquet n'est servi à un boîtier (GET /agent/v1/updates/{id}) que s'il
// est signé, de l'architecture du boîtier et de la version visée pour lui
// (boitiers.version_cible, posée à l'envoi de maj.agent).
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
	// ErrIntrouvable : version, paquet, déploiement ou boîtier inconnu.
	ErrIntrouvable = errors.New("majagent: introuvable")
	// ErrSommes : paquet absent de l'index signé du dépôt APT, ou
	// différent (internal/depotapt).
	ErrSommes = errors.New("majagent: paquet non authentifié par le dépôt APT signé")
	// ErrPaquet : nom (relais-agent_<version>_<arch>.deb), version,
	// architecture ou contenu refusés.
	ErrPaquet = errors.New("majagent: paquet refusé")
	// ErrPaquetExiste : un autre paquet de même version et architecture
	// est déjà gardé.
	ErrPaquetExiste = errors.New("majagent: paquet déjà présent, différent")
	// ErrNonSigne : aucun paquet signé pour cette version.
	ErrNonSigne = errors.New("majagent: version non signée")
	// ErrHorsLigne : le boîtier n'est pas connecté.
	ErrHorsLigne = errors.New("majagent: boîtier hors ligne")
	// ErrGitHub : liste des Releases illisible ou injoignable.
	ErrGitHub = errors.New("majagent: GitHub injoignable")
	// ErrAgentAncien, ErrArchInconnue, ErrSansPaquet : le boîtier est
	// écarté du déploiement (RaisonAgentAncien, RaisonArchInconnue,
	// RaisonSansPaquet).
	ErrAgentAncien  = errors.New("majagent: agent antérieur à 0.5.0")
	ErrArchInconnue = errors.New("majagent: architecture du boîtier inconnue")
	ErrSansPaquet   = errors.New("majagent: pas de paquet signé pour l'architecture du boîtier")
	// ErrPlusRecent : le boîtier tourne une version plus récente que celle
	// du déploiement (RaisonPlusRecent) ; il refuserait d'y revenir.
	ErrPlusRecent = errors.New("majagent: le boîtier tourne une version plus récente")
)

// Délais du déploiement progressif (décision 7).
const (
	// DelaiLot : attente sans échec après le dernier envoi ou le dernier
	// succès avant le lot suivant.
	DelaiLot = 10 * time.Minute
	// TailleLot : boîtiers par lot après le premier.
	TailleLot = 5
	// DelaiSansReponse : un boîtier en ligne qui ne remonte rien pendant
	// ce délai est en échec.
	DelaiSansReponse = 30 * time.Minute
	// pas : fréquence de Demarrer.
	pas = 30 * time.Second
)

func logf(format string, args ...any) { log.Printf("majagent: "+format, args...) }

// service tient les déploiements d'un hub : envois, états remontés et
// liste des Releases mise en cache.
type service struct {
	d          *app.Deps
	maintenant func() time.Time

	mu sync.Mutex // un pas de déploiement à la fois

	cache struct {
		sync.Mutex
		le       time.Time
		releases []Release
		err      error
	}
}

// services tient le service de chaque Deps : Register et Demarrer
// partagent le même.
var services = struct {
	sync.Mutex
	m map[*app.Deps]*service
}{m: map[*app.Deps]*service{}}

// demarrer rend le service de d, créé et abonné aux boîtiers au premier
// appel.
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

// Register monte /settings/devices/versions et les actions de
// /settings/agent (admin), et écoute maj.etat.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := demarrer(d)
	avec := func(h func(http.ResponseWriter, *http.Request, *service)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, s) }
	}
	eleve := func(h func(http.ResponseWriter, *http.Request, *service)) http.HandlerFunc {
		return auth.Admin(auth.ExigerElevation(d, avec(h)))
	}
	mux.HandleFunc("GET /settings/agent", auth.Admin(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/devices", http.StatusMovedPermanently)
	}))
	mux.HandleFunc("GET /settings/devices/versions", auth.Admin(avec(pageVersions)))
	// Récupérer et téléverser ne rendent rien déployable sans signature :
	// pas d'élévation (le formulaire multipart ne la porterait pas).
	mux.HandleFunc("POST /settings/agent/fetch", auth.Admin(avec(recupererHTTP)))
	mux.HandleFunc("POST /settings/agent/upload", auth.Admin(avec(televerserHTTP)))
	mux.HandleFunc("POST /settings/agent/sign", eleve(signerHTTP))
	mux.HandleFunc("POST /settings/agent/deploy", eleve(lancerHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/resume", eleve(reprendreHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/stop", eleve(arreterHTTP))
	mux.HandleFunc("POST /settings/agent/deployments/{id}/devices/{boitier}/update", eleve(mettreAJourHTTP))
}

// Demarrer fait avancer les déploiements en cours (lots, arrêt au premier
// échec) jusqu'à la fin de ctx.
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

// journaliser écrit une ligne du journal ; une erreur est seulement
// notée.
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
