package outils

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// intervalleVeille espace les commentaires qui gardent un flux SSE ouvert.
const intervalleVeille = 25 * time.Second

// ligneExecution est une exécution lue en base.
type ligneExecution struct {
	ID      string
	Type    string
	Params  map[string]string
	Par     string // nom de l'utilisateur qui l'a lancée
	Lance   int64
	Fini    *int64
	scelle  []byte
	Erreur  string
	Capture *captureGardee
}

// captureGardee est la capture déposée pour une exécution.
type captureGardee struct {
	Nom    string
	Taille int64
	chemin string
}

// Resume décrit la demande en une ligne.
func (e ligneExecution) Resume() string { return resume(e.Type, e.Params) }

// EnCours dit si l'exécution n'a pas de fin.
func (e ligneExecution) EnCours() bool { return e.Fini == nil }

// lireExecution lit l'exécution id du boîtier, avec sa capture.
func lireExecution(ctx context.Context, d *app.Deps, boitierID int64, id string) (ligneExecution, bool, error) {
	var e ligneExecution
	var params, erreur sql.NullString
	err := d.DB.QueryRowContext(ctx, `SELECT x.id, x.type, x.params, IFNULL(u.nom, ''), x.lance_le, x.fini_le, x.resultat, x.erreur
		FROM outils_executions x LEFT JOIN utilisateurs u ON u.id = x.lance_par WHERE x.id = ? AND x.boitier_id = ?`, id, boitierID).
		Scan(&e.ID, &e.Type, &params, &e.Par, &e.Lance, &e.Fini, &e.scelle, &erreur)
	if errors.Is(err, sql.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	e.Erreur = erreur.String
	if params.Valid {
		json.Unmarshal([]byte(params.String), &e.Params)
	}
	c := &captureGardee{}
	err = d.DB.QueryRowContext(ctx, `SELECT IFNULL(nom, ''), IFNULL(taille, 0), chemin FROM captures WHERE outil_id = ? AND boitier_id = ?
		ORDER BY id DESC LIMIT 1`, id, boitierID).Scan(&c.Nom, &c.Taille, &c.chemin)
	switch {
	case err == nil:
		e.Capture = c
	case !errors.Is(err, sql.ErrNoRows):
		return e, false, err
	}
	return e, true, nil
}

// ouvrirResultat rend le résultat scellé d'une exécution, ou nil.
func ouvrirResultat(d *app.Deps, scelle []byte) (*agentproto.ResultatOutil, error) {
	if len(scelle) == 0 {
		return nil, nil
	}
	clair, err := d.Cles.Ouvrir(scelle)
	if err != nil {
		return nil, err
	}
	var r agentproto.ResultatOutil
	if err := json.Unmarshal(clair, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// vueResultat est la donnée du gabarit resultat.
type vueResultat struct {
	Tete    fiche.TeteBoitier
	Boitier boitier
	ligneExecution
	Lignes []string
	Hotes  []hote
	Motif  string // erreur traduite si elle vient du hub
}

// hote est un hôte d'un scan, ports en liste lisible.
type hote struct{ agentproto.HoteScan }

func (h hote) ListePorts() string {
	s := make([]string, len(h.Ports))
	for i, p := range h.Ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ", ")
}

// motif traduit une erreur posée par le hub (tools.end.*) ; celle d'un
// boîtier est rendue telle quelle.
func motif(ctx context.Context, erreur string) string {
	if strings.HasPrefix(erreur, "tools.end.") {
		return i18n.TC(ctx, erreur)
	}
	return erreur
}

// resultat sert GET /devices/{id}/tools/runs/{run} : la sortie en direct
// d'une exécution en cours, ou son résultat.
func (h *hub) resultat(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	e, ok, err := lireExecution(ctx, h.d, b.ID, r.PathValue("run"))
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "tools.error.not_found"))
		return
	}
	t, ok := h.teteOutils(w, r, b)
	if !ok {
		return
	}
	v := vueResultat{Tete: t, Boitier: b, ligneExecution: e, Motif: motif(ctx, e.Erreur)}
	res, err := ouvrirResultat(h.d, e.scelle)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if res != nil {
		v.Lignes = res.Lignes
		for _, x := range res.Hotes {
			v.Hotes = append(v.Hotes, hote{x})
		}
	}
	titre := b.Nom + " · " + i18n.TC(ctx, "tools."+e.Type)
	ui.Afficher(w, r, gabarits, "resultat", ui.Page{Titre: titre, Nav: "boitiers", Donnees: v, Refaite: true})
}

