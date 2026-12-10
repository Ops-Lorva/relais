// Package configs files the saved configurations as site files (0.7
// redesign): <hostname>_<YYYY-MM-DD>_<HHMM>.cfg in the site's sensitive
// "Configurations" folder, encrypted at rest like any library file;
// download under elevation, logged (bibliotheque). At startup it converts
// the 0.6 configurations (archive_configs) and redirects their old
// addresses.
//
// A configuration comes from a typed drop of relais_deposer (header
// agentproto.EnteteTypeDepot, received by executions.HandlerDepots) or
// from a TFTP drop reported by the box (POST
// /agent/v1/depots?origine=tftp, HandlerTFTP). configs does not import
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

// The catalog keeps the log's labels (configs.audit.*), including those of
// the lines written by 0.6.
//
//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

// Register mounts the redirects of the old /configs… addresses.
func Register(mux *http.ServeMux, d *app.Deps) { monterRedirections(mux, d) }

// Deposer files a configuration dropped by the box and returns the
// library file created (0: nothing filed). execID is the execution that
// produced it ("": reported TFTP drop), nom the drop's name, typ
// agentproto.TypeDepotRunning, TypeDepotStartup or TypeDepotAutre ("" for
// a TFTP drop: deduced from the name).
//
// File name: host name from the file's hostname line (invite.Propre),
// otherwise the displayed name of the execution's connection, otherwise
// "config"; date and time in the hub's time zone (reglages.Fuseau);
// startup suffixed "-startup", other "-autre"; a name already taken gets
// "-2", "-3"…. Filed in the sensitive Configurations folder of the
// execution's site (failing that, the box's); box without a site: nothing
// filed for an execution (the drop stays attached to it), folder of the
// configurations without a site for a TFTP drop. The host name read is
// recorded on the execution's connection (read name, never chosen name).
func Deposer(ctx context.Context, d *app.Deps, boitierID int64, execID string, nom, typ string, r io.Reader) (int64, error) {
	return deposer(ctx, d, boitierID, execID, nom, typ, r, false)
}

// HandlerTFTP serves POST /agent/v1/depots?origine=tftp: a file written
// by a device over TFTP on the box (agentproto.FichierDepose announced
// beforehand), headers agentproto.EnteteNom and EnteteSHA256 (and
// EnteteTypeDepot, optional), filed by Deposer: each drop makes a file.
// Since agent 1.0.0, parameter agentproto.ParamExecutionDepot gives the
// execution whose window admitted the drop: filed with its site, without
// the "dropped by the network" mark, which a drop without an execution
// (older agent) keeps. 201 kept; 400 malformed header or execution, wrong
// hash; 401 token refused; 404 execution of another box, or unknown hub
// execution; 413 too big.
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

// nomDepot decodes and checks the name of a dropped file: a simple name,
// without path or control character, 255 bytes at most.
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
