package executions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// States of an execution (etat column).
const (
	EtatPreparation = "preparation" // files being prepared on the box
	EtatEnCours     = "encours"
	EtatOK          = "ok"
	EtatEchec       = "echec"
	EtatAnnulee     = "annulee"
	EtatInterrompue = "interrompue" // hub stopped, box lost
)

// Errors set by the hub (derniere_erreur column): translation keys; the
// others come from the box, already masked.
const (
	erreurDelai      = "executions.end.timeout"
	erreurInterrompu = "executions.end.interrupted"
	erreurHorsLigne  = "executions.end.offline"
	erreurFichier    = "executions.end.file"
)

const (
	// lignesMemoire: lines kept in memory per execution for live tracking;
	// lignesGardees: lines kept, encrypted, at the end.
	lignesMemoire = 2000
	lignesGardees = 5000
	// dossierSorties files the encrypted outputs under <Donnees>.
	dossierSorties = "executions"
	// intervalleVeille spaces the comments that keep an SSE stream open.
	intervalleVeille = 25 * time.Second
)

// Hub timeouts; replaced by the tests. delaiPreparation bounds the wait
// for files; margeFin is added to duree_max before the hub closes an
// execution without an end (box lost).
var (
	delaiPreparation = 30 * time.Minute
	margeFin         = 10 * time.Minute
	delaiListe       = 10 * time.Second
)

// hub holds the executions in progress, for as long as it relays their
// tracking.
type hub struct {
	d *app.Deps

	mu      sync.Mutex
	enCours map[string]*execution
	listes  map[string]chan agentproto.Liste // pending lister, by id
	lues    map[cleListe]listeLue            // lists read, by box, script and field
	lect    *lectures                        // interfaces and VLANs read by "Lire"
}

// execution is a hub execution in progress on a box.
type execution struct {
	id        string
	boitierID int64
	script    string // "slug version", for the log and the event
	lanceur   *app.Utilisateur

	mu       sync.Mutex
	minuteur *time.Timer
	// envoi is the request to send when the files are ready; secrets
	// included, kept in memory only, cleared on sending.
	envoi   *agentproto.ExecutionLancer
	attente map[int64]bool // library files awaited
	duree   time.Duration  // the script's duree_max
	etat    string
	etapes  map[int]agentproto.ExecutionEtat
	lignes  []string // the last lignesMemoire
	perdues int      // lines removed from the start of lignes
	toutes  []string // the last lignesGardees, kept at the end
	fini    bool
	signal  chan struct{} // closed, then replaced, at each change
}

func nouveauHub(d *app.Deps) *hub {
	return &hub{d: d, enCours: map[string]*execution{}, listes: map[string]chan agentproto.Liste{}, lues: map[cleListe]listeLue{},
		lect: nouvellesLectures(time.Now)}
}

// nouvelID returns a hub execution identifier (IDExecutionValide).
func nouvelID() string {
	var b [8]byte
	rand.Read(b[:])
	return "h-" + hex.EncodeToString(b[:])
}

// prevenir wakes up the trackers; e.mu held.
func (e *execution) prevenir() {
	close(e.signal)
	e.signal = make(chan struct{})
}

// clore closes the executions a stopped hub left in progress.
func (h *hub) clore(ctx context.Context) error {
	_, err := h.d.DB.ExecContext(ctx, `UPDATE executions SET etat = ?, fin = ?, derniere_erreur = ? WHERE origine = 'hub' AND etat IN (?, ?)`,
		EtatInterrompue, time.Now().Unix(), erreurInterrompu, EtatPreparation, EtatEnCours)
	return err
}

// inscrire keeps e among the executions in progress.
func (h *hub) inscrire(e *execution) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enCours[e.id] = e
}

// execution returns the box's execution in progress id, or nil.
func (h *hub) execution(boitierID int64, id string) *execution {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.enCours[id]; e != nil && e.boitierID == boitierID {
		return e
	}
	return nil
}

func (h *hub) envoyer(boitierID int64, t string, v any) error {
	m, err := agentproto.Nouveau(t, v)
	if err != nil {
		return err
	}
	return h.d.Agents.Envoyer(boitierID, m)
}

