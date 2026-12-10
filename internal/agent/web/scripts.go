package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/local"
	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/i18n"
)

// The box's scripts in the local page. The shared pages (list, form,
// start, execution) serve both modes and narrow down in client mode
// (scripts_client.go); the output stream, the cancellation, the upload of
// a local script and the pending keys are reserved for the technician
// (scripts_depot.go). Task 8 of milestone 5.

// statiqueScripts: live follow-up of an execution (technician).
//
//go:embed static/scripts.js
var statiqueScripts embed.FS

const (
	// rafraichirExecution reloads an execution in progress, in seconds
	// (client mode; the technician follows live).
	rafraichirExecution = 3
	// suivisGardes: executions started by the page whose state is kept.
	suivisGardes = 20
	// dureeListe: a source: script list read stays offered for this long.
	dureeListe = 5 * time.Minute
)

// pageScripts follows the executions started by the page and keeps the
// lists read from the scripts (--lister). No secret goes in.
type pageScripts struct {
	a *appli

	mu     sync.Mutex
	suivis map[string]*suivi
	ordre  []string
	listes map[string]listeLue // slug/version/champ
}

// pagesScripts returns the state of the page's scripts, created at the
// first mount.
func (a *appli) pagesScripts() *pageScripts {
	if a.scripts == nil {
		a.scripts = &pageScripts{a: a, suivis: map[string]*suivi{}, listes: map[string]listeLue{}}
	}
	return a.scripts
}

// monterScriptsClient mounts the shared pages: in client mode, big
// buttons for the allowed scripts only, steps as lights, no raw output;
// as a technician, the full page.
func monterScriptsClient(mux *http.ServeMux, a *appli) {
	p := a.pagesScripts()
	mux.HandleFunc("GET /scripts", p.liste)
	mux.HandleFunc("GET /scripts/lancer/{slug}/{version}", p.formulaire)
	mux.HandleFunc("POST /scripts/lancer/{slug}/{version}", p.lancer)
	mux.HandleFunc("POST /scripts/relire/{slug}/{version}", p.relire)
	mux.HandleFunc("GET /scripts/execution/{id}", p.execution)
}

// monterScriptsTechnicien mounts what only a technician does: live
// output, cancellation, upload of a local script, keys waiting for trust.
func monterScriptsTechnicien(mux *http.ServeMux, a *appli) {
	p := a.pagesScripts()
	sous, _ := fs.Sub(statiqueScripts, "static")
	mux.Handle("GET /scripts/scripts.js", http.StripPrefix("/scripts/", http.FileServerFS(sous)))
	mux.HandleFunc("GET /scripts/flux/{id}", technicien(p.flux))
	mux.HandleFunc("POST /scripts/annuler/{id}", technicien(p.annuler))
	monterDepot(mux, p)
}

// moteur returns the box's scripts engine.
func (p *pageScripts) moteur() scripts.Moteur { return p.a.s.Scripts() }

// suivi is the progress of an execution started by the page: steps and
// end, never the output (reread from the engine by the stream).
type suivi struct {
	id     string
	script scripts.Script
	client bool // started in client mode

	mu    sync.Mutex
	etats map[int]agentproto.ExecutionEtat
	fin   *agentproto.ExecutionFin
}

// suivre keeps the progress of execution id until its end.
func (p *pageScripts) suivre(id string, s scripts.Script, client bool) {
	x := &suivi{id: id, script: s, client: client, etats: map[int]agentproto.ExecutionEtat{}}
	p.mu.Lock()
	p.suivis[id] = x
	p.ordre = append(p.ordre, id)
	if len(p.ordre) > suivisGardes {
		delete(p.suivis, p.ordre[0])
		p.ordre = p.ordre[1:]
	}
	p.mu.Unlock()
	etapes, lignes, fin, err := p.moteur().Suivre(id)
	if err != nil {
		x.finir(agentproto.ExecutionFin{ID: id, Code: agentproto.CodeLancement})
		return
	}
	go func() {
		for etapes != nil || lignes != nil {
			select {
			case e, ok := <-etapes:
				if !ok {
					etapes = nil
					continue
				}
				x.mu.Lock()
				x.etats[e.Etape] = e
				x.mu.Unlock()
			case _, ok := <-lignes:
				if !ok {
					lignes = nil
				}
			}
		}
		x.finir(fin())
	}()
}

func (x *suivi) finir(f agentproto.ExecutionFin) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.fin = &f
}

func (p *pageScripts) suiviDe(id string) *suivi {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.suivis[id]
}

