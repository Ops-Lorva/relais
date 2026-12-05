// Package configs range les configurations sauvegardées en fichiers du
// site (refonte 0.7) : <nom d'hôte>_<AAAA-MM-JJ>_<HHMM>.cfg dans le
// dossier sensible « Configurations » du site, chiffré au repos comme tout
// fichier de la bibliothèque ; téléchargement sous élévation, journalisé
// (bibliotheque). Il convertit au démarrage les configurations de la 0.6
// (archive_configs) et redirige leurs anciennes adresses.
//
// Une configuration vient d'un dépôt typé de relais_deposer (en-tête
// agentproto.EnteteTypeDepot, reçu par executions.HandlerDepots) ou d'un
// dépôt TFTP remonté par le boîtier (POST
// /agent/v1/depots?origine=tftp, HandlerTFTP). configs n'importe pas
// executions.
package configs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Le catalogue garde les libellés du journal (configs.audit.*), y compris
// ceux des lignes écrites par la 0.6.
//
//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Register monte les redirections des anciennes adresses /configs….
func Register(mux *http.ServeMux, d *app.Deps) { monterRedirections(mux, d) }

// Deposer range une configuration déposée par le boîtier et rend le
// fichier de la bibliothèque créé (0 : rien de rangé). execID est
// l'exécution qui l'a produite ("" : dépôt TFTP remonté), nom le nom du
// dépôt, typ agentproto.TypeDepotRunning, TypeDepotStartup ou
// TypeDepotAutre ("" pour un dépôt TFTP : déduit du nom).
//
// Nom du fichier : nom d'hôte de la ligne hostname du fichier
// (invite.Propre), sinon nom affiché de la connexion de l'exécution, sinon
// « config » ; date et heure dans le fuseau du hub (reglages.Fuseau) ; startup
// suffixé « -startup », autre « -autre » ; un nom déjà pris prend « -2 », « -3 »…. Rangé
// dans le dossier Configurations, sensible, du site de l'exécution (à
// défaut du boîtier) ; boîtier sans site : rien de rangé pour une
// exécution (le dépôt lui reste attaché), dossier des configurations sans
// site pour un dépôt TFTP. Le nom d'hôte lu est noté sur la connexion de
// l'exécution (nom lu, jamais nom choisi).
func Deposer(ctx context.Context, d *app.Deps, boitierID int64, execID string, nom, typ string, r io.Reader) (int64, error) {
	return deposer(ctx, d, boitierID, execID, nom, typ, r, false)
}

// HandlerTFTP sert POST /agent/v1/depots?origine=tftp : un fichier écrit
// par un équipement en TFTP sur le boîtier (agentproto.FichierDepose
// annoncé avant), en-têtes agentproto.EnteteNom et EnteteSHA256 (et
// EnteteTypeDepot, facultatif), rangé par Deposer : chaque dépôt fait un
// fichier. Depuis l'agent 1.0.0, le paramètre agentproto.ParamExecutionDepot
// donne l'exécution dont la fenêtre a admis le dépôt : rangé avec son site,
// sans la marque « déposé par le réseau », que garde un dépôt sans
// exécution (agent plus ancien). 201 gardé ; 400 en-tête ou exécution mal
// formés, empreinte fausse ; 401 jeton refusé ; 404 exécution d'un autre
// boîtier, ou du hub inconnue ; 413 trop gros.
func HandlerTFTP(d *app.Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		boitierID, _, ok := tunnel.BoitierDuJeton(w, r, d)
		if !ok {
			return
		}
		nom, ok := nomDepot(r.Header.Get(agentproto.EnteteNom))
		if !ok {
			http.Error(w, "nom absent ou refusé", http.StatusBadRequest)
			return
		}
		exec := r.URL.Query().Get(agentproto.ParamExecutionDepot)
		if exec != "" && !agentproto.IDExecutionValide(exec) {
			http.Error(w, "exécution mal formée", http.StatusBadRequest)
			return
		}
		typ := r.Header.Get(agentproto.EnteteTypeDepot)
		if typ != "" && !agentproto.TypeDepotValide(typ) {
			http.Error(w, "type refusé", http.StatusBadRequest)
			return
		}
		attendue, err := hex.DecodeString(r.Header.Get(agentproto.EnteteSHA256))
		if err != nil || len(attendue) != sha256.Size {
			http.Error(w, "empreinte absente ou mal formée", http.StatusBadRequest)
			return
		}
		if r.ContentLength > tailleMax {
			http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
			return
		}
		contenu, err := io.ReadAll(io.LimitReader(r.Body, tailleMax+1))
		if err != nil {
			http.Error(w, "corps illisible", http.StatusBadRequest)
			return
		}
		if int64(len(contenu)) > tailleMax {
			http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
			return
		}
		somme := sha256.Sum256(contenu)
		if subtle.ConstantTimeCompare(somme[:], attendue) != 1 {
			http.Error(w, "empreinte fausse", http.StatusBadRequest)
			return
		}
		if _, err := deposer(r.Context(), d, boitierID, exec, nom, typ, bytes.NewReader(contenu), true); err != nil {
			if errors.Is(err, ErrTropGrosse) {
				http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
				return
			}
			if errors.Is(err, ErrExecution) {
				http.Error(w, "exécution inconnue", http.StatusNotFound)
				return
			}
			log.Printf("configs: dépôt TFTP %q du boîtier %d : %v", nom, boitierID, err)
			http.Error(w, "erreur interne", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
}

// nomDepot décode et contrôle le nom d'un fichier déposé : un nom simple,
// sans chemin ni caractère de contrôle, 255 octets au plus.
func nomDepot(brut string) (string, bool) {
	nom, err := url.PathUnescape(brut)
	if err != nil {
		return "", false
	}
	nom = strings.TrimSpace(nom)
	if nom == "" || nom == "." || nom == ".." || len(nom) > 255 || !utf8.ValidString(nom) ||
		strings.ContainsAny(nom, `/\`) || strings.ContainsFunc(nom, unicode.IsControl) {
		return "", false
	}
	return nom, true
}