// demarrer sends execution.lancer (files ready) and arms the end timeout;
// the secrets leave the hub's memory.
func (h *hub) demarrer(e *execution, duree time.Duration) {
	e.mu.Lock()
	l := e.envoi
	e.envoi = nil
	if l == nil || e.fini {
		e.mu.Unlock()
		return
	}
	e.etat = EtatEnCours
	if e.minuteur != nil {
		e.minuteur.Stop()
	}
	e.minuteur = time.AfterFunc(duree+margeFin, func() {
		if h.finir(e.boitierID, e.id, agentproto.ExecutionFin{ID: e.id}, EtatInterrompue, erreurDelai) {
			h.envoyer(e.boitierID, agentproto.TExecutionAnnuler, agentproto.ExecutionAnnuler{ID: e.id})
		}
	})
	e.prevenir()
	e.mu.Unlock()
	if _, err := h.d.DB.Exec(`UPDATE executions SET etat = ? WHERE id = ? AND etat = ?`, EtatEnCours, e.id, EtatPreparation); err != nil {
		log.Printf("executions: %s : %v", e.id, err)
	}
	err := h.envoyer(e.boitierID, agentproto.TExecutionLancer, *l)
	clear(l.Secrets)
	if err != nil {
		h.finir(e.boitierID, e.id, agentproto.ExecutionFin{ID: e.id}, EtatEchec, erreurHorsLigne)
	}
}

// recevoirEtat keeps a step's progress. A box's messages are each handled
// separately: a finished step (ok, ko) does not go back to in progress.
func (h *hub) recevoirEtat(boitierID int64, m agentproto.Message) {
	var et agentproto.ExecutionEtat
	if err := m.Lire(&et); err != nil || et.Etape < 1 || et.Etape > 1000 {
		return
	}
	e := h.execution(boitierID, et.ID)
	if e == nil {
		return
	}
	e.mu.Lock()
	if avant, ok := e.etapes[et.Etape]; ok && avant.Statut != agentproto.StatutEnCours && et.Statut == agentproto.StatutEnCours {
		e.mu.Unlock()
		return
	}
	e.etapes[et.Etape] = et
	brut, _ := json.Marshal(listeEtapes(e.etapes))
	e.prevenir()
	e.mu.Unlock()
	if _, err := h.d.DB.Exec(`UPDATE executions SET etapes = ? WHERE id = ? AND boitier_id = ?`, string(brut), et.ID, boitierID); err != nil {
		log.Printf("executions: étapes de %s : %v", et.ID, err)
	}
}

// listeEtapes returns the known steps in order.
func listeEtapes(m map[int]agentproto.ExecutionEtat) []agentproto.ExecutionEtat {
	l := make([]agentproto.ExecutionEtat, 0, len(m))
	for _, e := range m {
		l = append(l, e)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Etape < l[j].Etape })
	return l
}