// donneesListe: Scripts page.
type donneesListe struct {
	Client     bool
	Scripts    []scripts.Script
	Cles       int
	Historique []ligneHistorique
}

type ligneHistorique struct {
	ID, Nom, Debut, Par, Etat string
}

func (p *pageScripts) liste(w http.ResponseWriter, r *http.Request) {
	if _, tech := identiteDe(r.Context()); !tech {
		p.listeClient(w, r)
		return
	}
	d := p.donneesTechnicien()
	p.a.afficher(w, r, "scripts", Page{Titre: "box.scripts.title", Nav: "scripts", Donnees: d,
		Message: retourScripts(r), Erreur: r.URL.Query().Get("erreur") != ""})
}

// donneesTechnicien: scripts present (published, then local), pending
// keys, latest executions first.
func (p *pageScripts) donneesTechnicien() donneesListe {
	d := donneesListe{Scripts: p.moteur().Lister(true), Cles: len(p.moteur().ClesEnAttente())}
	for _, e := range p.moteur().Historique() {
		d.Historique = append(d.Historique, ligneHistorique{ID: e.ID, Nom: p.nomDe(e.Slug, e.Version, e.Local),
			Debut: heure(e.Debut), Par: e.Technicien, Etat: etatFin(e.Code)})
	}
	// Most recent first.
	for i, j := 0, len(d.Historique)-1; i < j; i, j = i+1, j-1 {
		d.Historique[i], d.Historique[j] = d.Historique[j], d.Historique[i]
	}
	return d
}

// retourScripts translates the report of an action passed in the URL.
func retourScripts(r *http.Request) string {
	q := r.URL.Query()
	switch {
	case q.Get("ok") == "depot":
		return i18n.T(langueDe(r), "box.scripts.deposit.done")
	case q.Get("ok") == "cle":
		// The fingerprint comes from the URL: echoed only if it has the right
		// shape.
		empreinte := q.Get("empreinte")
		if !motifEmpreinte.MatchString(empreinte) {
			empreinte = "SHA256:…"
		}
		return i18n.T(langueDe(r), "box.scripts.keys.accepted", empreinte)
	}
	return ""
}

