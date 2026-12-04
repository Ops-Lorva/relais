// Package stockagedistant tient le stockage de chaque équipement distant
// (systèmes de fichiers, fichiers en service, inactifs, autres) lu par
// @stockage et @fichier, et dit si un fichier rentre (jalon 6, tâche 3).
//
// Suppression sur l'équipement : jamais sans case d'accord explicite, et
// seulement des fichiers inactif de la dernière lecture. stockagedistant
// n'importe pas equipements (qui l'importe pour Ingerer) : sa relecture
// passe par executions.ScriptDeRole et LancerSysteme.
package stockagedistant

import (
	"context"
	"embed"
	"errors"
	"net/http"
	"strings"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/transferts"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// États d'un fichier (lignes.Etats).
const (
	EtatEnService = "en_service"
	EtatInactif   = "inactif"
	EtatAutre     = "autre"
)

var (
	// ErrIntrouvable : équipement inconnu ou invisible pour l'utilisateur.
	ErrIntrouvable = errors.New("stockagedistant: équipement introuvable")
	// ErrSansAccord : suppression demandée sans la case d'accord.
	ErrSansAccord = errors.New("stockagedistant: suppression sans accord")
	// ErrAucunFichier : suppression sans fichier choisi.
	ErrAucunFichier = errors.New("stockagedistant: aucun fichier choisi")
	// ErrNonInactif : un fichier choisi n'est pas inactif dans la dernière
	// lecture (en service, autre, inconnu ou nom illisible).
	ErrNonInactif = errors.New("stockagedistant: fichier non inactif")
	// ErrIndisponible : l'équipement n'est pas joignable par un boîtier
	// (candidat, famille inconnue, aucune connexion).
	ErrIndisponible = errors.New("stockagedistant: équipement non joignable")
	// ErrSansConsole : l'équipement n'est branché à aucun port console ;
	// par son adresse de gestion, SSH exigerait un identifiant du coffre.
	ErrSansConsole = errors.New("stockagedistant: équipement sans console")
	// ErrOccupe : une opération préparée tourne sur le boîtier.
	ErrOccupe = errors.New("stockagedistant: opération en cours sur le boîtier")
	// ErrInterdit : l'utilisateur voit l'équipement mais n'est ni admin ni
	// technicien de son site (client, lecture seule…).
	ErrInterdit = errors.New("stockagedistant: action réservée aux techniciens du site")
	// ErrAgentAncien : l'agent du boîtier précède
	// agentproto.VersionAgentOperations et ne remonte pas les lignes
	// @stockage.
	ErrAgentAncien = errors.New("stockagedistant: agent antérieur à 0.6.0")
)

// peutAgir dit si u peut relire ou supprimer sur un équipement du site
// siteID : admin, ou technicien de tous les sites ou de ce site nommément
// (équipement sans site : admin seulement). Tout autre rôle est refusé :
// auth.PeutAgir.
func peutAgir(u *app.Utilisateur, siteID *int64) bool {
	return auth.PeutAgir(u, siteID)
}

// Fichier est un fichier lu sur l'équipement (@fichier).
type Fichier struct {
	FS, Nom string
	Taille  int64
	Etat    string // lignes.Etats : en_service, inactif, autre
}

// Chemin rend le chemin du fichier sur l'équipement (« flash:nom »), tel
// que le reçoit le paramètre supprimer du script inventaire-stockage.
func (f Fichier) Chemin() string { return strings.TrimSuffix(f.FS, ":") + ":" + f.Nom }

// Register monte la page du stockage d'un équipement, sa relecture et la
// suppression, et donne Rentre à « Envoyer vers » de la bibliothèque.
func Register(mux *http.ServeMux, d *app.Deps) {
	transferts.DefinirPlace(d, func(ctx context.Context, d *app.Deps, equipementID, taille int64) (bool, int64, []string, error) {
		ok, manque, l, err := Rentre(ctx, d, equipementID, taille)
		var c []string
		for _, f := range l {
			c = append(c, f.Chemin())
		}
		return ok, manque, c, err
	})
	mux.HandleFunc("GET /equipment/{id}/storage", func(w http.ResponseWriter, r *http.Request) { page(w, r, d) })
	mux.HandleFunc("POST /equipment/{id}/storage/read", func(w http.ResponseWriter, r *http.Request) { relire(w, r, d) })
	// Suppression : action destructrice, session élevée exigée.
	mux.HandleFunc("POST /equipment/{id}/storage/delete", auth.ExigerElevation(d, func(w http.ResponseWriter, r *http.Request) { supprimer(w, r, d) }))
}

// equipement est ce que le paquet lit d'un équipement.
type equipement struct {
	ID        int64
	Nom       string
	boitierID int64
	siteID    *int64
	famille   string
	candidat  bool
	connexion string
	// adresseSeule : sans console, joignable seulement par son adresse de
	// gestion (SSH, qui exigerait un identifiant).
	adresseSeule bool
}

// visible rend l'équipement s'il est visible par u (site de l'équipement,
// à défaut celui de son boîtier) ; ErrIntrouvable sinon.
func visible(ctx context.Context, d *app.Deps, u *app.Utilisateur, id int64) (equipement, error) {
	e, err := lireEquipement(ctx, d, id)
	if err != nil {
		return e, err
	}
	if !auth.PeutVoirSite(u, e.siteID) {
		return equipement{}, ErrIntrouvable
	}
	return e, nil
}