// recevoirSortie relays lines already masked by the agent.
func (h *hub) recevoirSortie(boitierID int64, m agentproto.Message) {
	var s agentproto.ExecutionSortie
	if err := m.Lire(&s); err != nil {
		return
	}
	e := h.execution(boitierID, s.ID)
	if e == nil {
		return
	}
	var lignes []string
	for _, l := range s.Lignes {
		lignes = append(lignes, strings.Split(strings.ReplaceAll(l, "\r", ""), "\n")...)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fini {
		return
	}
	e.lignes = append(e.lignes, lignes...)
	if trop := len(e.lignes) - lignesMemoire; trop > 0 {
		e.lignes = append([]string(nil), e.lignes[trop:]...)
		e.perdues += trop
	}
	e.toutes = append(e.toutes, lignes...)
	if trop := len(e.toutes) - lignesGardees; trop > 0 {
		e.toutes = append([]string(nil), e.toutes[trop:]...)
	}
	e.prevenir()
}

// recevoirFin closes an execution according to the code returned by the
// box.
func (h *hub) recevoirFin(boitierID int64, m agentproto.Message) {
	var f agentproto.ExecutionFin
	if err := m.Lire(&f); err != nil {
		return
	}
	etat := EtatEchec
	switch f.Code {
	case 0:
		etat = EtatOK
	case agentproto.CodeAnnulee:
		etat = EtatAnnulee
	case agentproto.CodeInterrompu:
		etat = EtatInterrompue
	case agentproto.CodeDureeMax:
		// The killed script's last line ("Terminated" from sh) is not a reason;
		// it stays in the output.
		var duree time.Duration
		if e := h.execution(boitierID, f.ID); e != nil {
			e.mu.Lock()
			duree = e.duree
			e.mu.Unlock()
		}
		f.DerniereErreur = erreurDureeMax(duree)
	}
	h.finir(boitierID, f.ID, f, etat, f.DerniereErreur)
}

// erreurDureeMax returns the reason of a stop by duree_max
// (derniere_erreur column), with the duration if it is known.
func erreurDureeMax(duree time.Duration) string {
	if duree <= 0 {
		return "executions.end.max_duration_unknown"
	}
	return "executions.end.max_duration|" + dureeLisible(duree)
}

// dureeLisible returns d as one says it: "30 min", "1 h 30 min", "45 s".
func dureeLisible(d time.Duration) string {
	h, m, s := int(d/time.Hour), int(d%time.Hour/time.Minute), int(d%time.Minute/time.Second)
	var l []string
	if h > 0 {
		l = append(l, fmt.Sprintf("%d h", h))
	}
	if m > 0 {
		l = append(l, fmt.Sprintf("%d min", m))
	}
	if s > 0 || len(l) == 0 {
		l = append(l, fmt.Sprintf("%d s", s))
	}
	return strings.Join(l, " ")
}

// finir closes the box's execution in progress id: encrypted output,
// state, trackers notified, execution.echec event. Returns false if it
// was not in progress.
func (h *hub) finir(boitierID int64, id string, f agentproto.ExecutionFin, etat, erreur string) bool {
	h.mu.Lock()
	e := h.enCours[id]
	if e == nil || e.boitierID != boitierID {
		h.mu.Unlock()
		return false
	}
	delete(h.enCours, id)
	h.mu.Unlock()
	e.mu.Lock()
	if e.minuteur != nil {
		e.minuteur.Stop()
	}
	if e.envoi != nil {
		clear(e.envoi.Secrets)
		e.envoi = nil
	}
	lignes := e.toutes
	etapes := listeEtapes(e.etapes)
	e.mu.Unlock()

	chemin, err := ecrireSortie(h.d, boitierID, id, lignes)
	if err != nil {
		log.Printf("executions: sortie de %s : %v", id, err)
	}
	fin := f.Fin
	if fin == 0 {
		fin = time.Now().Unix()
	}
	brut, _ := json.Marshal(etapes)
	var code any
	if f.ID != "" && (f.Code != 0 || etat == EtatOK) {
		code = f.Code
	}
	if _, err := h.d.DB.Exec(`UPDATE executions SET etat = ?, fin = ?, code = ?, derniere_erreur = ?, etapes = ?, sortie = ?
		WHERE id = ? AND boitier_id = ? AND etat IN (?, ?)`,
		etat, fin, code, nulSiVide(erreur), string(brut), nulSiVide(chemin), id, boitierID, EtatPreparation, EtatEnCours); err != nil {
		log.Printf("executions: fin de %s : %v", id, err)
	}
	if etat == EtatEchec || etat == EtatInterrompue {
		h.signalerEchec(boitierID, id, e.script, e.lanceur, erreur)
	}
	e.mu.Lock()
	e.etat = etat
	e.fini = true
	e.prevenir()
	e.mu.Unlock()
	return true
}

// signalerEchec publishes execution.echec.
func (h *hub) signalerEchec(boitierID int64, id, script string, u *app.Utilisateur, erreur string) {
	ev := evenements.Evenement{Type: evenements.ExecutionEchec, BoitierID: &boitierID,
		Detail: map[string]string{"execution": id, "script": script}}
	if u != nil {
		ev.Acteur = u.Nom
		if u.ID != 0 {
			ev.ActeurID = &u.ID
		}
	}
	if erreur != "" {
		ev.Detail["erreur"] = tronquer(traduireErreur(i18n.Defaut, erreur), 200)
	}
	h.d.Evenements.Publier(ev)
}

func tronquer(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}

func nulSiVide(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ecrireSortie encrypts the lines under <Donnees>/executions/<boîtier>/
// <id>.log.rlv and returns that relative path; no line: "".
func ecrireSortie(d *app.Deps, boitierID int64, id string, lignes []string) (string, error) {
	if len(lignes) == 0 {
		return "", nil
	}
	dossier := dossierSorties + "/" + strconv.FormatInt(boitierID, 10)
	if err := os.MkdirAll(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(dossier)), 0o700); err != nil {
		return "", err
	}
	chemin := dossier + "/" + id + ".log.rlv"
	f, err := os.OpenFile(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	cw, err := d.Cles.Ecrivain(f)
	if err == nil {
		for _, l := range lignes {
			if _, err = io.WriteString(cw, l+"\n"); err != nil {
				break
			}
		}
		if errc := cw.Close(); err == nil {
			err = errc
		}
	}
	if errc := f.Close(); err == nil {
		err = errc
	}
	if err != nil {
		os.Rename(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)), filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin))+".echec")
		return "", err
	}
	return chemin, nil
}

