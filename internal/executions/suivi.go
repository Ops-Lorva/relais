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

// États d'une exécution (colonne etat).
const (
	EtatPreparation = "preparation" // fichiers en préparation sur le boîtier
	EtatEnCours     = "encours"
	EtatOK          = "ok"
	EtatEchec       = "echec"
	EtatAnnulee     = "annulee"
	EtatInterrompue = "interrompue" // hub arrêté, boîtier perdu
)

// Erreurs posées par le hub (colonne derniere_erreur) : clés de
// traduction ; les autres viennent du boîtier, déjà masquées.
const (
	erreurDelai      = "executions.end.timeout"
	erreurInterrompu = "executions.end.interrupted"
	erreurHorsLigne  = "executions.end.offline"
	erreurFichier    = "executions.end.file"
)

const (
	// lignesMemoire : lignes gardées en mémoire par exécution pour le
	// suivi en direct ; lignesGardees : lignes gardées, chiffrées, à la fin.
	lignesMemoire = 2000
	lignesGardees = 5000
	// dossierSorties range les sorties chiffrées sous <Donnees>.
	dossierSorties = "executions"
	// intervalleVeille espace les commentaires qui gardent un flux SSE ouvert.
	intervalleVeille = 25 * time.Second
)

// Délais du hub ; remplacés par les tests. delaiPreparation borne
// l'attente des fichiers ; margeFin s'ajoute à duree_max avant que le hub
// ne clôse une exécution sans fin (boîtier perdu).
var (
	delaiPreparation = 30 * time.Minute
	margeFin         = 10 * time.Minute
	delaiListe       = 10 * time.Second
)

// hub tient les exécutions en cours, le temps de relayer leur suivi.
type hub struct {
	d *app.Deps

	mu      sync.Mutex
	enCours map[string]*execution
	listes  map[string]chan agentproto.Liste // lister en attente, par id
	lues    map[cleListe]listeLue            // listes lues, par boîtier, script et champ
	lect    *lectures                        // interfaces et VLAN lus par « Lire »
}

// execution est une exécution du hub en cours sur un boîtier.
type execution struct {
	id        string
	boitierID int64
	script    string // « slug version », pour le journal et l'événement
	lanceur   *app.Utilisateur

	mu       sync.Mutex
	minuteur *time.Timer
	// envoi est la demande à envoyer quand les fichiers sont prêts ;
	// secrets compris, gardée en mémoire seulement, effacée à l'envoi.
	envoi   *agentproto.ExecutionLancer
	attente map[int64]bool // fichiers de la bibliothèque attendus
	duree   time.Duration  // duree_max du script
	etat    string
	etapes  map[int]agentproto.ExecutionEtat
	lignes  []string // les lignesMemoire dernières
	perdues int      // lignes retirées du début de lignes
	toutes  []string // les lignesGardees dernières, gardées à la fin
	fini    bool
	signal  chan struct{} // fermé, puis remplacé, à chaque changement
}

func nouveauHub(d *app.Deps) *hub {
	return &hub{d: d, enCours: map[string]*execution{}, listes: map[string]chan agentproto.Liste{}, lues: map[cleListe]listeLue{},
		lect: nouvellesLectures(time.Now)}
}

// nouvelID rend un identifiant d'exécution du hub (IDExecutionValide).
func nouvelID() string {
	var b [8]byte
	rand.Read(b[:])
	return "h-" + hex.EncodeToString(b[:])
}

// prevenir réveille les suivis ; e.mu tenu.
func (e *execution) prevenir() {
	close(e.signal)
	e.signal = make(chan struct{})
}

// clore clôt les exécutions qu'un hub arrêté a laissées en cours.
func (h *hub) clore(ctx context.Context) error {
	_, err := h.d.DB.ExecContext(ctx, `UPDATE executions SET etat = ?, fin = ?, derniere_erreur = ? WHERE origine = 'hub' AND etat IN (?, ?)`,
		EtatInterrompue, time.Now().Unix(), erreurInterrompu, EtatPreparation, EtatEnCours)
	return err
}

// inscrire garde e parmi les exécutions en cours.
func (h *hub) inscrire(e *execution) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enCours[e.id] = e
}

// execution rend l'exécution en cours id du boîtier, ou nil.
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

// demarrer envoie execution.lancer (fichiers prêts) et arme le délai de
// fin ; les secrets quittent la mémoire du hub.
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

// recevoirEtat garde l'avancement d'une étape. Les messages d'un boîtier
// sont traités chacun à part : une étape finie (ok, ko) ne revient pas en
// cours.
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

// listeEtapes rend les étapes connues dans l'ordre.
func listeEtapes(m map[int]agentproto.ExecutionEtat) []agentproto.ExecutionEtat {
	l := make([]agentproto.ExecutionEtat, 0, len(m))
	for _, e := range m {
		l = append(l, e)
	}
	sort.Slice(l, func(i, j int) bool { return l[i].Etape < l[j].Etape })
	return l
}

// recevoirSortie relaie des lignes déjà masquées par l'agent.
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

// recevoirFin clôt une exécution selon le code rendu par le boîtier.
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
		// La dernière ligne du script tué (« Terminated » de sh) n'est
		// pas un motif ; elle reste dans la sortie.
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

// erreurDureeMax rend le motif d'un arrêt par duree_max (colonne
// derniere_erreur), avec la durée si elle est connue.
func erreurDureeMax(duree time.Duration) string {
	if duree <= 0 {
		return "executions.end.max_duration_unknown"
	}
	return "executions.end.max_duration|" + dureeLisible(duree)
}

// dureeLisible rend d comme on la dit : « 30 min », « 1 h 30 min », « 45 s ».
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

// finir clôt l'exécution en cours id du boîtier : sortie chiffrée, état,
// suivis prévenus, événement execution.echec. Rend faux si elle n'était
// pas en cours.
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

// signalerEchec publie execution.echec.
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

// ecrireSortie chiffre les lignes sous <Donnees>/executions/<boîtier>/
// <id>.log.rlv et rend ce chemin relatif ; aucune ligne : "".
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

// lireSortie déchiffre la sortie gardée d'une exécution.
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

// annuler sert POST /executions/{exec}/cancel : execution.annuler au
// boîtier, ou fin immédiate d'une exécution encore en préparation.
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

// flux sert GET /executions/{exec}/events en text/event-stream : un
// événement « etape » (JSON) par étape, « ligne » par ligne de sortie,
// « etat » au passage de la préparation au lancement, puis « fin ». Une
// exécution finie rend « fin » tout de suite.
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
	curseur := 0 // lignes déjà envoyées, depuis le début de l'exécution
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
