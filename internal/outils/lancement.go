package outils

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// Choix proposés par les formulaires (les mêmes que sur le boîtier).
var (
	dureesCapture = []int{30, 60, 300, 900} // secondes, DureeMaxCapture au plus
	profilsScan   = []string{"decouverte", "ports-courants", "ssh-telnet"}
	nombresPing   = []int{4, 10, 20} // PingMax au plus
)

const (
	// enCoursMax borne les outils en cours sur un même boîtier ; le
	// boîtier n'accepte de plus qu'une capture et un scan à la fois.
	enCoursMax = 4
	// lignesMemoire : lignes gardées en mémoire par exécution pour le
	// suivi en direct ; lignesResultat : lignes gardées avec le résultat.
	lignesMemoire  = 1000
	lignesResultat = 200
	// prefixeScanMin : un scan vise un /22 au plus.
	prefixeScanMin = 22
	tailleFiltre   = 256
)

// nomHote : nom DNS saisi, jamais lu comme une option d'outil.
var nomHote = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,62}\.)*[a-zA-Z0-9-]{1,63}\.?$`)

// hub tient les exécutions en cours, le temps de relayer leur sortie.
type hub struct {
	d *app.Deps

	mu      sync.Mutex
	enCours map[string]*execution
}

// execution est un outil en cours sur un boîtier.
type execution struct {
	id        string
	boitierID int64
	typ       string

	mu       sync.Mutex
	minuteur *time.Timer
	lignes   []string // les lignesMemoire dernières
	perdues  int      // lignes retirées du début de lignes
	fini     bool
	signal   chan struct{} // fermé, puis remplacé, à chaque changement
}

func nouveauHub(d *app.Deps) *hub {
	return &hub{d: d, enCours: map[string]*execution{}}
}

// prevenir réveille les suivis ; e.mu tenu.
func (e *execution) prevenir() {
	close(e.signal)
	e.signal = make(chan struct{})
}

func (e *execution) ajouter(lignes []string) {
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
	e.prevenir()
}

// dernieres rend les n dernières lignes reçues.
func (e *execution) dernieres(n int) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.lignes[max(0, len(e.lignes)-n):]...)
}

// clore clôt les exécutions qu'un hub arrêté a laissées en cours.
func (h *hub) clore(ctx context.Context) error {
	_, err := h.d.DB.ExecContext(ctx, `UPDATE outils_executions SET fini_le = ?, erreur = ? WHERE fini_le IS NULL`, time.Now().Unix(), erreurInterrompu)
	return err
}

// boitier est un boîtier vu par un utilisateur.
type boitier struct {
	ID     int64
	Nom    string
	Site   string
	Reseau agentproto.Reseau
	// Ancien : l'agent annoncé précède agentproto.VersionAgentMin et
	// ignore les outils.
	Ancien bool
}

// Titre rend « Relais-04 · Clinique Nord » ou « Relais-04 ».
func (b boitier) Titre() string {
	if b.Site == "" {
		return b.Nom
	}
	return b.Nom + " · " + b.Site
}

// boitierVisible lit le boîtier {id} de la requête ; un boîtier absent,
// révoqué ou invisible rend 404, déjà écrit.
func (h *hub) boitierVisible(w http.ResponseWriter, r *http.Request) (boitier, bool) {
	ctx := r.Context()
	var b boitier
	var site *int64
	var reseau sql.NullString
	var version string
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		err = sql.ErrNoRows
	} else {
		err = h.d.DB.QueryRowContext(ctx, `SELECT b.id, b.nom, b.site_id, IFNULL(s.nom, ''), b.reseau_json, IFNULL(b.version_agent, '') FROM boitiers b
			LEFT JOIN sites s ON s.id = b.site_id WHERE b.id = ? AND b.revoque_le IS NULL`, id).Scan(&b.ID, &b.Nom, &site, &b.Site, &reseau, &version)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		erreurInterne(w, r, err)
		return b, false
	}
	if err != nil || !auth.PeutVoirSite(app.UtilisateurDe(ctx), site) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "tools.error.not_found"))
		return b, false
	}
	b.Ancien = agentproto.AgentTropAncien(version)
	if reseau.Valid && reseau.String != "" {
		if err := json.Unmarshal([]byte(reseau.String), &b.Reseau); err != nil {
			log.Printf("outils: réseau du boîtier %d : %v", b.ID, err)
		}
	}
	return b, true
}

// lancer sert POST /devices/{id}/tools/{outil}. Une capture exige
// l'élévation.
func (h *hub) lancer(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("outil") {
	case agentproto.OutilCapture:
		auth.ExigerElevation(h.d, h.lancerOutil)(w, r)
	case agentproto.OutilPing, agentproto.OutilTraceroute, agentproto.OutilDNS, agentproto.OutilScan:
		h.lancerOutil(w, r)
	default:
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "tools.error.not_found"))
	}
}

func (h *hub) lancerOutil(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	b, ok := h.boitierVisible(w, r)
	if !ok {
		return
	}
	typ := r.PathValue("outil")
	params, cle := valider(typ, r, b)
	if cle != "" {
		h.afficherPage(w, r, b, http.StatusUnprocessableEntity, i18n.TC(ctx, cle))
		return
	}
	if !h.d.Agents.EnLigne(b.ID) {
		h.afficherPage(w, r, b, http.StatusConflict, i18n.TC(ctx, "tools.error.offline"))
		return
	}
	if b.Ancien {
		h.afficherPage(w, r, b, http.StatusConflict, i18n.TC(ctx, "tools.error.agent_outdated"))
		return
	}
	e, cle := h.reserver(b.ID, typ)
	if cle != "" {
		h.afficherPage(w, r, b, http.StatusConflict, i18n.TC(ctx, cle))
		return
	}
	u := app.UtilisateurDe(ctx)
	brut, _ := json.Marshal(params)
	if _, err := h.d.DB.ExecContext(ctx, `INSERT INTO outils_executions (id, boitier_id, type, params, lance_par, lance_le) VALUES (?, ?, ?, ?, ?, ?)`,
		e.id, b.ID, typ, string(brut), u.ID, time.Now().Unix()); err != nil {
		h.retirer(e.id)
		erreurInterne(w, r, err)
		return
	}
	if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &b.ID, "tools.audit.started", e.id+" "+typ+" "+resume(typ, params)); err != nil {
		log.Printf("outils: journal : %v", err)
	}
	e.mu.Lock()
	e.minuteur = time.AfterFunc(delaiMax(typ, params), func() {
		if h.finir(b.ID, e.id, nil, erreurDelai) {
			h.envoyer(b.ID, agentproto.TOutilArreter, agentproto.OutilArreter{ID: e.id})
		}
	})
	e.mu.Unlock()
	if err := h.envoyer(b.ID, agentproto.TOutilLancer, agentproto.OutilLancer{ID: e.id, Type: typ, Params: params, UtilisateurID: u.ID}); err != nil {
		h.finir(b.ID, e.id, nil, erreurHorsLigne)
	}
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(b.ID, 10)+"/tools/runs/"+e.id, http.StatusSeeOther)
}

// reserver inscrit une nouvelle exécution du boîtier, dans la limite des
// outils simultanés ; sinon rend la clé de l'erreur.
func (h *hub) reserver(boitierID int64, typ string) (*execution, string) {
	var hasard [8]byte
	rand.Read(hasard[:])
	e := &execution{id: "o-" + hex.EncodeToString(hasard[:]), boitierID: boitierID, typ: typ, signal: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, x := range h.enCours {
		if x.boitierID != boitierID {
			continue
		}
		if x.typ == typ && (typ == agentproto.OutilCapture || typ == agentproto.OutilScan) {
			return nil, "tools.error.busy." + typ
		}
		n++
	}
	if n >= enCoursMax {
		return nil, "tools.error.busy"
	}
	h.enCours[e.id] = e
	return e, ""
}

func (h *hub) retirer(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.enCours, id)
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

// recevoirLigne relaie outil.ligne ; une ligne d'une exécution finie, ou
// d'un autre boîtier, est ignorée.
func (h *hub) recevoirLigne(boitierID int64, m agentproto.Message) {
	var l agentproto.OutilLigne
	if err := m.Lire(&l); err != nil {
		return
	}
	e := h.execution(boitierID, l.ID)
	if e == nil {
		return
	}
	lignes := strings.Split(strings.ReplaceAll(l.Ligne, "\r", ""), "\n")
	e.ajouter(lignes)
}

// recevoirFin garde la fin d'une exécution.
func (h *hub) recevoirFin(boitierID int64, m agentproto.Message) {
	var f agentproto.OutilFin
	if err := m.Lire(&f); err != nil {
		return
	}
	erreur := f.Erreur
	if f.Resultat != nil {
		erreur = f.Resultat.Erreur
	}
	h.finir(boitierID, f.ID, f.Resultat, erreur)
}

// finir clôt l'exécution en cours id du boîtier : résultat scellé, erreur,
// suivis prévenus. Rend faux si elle n'était pas en cours.
func (h *hub) finir(boitierID int64, id string, res *agentproto.ResultatOutil, erreur string) bool {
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
	e.mu.Unlock()

	var scelle []byte
	if res != nil {
		r := *res
		if len(r.Lignes) == 0 {
			r.Lignes = e.dernieres(lignesResultat)
		} else if len(r.Lignes) > lignesResultat {
			r.Lignes = r.Lignes[len(r.Lignes)-lignesResultat:]
		}
		brut, err := json.Marshal(r)
		if err == nil {
			scelle, err = h.d.Cles.Sceller(brut)
		}
		if err != nil {
			log.Printf("outils: résultat de %s : %v", id, err)
		}
	}
	var colErreur any
	if erreur != "" {
		colErreur = erreur
	}
	if _, err := h.d.DB.Exec(`UPDATE outils_executions SET fini_le = ?, resultat = ?, erreur = ? WHERE id = ? AND fini_le IS NULL`,
		time.Now().Unix(), scelle, colErreur, id); err != nil {
		log.Printf("outils: fin de %s : %v", id, err)
	}
	e.mu.Lock()
	e.fini = true
	e.prevenir()
	e.mu.Unlock()
	return true
}

// arreter sert POST /devices/{id}/tools/runs/{run}/stop.
func (h *hub) arreter(w http.ResponseWriter, r *http.Request) {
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
	if h.execution(b.ID, id) == nil {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "tools.error.finished"))
		return
	}
	if err := h.envoyer(b.ID, agentproto.TOutilArreter, agentproto.OutilArreter{ID: id}); err != nil {
		ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "tools.error.offline"))
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, h.d.DB, &u.ID, u.Nom, &b.ID, "tools.audit.stopped", id); err != nil {
		log.Printf("outils: journal : %v", err)
	}
	http.Redirect(w, r, "/devices/"+strconv.FormatInt(b.ID, 10)+"/tools/runs/"+id, http.StatusSeeOther)
}

// valider lit les paramètres de l'outil typ ; rend la clé de l'erreur si
// la demande est refusée.
func valider(typ string, r *http.Request, b boitier) (map[string]string, string) {
	switch typ {
	case agentproto.OutilPing, agentproto.OutilTraceroute:
		c, ok := cibleHote(choix(r, "cible"))
		if !ok {
			return nil, "tools.error.target"
		}
		if typ == agentproto.OutilTraceroute {
			return map[string]string{"cible": c}, ""
		}
		n, err := strconv.Atoi(r.PostFormValue("nombre"))
		if err != nil || !slices.Contains(nombresPing, n) {
			return nil, "tools.error.count"
		}
		return map[string]string{"cible": c, "nombre": strconv.Itoa(n)}, ""
	case agentproto.OutilDNS:
		nom := strings.TrimSpace(r.PostFormValue("nom"))
		if !nomHote.MatchString(nom) {
			return nil, "tools.error.name"
		}
		p := map[string]string{"nom": nom}
		if s := choix(r, "serveur"); s != "" {
			a, err := netip.ParseAddr(s)
			if err != nil || !slices.Contains(serveursDNS(b.Reseau), a.String()) {
				return nil, "tools.error.target"
			}
			p["serveur"] = a.String()
		}
		return p, ""
	case agentproto.OutilScan:
		profil := r.PostFormValue("profil")
		if !slices.Contains(profilsScan, profil) {
			return nil, "tools.error.profile"
		}
		c := choix(r, "cible")
		if p, err := netip.ParsePrefix(c); err == nil && p.Addr().Is4() {
			if p.Bits() < prefixeScanMin {
				return nil, "tools.error.network"
			}
			c = p.Masked().String()
		} else if a, err := netip.ParseAddr(c); err == nil && a.Is4() {
			c = a.String()
		} else {
			return nil, "tools.error.target"
		}
		return map[string]string{"profil": profil, "cible": c}, ""
	case agentproto.OutilCapture:
		iface := r.PostFormValue("interface")
		if iface == "" || !slices.ContainsFunc(b.Reseau.Interfaces, func(i agentproto.InterfaceReseau) bool { return i.Nom == iface }) {
			return nil, "tools.error.interface"
		}
		duree, err := strconv.Atoi(r.PostFormValue("duree"))
		if err != nil || !slices.Contains(dureesCapture, duree) {
			return nil, "tools.error.duration"
		}
		p := map[string]string{"interface": iface, "duree": strconv.Itoa(duree), "taille_max": strconv.Itoa(agentproto.TailleMaxCapture)}
		// Le filtre BPF est vérifié par le boîtier avant tout lancement.
		filtre := strings.TrimSpace(r.PostFormValue("filtre"))
		if len(filtre) > tailleFiltre || strings.ContainsFunc(filtre, unicode.IsControl) {
			return nil, "tools.error.filter"
		}
		if filtre != "" {
			p["filtre"] = filtre
		}
		return p, ""
	}
	return nil, "tools.error.not_found"
}

// choix rend la cible saisie si elle l'est, sinon celle choisie dans le
// champ nom.
func choix(r *http.Request, nom string) string {
	if s := strings.TrimSpace(r.PostFormValue("saisie")); s != "" {
		return s
	}
	return strings.TrimSpace(r.PostFormValue(nom))
}

// cibleHote : adresse IPv4 ou nom d'hôte.
func cibleHote(c string) (string, bool) {
	if a, err := netip.ParseAddr(c); err == nil {
		return a.String(), a.Is4()
	}
	return c, nomHote.MatchString(c)
}

// resume décrit en une ligne la demande d'un outil.
func resume(typ string, p map[string]string) string {
	switch typ {
	case agentproto.OutilDNS:
		if p["serveur"] != "" {
			return p["nom"] + " @" + p["serveur"]
		}
		return p["nom"]
	case agentproto.OutilScan:
		return p["cible"] + " · " + p["profil"]
	case agentproto.OutilCapture:
		s := p["interface"] + " · " + p["duree"] + " s"
		if p["filtre"] != "" {
			s += " · " + p["filtre"]
		}
		return s
	}
	return p["cible"]
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("outils: %s : %v", r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}