// lireSortie decrypts an execution's kept output.
func lireSortie(d *app.Deps, chemin string) ([]string, error) {
	if chemin == "" {
		return nil, nil
	}
	f, err := os.Open(filepath.Join(d.Cfg.Donnees, filepath.FromSlash(chemin)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := d.Cles.Lecteur(f)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(src)
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"), nil
}

// annuler serves POST /executions/{exec}/cancel: execution.annuler to the
// box, or immediate end of an execution still being prepared.
func (h *hub) annuler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, ok := h.executionVisible(w, r)
	if !ok {
		return
	}
	e := h.execution(x.BoitierID, x.ID)
	if e == nil {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "executions.error.finished"))
		return
	}
	e.mu.Lock()
	enPreparation := e.envoi != nil
	e.mu.Unlock()
	if enPreparation {
		h.finir(x.BoitierID, x.ID, agentproto.ExecutionFin{ID: x.ID, Code: agentproto.CodeAnnulee}, EtatAnnulee, "")
	} else if err := h.envoyer(x.BoitierID, agentproto.TExecutionAnnuler, agentproto.ExecutionAnnuler{ID: x.ID}); err != nil {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "executions.error.offline"))
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &x.BoitierID, "executions.audit.cancelled", x.ID+" "+x.Slug); err != nil {
		log.Printf("executions: journal : %v", err)
	}
	http.Redirect(w, r, "/executions/"+x.ID, http.StatusSeeOther)
}

// flux serves GET /executions/{exec}/events as text/event-stream: one
// "etape" event (JSON) per step, "ligne" per output line, "etat" on the
// switch from preparation to launch, then "fin". A finished execution
// returns "fin" at once.
func (h *hub) flux(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	x, ok := h.executionVisible(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	vider := func() {}
	if f, ok := w.(http.Flusher); ok {
		vider = f.Flush
	}
	e := h.execution(x.BoitierID, x.ID)
	if e == nil {
		fmt.Fprint(w, "event: fin\ndata: fin\n\n")
		return
	}
	veille := time.NewTicker(intervalleVeille)
	defer veille.Stop()
	curseur := 0 // lines already sent, since the start of the execution
	vues := map[int]agentproto.ExecutionEtat{}
	etat := ""
	for {
		e.mu.Lock()
		if curseur < e.perdues {
			curseur = e.perdues
		}
		lignes := append([]string(nil), e.lignes[curseur-e.perdues:]...)
		curseur += len(lignes)
		var etapes []agentproto.ExecutionEtat
		for n, et := range e.etapes {
			if vues[n] != et {
				vues[n] = et
				etapes = append(etapes, et)
			}
		}
		nouvelEtat := e.etat
		signal, fini := e.signal, e.fini
		e.mu.Unlock()
		if nouvelEtat != etat {
			etat = nouvelEtat
			fmt.Fprintf(w, "event: etat\ndata: %s\n\n", etat)
		}
		sort.Slice(etapes, func(i, j int) bool { return etapes[i].Etape < etapes[j].Etape })
		for _, et := range etapes {
			b, _ := json.Marshal(struct {
				Etape   int    `json:"etape"`
				Statut  string `json:"statut"`
				Message string `json:"message"`
			}{et.Etape, et.Statut, et.Message})
			fmt.Fprintf(w, "event: etape\ndata: %s\n\n", b)
		}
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