// flux sert GET /devices/{id}/tools/runs/{run}/events en text/event-stream :
// un événement « ligne » par ligne de sortie, puis « fin ». Une exécution
// finie rend « fin » tout de suite.
func (h *hub) flux(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	id := r.PathValue("run")
	if _, ok, err := lireExecution(ctx, h.d, b.ID, id); err != nil {
		erreurInterne(w, r, err)
		return
	} else if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "tools.error.not_found"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	vider := func() {}
	if f, ok := w.(http.Flusher); ok {
		vider = f.Flush
	}
	e := h.execution(b.ID, id)
	if e == nil {
		fmt.Fprint(w, "event: fin\ndata: fin\n\n")
		return
	}
	veille := time.NewTicker(intervalleVeille)
	defer veille.Stop()
	curseur := 0 // lignes déjà envoyées, depuis le début de l'exécution
	for {
		e.mu.Lock()
		if curseur < e.perdues {
			curseur = e.perdues
		}
		lignes := append([]string(nil), e.lignes[curseur-e.perdues:]...)
		curseur += len(lignes)
		signal, fini := e.signal, e.fini
		e.mu.Unlock()
		for _, l := range lignes {
			fmt.Fprintf(w, "event: ligne\ndata: %s\n\n", l)
		}
		if fini {
			fmt.Fprint(w, "event: fin\ndata: fin\n\n")
			return
		}
		vider()
		select {
		case <-ctx.Done():
			return
		case <-signal:
		case <-veille.C:
			fmt.Fprint(w, ": veille\n\n")
		}
	}
}

// historique rend les dernières exécutions du boîtier.
func historique(ctx context.Context, d *app.Deps, boitierID int64) ([]ligneExecution, error) {
	rows, err := d.DB.QueryContext(ctx, `SELECT x.id, x.type, x.params, IFNULL(u.nom, ''), x.lance_le, x.fini_le, IFNULL(x.erreur, ''),
		EXISTS (SELECT 1 FROM captures c WHERE c.outil_id = x.id AND c.boitier_id = x.boitier_id)
		FROM outils_executions x LEFT JOIN utilisateurs u ON u.id = x.lance_par
		WHERE x.boitier_id = ? ORDER BY x.lance_le DESC, x.rowid DESC LIMIT 30`, boitierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var l []ligneExecution
	for rows.Next() {
		var e ligneExecution
		var params sql.NullString
		var capture bool
		if err := rows.Scan(&e.ID, &e.Type, &params, &e.Par, &e.Lance, &e.Fini, &e.Erreur, &capture); err != nil {
			return nil, err
		}
		if params.Valid {
			json.Unmarshal([]byte(params.String), &e.Params)
		}
		if capture {
			e.Capture = &captureGardee{}
		}
		l = append(l, e)
	}
	return l, rows.Err()
}

// dernierScan rend les hôtes du dernier scan réussi du boîtier.
func dernierScan(ctx context.Context, d *app.Deps, boitierID int64) []agentproto.HoteScan {
	var scelle []byte
	err := d.DB.QueryRowContext(ctx, `SELECT resultat FROM outils_executions WHERE boitier_id = ? AND type = 'scan'
		AND resultat IS NOT NULL AND erreur IS NULL ORDER BY fini_le DESC, rowid DESC LIMIT 1`, boitierID).Scan(&scelle)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("outils: dernier scan du boîtier %d : %v", boitierID, err)
		}
		return nil
	}
	r, err := ouvrirResultat(d, scelle)
	if err != nil || r == nil {
		return nil
	}
	return r.Hotes
}
