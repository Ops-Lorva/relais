// Package configs garde l'historique des configurations de chaque
// équipement (chiffré au repos), les compare et masque leurs secrets
// (jalon 6, décision 3, tâche 2).
//
// Une configuration vient d'un dépôt typé de relais_deposer (en-tête
// agentproto.EnteteTypeDepot, reçu par executions.HandlerDepots) ou d'un
// dépôt TFTP remonté par le boîtier (POST
// /agent/v1/depots?origine=tftp, HandlerTFTP). configs n'importe ni
// executions ni equipements : l'équipement se lit en base.
package configs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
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
	"github.com/Ops-Lorva/relais/internal/tunnel"
)

// Register monte les pages des configurations.
func Register(mux *http.ServeMux, d *app.Deps) { monter(mux, d) }

// Deposer garde une configuration déposée par le boîtier : execID
// l'exécution qui l'a produite ("" : dépôt TFTP remonté, origine tftp),
// nom le nom du fichier, typ agentproto.TypeDepotRunning, TypeDepotStartup
// ou TypeDepotAutre ("" pour un dépôt TFTP : déduit du nom). Rattachée à
// l'équipement joint par l'exécution, sinon à celui du boîtier ou de son
// site dont le hostname figure dans le fichier, sinon « à classer ».
// Identique à la précédente de l'équipement et du type (SHA-256) : pas de
// nouvelle version, revue_le avancé.
func Deposer(ctx context.Context, d *app.Deps, boitierID int64, execID string, nom, typ string, r io.Reader) error {
	return deposer(ctx, d, boitierID, execID, nom, typ, r)
}

// HandlerTFTP sert POST /agent/v1/depots?origine=tftp : un fichier écrit
// par un équipement en TFTP sur le boîtier (agentproto.FichierDepose
// annoncé avant), en-têtes agentproto.EnteteNom et EnteteSHA256 (et
// EnteteTypeDepot, facultatif), rangé par Deposer. 201 gardé (ou
// identique au précédent) ; 400 en-tête absent ou mal formé, empreinte
// fausse ; 401 jeton refusé ; 413 trop gros.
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
		if err := Deposer(r.Context(), d, boitierID, "", nom, typ, bytes.NewReader(contenu)); err != nil {
			if errors.Is(err, ErrTropGrosse) {
				http.Error(w, "fichier trop gros", http.StatusRequestEntityTooLarge)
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