// motifEmpreinte: a key's fingerprint (scripts.Empreinte).
var motifEmpreinte = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{1,64}$`)

// nomDe returns the name of a present script, otherwise its slug.
func (p *pageScripts) nomDe(slug, version string, local bool) string {
	if s, ok := p.script(slug, version, local, true); ok {
		return s.Nom
	}
	return slug
}

// script looks for a present script; technicien false: only among those
// allowed in client mode.
func (p *pageScripts) script(slug, version string, local, technicien bool) (scripts.Script, bool) {
	for _, s := range p.moteur().Lister(technicien) {
		if s.Slug == slug && s.Version == version && s.Local == local {
			if !technicien && !permisEnModeClient(s) {
				return scripts.Script{}, false
			}
			return s, true
		}
	}
	return scripts.Script{}, false
}

// etapeVue is a step of the manifest and its last state.
type etapeVue struct {
	N                        int
	Libelle, Statut, Message string
}

// Voyant returns the light's class: ok, ko, warn (in progress), off.
func (e etapeVue) Voyant() string {
	switch e.Statut {
	case agentproto.StatutOK:
		return "ok"
	case agentproto.StatutKO:
		return "ko"
	case agentproto.StatutEnCours:
		return "warn"
	}
	return "off"
}

// donneesExecution: an execution's page.
type donneesExecution struct {
	ID, Nom, Etat  string
	Client         bool
	EnCours        bool
	Etapes         []etapeVue
	Lignes         []string // technician, execution finished
	DerniereErreur string   // technician
	Code           int
}

// etapesDe returns the steps of s's manifest with their states, then
// those announced beyond.
func etapesDe(s scripts.Script, etats map[int]agentproto.ExecutionEtat, langue string) []etapeVue {
	var l []etapeVue
	n := len(s.Manifeste.Etapes)
	for k := range etats {
		n = max(n, k)
	}
	for i := 1; i <= n; i++ {
		e := etapeVue{N: i, Libelle: i18n.T(langue, "box.scripts.step", i)}
		if i <= len(s.Manifeste.Etapes) {
			e.Libelle = s.Manifeste.Etapes[i-1]
		}
		if x, ok := etats[i]; ok {
			e.Statut, e.Message = x.Statut, x.Message
		}
		l = append(l, e)
	}
	return l
}

// etatFin returns the readable state of an end code.
func etatFin(code int) string {
	switch code {
	case 0:
		return "ok"
	case agentproto.CodeAnnulee:
		return "annulee"
	}
	return "ko"
}

func (p *pageScripts) execution(w http.ResponseWriter, r *http.Request) {
	idExec := r.PathValue("id")
	_, tech := identiteDe(r.Context())
	langue := langueDe(r)
	x := p.suiviDe(idExec)
	d := donneesExecution{ID: idExec, Client: !tech}
	var hist *agentproto.ExecutionLocale
	if tech {
		for _, e := range p.moteur().Historique() {
			if e.ID == idExec {
				hist = &e
				break
			}
		}
	}
	switch {
	case x != nil && (tech || (x.client && permisEnModeClient(x.script))):
		x.mu.Lock()
		d.Nom, d.Etapes = x.script.Nom, etapesDe(x.script, x.etats, langue)
		if x.fin != nil {
			d.Etat, d.Code, d.DerniereErreur = etatFin(x.fin.Code), x.fin.Code, x.fin.DerniereErreur
		} else {
			d.Etat, d.EnCours = "encours", true
		}
		x.mu.Unlock()
	case hist != nil:
		s, _ := p.script(hist.Slug, hist.Version, hist.Local, true)
		if s.Slug == "" {
			s = scripts.Script{Slug: hist.Slug, Nom: hist.Slug}
		}
		etats := map[int]agentproto.ExecutionEtat{}
		for _, e := range hist.Etapes {
			etats[e.Etape] = e
		}
		d.Nom, d.Etapes = s.Nom, etapesDe(s, etats, langue)
		d.Etat, d.Code, d.DerniereErreur = etatFin(hist.Code), hist.Code, hist.DerniereErreur
	default:
		http.NotFound(w, r)
		return
	}
	// Stopped by duree_max: the last line of the killed script
	// ("Terminated") is not a reason; it stays in the output.
	if d.Code == agentproto.CodeDureeMax {
		d.DerniereErreur = i18n.T(langue, "box.scripts.max_duration")
	}
	// Finished, the kept output comes from the history (technician).
	if tech && !d.EnCours {
		if hist == nil {
			for _, e := range p.moteur().Historique() {
				if e.ID == idExec {
					hist = &e
					break
				}
			}
		}
		if hist != nil {
			d.Lignes = hist.Lignes
		}
	}
	if !tech {
		d.DerniereErreur = ""
		for i := range d.Etapes {
			d.Etapes[i].Message = ""
		}
	}
	pg := Page{Titre: "box.scripts.execution", Nav: "scripts", Donnees: d}
	if d.EnCours && !tech {
		pg.Rafraichir = rafraichirExecution
	}
	p.a.afficher(w, r, "execution", pg)
}

// trame is a line of an execution's stream (NDJSON): a step, an output
// line, or the end.
type trame struct {
	E   *agentproto.ExecutionEtat `json:"e,omitempty"`
	L   *string                   `json:"l,omitempty"`
	Fin *agentproto.ExecutionFin  `json:"fin,omitempty"`
}

// flux serves steps and output (already masked by the engine) as they
// come, one JSON frame per line, then the end.
func (p *pageScripts) flux(w http.ResponseWriter, r *http.Request, _ local.Identite) {
	etapes, lignes, fin, err := p.moteur().Suivre(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	vider := func() {}
	if f, ok := w.(http.Flusher); ok {
		vider = f.Flush
	}
	vider()
	enc := json.NewEncoder(w)
	for etapes != nil || lignes != nil {
		var t trame
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-etapes:
			if !ok {
				etapes = nil
				continue
			}
			t.E = &e
		case l, ok := <-lignes:
			if !ok {
				lignes = nil
				continue
			}
			t.L = &l
		}
		if enc.Encode(t) != nil {
			return
		}
		vider()
	}
	f := fin()
	enc.Encode(trame{Fin: &f})
}

func (p *pageScripts) annuler(w http.ResponseWriter, r *http.Request, id local.Identite) {
	idExec := r.PathValue("id")
	if err := p.moteur().Annuler(idExec); err != nil && !errors.Is(err, scripts.ErrInconnu) {
		mauvaiseRequete(w, r, err)
		return
	}
	p.a.s.Journal(id, "scripts.annuler", idExec)
	http.Redirect(w, r, "/scripts/execution/"+idExec, http.StatusSeeOther)
}

// heure returns a readable Unix time; 0: nothing.
func heure(s int64) string {
	if s == 0 {
		return ""
	}
	return time.Unix(s, 0).Format("2006-01-02 15:04:05")
}
