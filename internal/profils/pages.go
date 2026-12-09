package profils

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

//go:embed gabarits
var gabaritsFS embed.FS

//go:embed i18n
var catalogues embed.FS

func init() { i18n.Enregistrer(catalogues, "i18n") }

var gabarits = ui.Analyser(gabaritsFS, "gabarits/*.html")

// Lignes vides proposées en plus des valeurs saisies dans l'éditeur.
const (
	adressesEnPlus = 2
	vlansEnPlus    = 2
	routesEnPlus   = 1
	dnsEnPlus      = 2
	maxLignes      = 32 // au-delà, le formulaire est ignoré
)

// Register monte les pages et actions des profils.
func Register(mux *http.ServeMux, d *app.Deps) {
	avec := func(h func(http.ResponseWriter, *http.Request, *app.Deps)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { h(w, r, d) }
	}
	mux.HandleFunc("GET /devices/{id}/network", avec(pageListe))
	mux.HandleFunc("GET /devices/{id}/network/profiles/new", avec(pageEditeurBoitier))
	mux.HandleFunc("GET /devices/{id}/network/profiles/{pid}", avec(pageEditeurBoitier))
	// Anciennes pages (avant l'onglet Réseau, refonte 0.7).
	mux.HandleFunc("GET /devices/{id}/profiles", avec(rediriger("")))
	mux.HandleFunc("GET /devices/{id}/profiles/new", avec(rediriger("/profiles/new")))
	mux.HandleFunc("GET /devices/{id}/profiles/{pid}/edit", avec(rediriger("/profiles/{pid}")))
	mux.HandleFunc("POST /devices/{id}/profiles", auth.Droit(avec(enregistrerBoitier), droits.ReseauProfil))
	mux.HandleFunc("POST /devices/{id}/profiles/{pid}/retire", auth.Droit(avec(retirerBoitier), droits.ReseauProfil))
	mux.HandleFunc("POST /devices/{id}/profiles/activate", auth.Droit(avec(activer), droits.ReseauProfil))
	mux.HandleFunc("POST /devices/{id}/profiles/planned", auth.Droit(avec(choisirPrevu), droits.ReseauProfil))
	mux.HandleFunc("GET /sites/{id}/profiles", avec(pageModelesSite))
	mux.HandleFunc("GET /sites/{id}/profiles/new", gerer(avec(pageEditeurSite)))
	mux.HandleFunc("GET /sites/{id}/profiles/{pid}/edit", gerer(avec(pageEditeurSite)))
	mux.HandleFunc("POST /sites/{id}/profiles", gerer(avec(enregistrerSite)))
	mux.HandleFunc("POST /sites/{id}/profiles/{pid}/retire", gerer(avec(retirerSite)))
	mux.HandleFunc("POST /sites/{id}/profiles/{pid}/adopt", gerer(avec(passerAuSite)))
}

// rediriger rend la redirection permanente d'une ancienne page des
// profils vers /devices/{id}/network+suite ({pid} remplacé), pour un
// boîtier visible ; 404 sinon.
func rediriger(suite string) func(http.ResponseWriter, *http.Request, *app.Deps) {
	return func(w http.ResponseWriter, r *http.Request, d *app.Deps) {
		b, ok, err := boitierVisible(r, d)
		if err != nil || !ok {
			introuvable(w, r, err)
			return
		}
		if strings.Contains(suite, "{pid}") {
			pid, err := strconv.ParseInt(r.PathValue("pid"), 10, 64)
			if err != nil {
				introuvable(w, r, nil)
				return
			}
			suite = strings.Replace(suite, "{pid}", strconv.FormatInt(pid, 10), 1)
		}
		http.Redirect(w, r, reseauDe(b.ID)+suite, http.StatusMovedPermanently)
	}
}

// reseauDe rend l'adresse de l'onglet Réseau du boîtier.
func reseauDe(id int64) string { return "/devices/" + strconv.FormatInt(id, 10) + "/network" }

// teteReseau lit l'en-tête de la fiche, onglet Réseau.
func teteReseau(r *http.Request, d *app.Deps, id int64) (fiche.TeteBoitier, error) {
	t, err := fiche.Boitier(r.Context(), d, app.UtilisateurDe(r.Context()), id)
	t.Onglet = "network"
	return t, err
}

// boitierVu est le boîtier d'une page de profils.
type boitierVu struct {
	ID     int64
	Nom    string
	SiteID *int64
}

// boitierVisible lit le boîtier {id} s'il est visible par l'utilisateur.
func boitierVisible(r *http.Request, d *app.Deps) (boitierVu, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return boitierVu{}, false, nil
	}
	filtre, args := auth.FiltreBoitiers(app.UtilisateurDe(r.Context()), "b")
	var b boitierVu
	var site sql.NullInt64
	err = d.DB.QueryRowContext(r.Context(), `SELECT b.id, b.nom, b.site_id FROM boitiers b WHERE `+filtre+` AND b.revoque_le IS NULL AND b.id = ?`,
		append(args, id)...).Scan(&b.ID, &b.Nom, &site)
	if errors.Is(err, sql.ErrNoRows) {
		return b, false, nil
	}
	if site.Valid {
		b.SiteID = &site.Int64
	}
	return b, err == nil, err
}

// siteVisible lit le site {id} (pages admin).
func siteVisible(r *http.Request, d *app.Deps) (int64, string, bool, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, "", false, nil
	}
	var nom string
	err = d.DB.QueryRowContext(r.Context(), `SELECT nom FROM sites WHERE id = ?`, id).Scan(&nom)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return id, nom, err == nil, err
}

func acteurDe(r *http.Request) Acteur {
	u := app.UtilisateurDe(r.Context())
	return Acteur{ID: &u.ID, Nom: u.Nom}
}

// EtatProfil est l'état du profil d'un boîtier vu du hub.
type EtatProfil struct {
	Actif, Etat, Raison, Prevu string
	Depuis                     int64
}

// LireEtat rend l'état du profil du boîtier ; la raison d'un retour vient
// du journal.
func LireEtat(ctx context.Context, d *app.Deps, boitierID int64) (EtatProfil, error) {
	var e EtatProfil
	var actif, etat, prevu sql.NullString
	var depuis sql.NullInt64
	if err := d.DB.QueryRowContext(ctx, `SELECT profil_actif, profil_etat, profil_etat_le, profil_prevu FROM boitiers WHERE id = ?`, boitierID).
		Scan(&actif, &etat, &depuis, &prevu); err != nil {
		return e, err
	}
	e.Actif, e.Etat, e.Depuis, e.Prevu = actif.String, etat.String, depuis.Int64, prevu.String
	if e.Etat == "retour" || e.Etat == "echec" {
		var detail string
		err := d.DB.QueryRowContext(ctx, `SELECT detail FROM journal WHERE boitier_id = ? AND action = ? ORDER BY id DESC LIMIT 1`,
			boitierID, "profiles.audit."+e.Etat).Scan(&detail)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return e, err
		}
		_, e.Raison, _ = strings.Cut(detail, " · ")
	}
	return e, nil
}

// CleEtat rend la clé de catalogue de l'état ("" sans état).
func (e EtatProfil) CleEtat() string {
	if e.Etat == "" {
		return ""
	}
	return "profiles.state." + e.Etat
}

// ligneVue est une ligne de la liste des profils d'un boîtier.
type ligneVue struct {
	Ligne
	Prevu bool
}

type liste struct {
	Tete    fiche.TeteBoitier
	Boitier boitierVu
	EnLigne bool
	Etat    EtatProfil
	Lignes  []ligneVue
	// Reseau : adresses, passerelle et voisins remontés par l'agent.
	Reseau agentproto.Reseau
}

func pageListe(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	afficherListe(w, r, d, http.StatusOK, "")
}

func afficherListe(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string) {
	b, ok, err := boitierVisible(r, d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "profiles.error.not_found"))
		return
	}
	ctx := r.Context()
	v := liste{Boitier: b, EnLigne: d.Agents.EnLigne(b.ID)}
	if v.Tete, err = teteReseau(r, d, b.ID); err != nil {
		introuvable(w, r, err)
		return
	}
	var brut string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(reseau_json, '') FROM boitiers WHERE id = ?`, b.ID).Scan(&brut); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if brut != "" {
		json.Unmarshal([]byte(brut), &v.Reseau)
	}
	if v.Reseau.Voisin != nil && len(v.Reseau.Voisins) == 0 {
		v.Reseau.Voisins = []agentproto.Voisin{*v.Reseau.Voisin}
	}
	if v.Etat, err = LireEtat(ctx, d, b.ID); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ls, prevu, err := Liste(ctx, d, b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	for _, l := range ls {
		v.Lignes = append(v.Lignes, ligneVue{Ligne: l, Prevu: l.Profil.Nom == prevu})
	}
	ui.Afficher(w, r, gabarits, "liste", ui.Page{Code: code, Titre: b.Nom + " · " + i18n.TC(ctx, "profiles.title"), Nav: "boitiers", Donnees: v, Message: message})
}

// activer sert POST /devices/{id}/profiles/activate.
func activer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	err = Activer(r.Context(), d, acteurDe(r), b.ID, r.PostFormValue("nom"))
	switch {
	case errors.Is(err, ErrIntrouvable):
		afficherListe(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "profiles.error.not_found"))
	case err != nil && !d.Agents.EnLigne(b.ID):
		afficherListe(w, r, d, http.StatusConflict, i18n.TC(r.Context(), "profiles.error.offline"))
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, reseauDe(b.ID), http.StatusSeeOther)
	}
}

// choisirPrevu sert POST /devices/{id}/profiles/planned.
func choisirPrevu(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	err = ChoisirPrevu(r.Context(), d, acteurDe(r), b.ID, r.PostFormValue("nom"))
	switch {
	case errors.Is(err, ErrIntrouvable):
		afficherListe(w, r, d, http.StatusBadRequest, i18n.TC(r.Context(), "profiles.error.not_found"))
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, reseauDe(b.ID), http.StatusSeeOther)
	}
}

// retirerBoitier sert POST /devices/{id}/profiles/{pid}/retire : seul un
// profil propre au boîtier se retire ici.
func retirerBoitier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	pid, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	err = Retirer(r.Context(), d, acteurDe(r), Cible{BoitierID: &b.ID}, pid)
	if err != nil {
		introuvable(w, r, err)
		return
	}
	http.Redirect(w, r, reseauDe(b.ID), http.StatusSeeOther)
}

// passerAuSite fait d'un profil propre à un boîtier du site un profil du
// site.
func passerAuSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, _, ok, err := siteVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	pid, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	err = PasserAuSite(r.Context(), d, acteurDe(r), site, pid)
	switch {
	case errors.Is(err, ErrNomPris):
		afficherModelesSite(w, r, d, site, http.StatusConflict, i18n.TC(r.Context(), "profiles.error.name_taken"))
		return
	case err != nil:
		introuvable(w, r, err)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(site, 10)+"/profiles", http.StatusSeeOther)
}

func retirerSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, _, ok, err := siteVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	pid, _ := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	if err := Retirer(r.Context(), d, acteurDe(r), Cible{SiteID: &site}, pid); err != nil {
		introuvable(w, r, err)
		return
	}
	http.Redirect(w, r, "/sites/"+strconv.FormatInt(site, 10)+"/profiles", http.StatusSeeOther)
}

// introuvable rend 404 pour un objet absent ou invisible, 500 sur erreur.
func introuvable(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil && !errors.Is(err, ErrIntrouvable) {
		erreurInterne(w, r, err)
		return
	}
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "profiles.error.not_found"))
}

// Éditeur.

type ifaceForm struct {
	I            int
	Nom, Mode    string
	Adresses     []string
	MTU, Vitesse int
	Duplex       string
}

type vlanForm struct {
	I            int
	ID, MTU      int
	Parent, Mode string
	Adresses     []string
}

type routeForm struct {
	I                      int
	Reseau, Via, Interface string
}

type editeur struct {
	// Tete : fiche du boîtier (éditeur dans l'onglet Réseau) ; TeteSite :
	// fiche du site (modèle, onglet Profils réseau).
	Tete                  *fiche.TeteBoitier
	TeteSite              *fiche.TeteSite
	Titre, Action, Retour string
	// Retirer : action qui retire le profil propre au boîtier édité.
	Retirer string
	// AuSite : le profil créé ici peut être un profil du site du boîtier
	// (case cochée d'avance).
	AuSite             bool
	Ancien             int64
	Nom                string
	Interfaces         []ifaceForm
	VLANs              []vlanForm
	Routes             []routeForm
	Passerelle, PassIf string
	DNS                []string
	Choix              []string // interfaces proposées (VLAN, routes, passerelle)
	VLANConnus         []int
	DNSRecents         []string
	AdressesSaisies    []string // proposées pour la passerelle
}

// Modes et vitesses proposés.
func (editeur) Modes() []string    { return []string{"dhcp", "fixe", "aucun"} }
func (editeur) Vitesses() []int    { return []int{0, 10, 100, 1000, 2500, 5000, 10000} }
func (editeur) Duplexes() []string { return []string{"", "full", "half"} }

// Rang rend le numéro affiché de l'élément d'indice i (« Adresse 1 »…).
func (editeur) Rang(i int) int { return i + 1 }

// nouvelEditeur prépare le formulaire de p ; interfaces : celles proposées.
func nouvelEditeur(p agentproto.Profil, interfaces []string) editeur {
	e := editeur{Nom: p.Nom, DNS: append(slices.Clone(p.DNS), make([]string, dnsEnPlus)...)}
	for _, i := range p.Interfaces {
		if !slices.Contains(interfaces, i.Nom) {
			interfaces = append(interfaces, i.Nom)
		}
	}
	slices.Sort(interfaces)
	e.Choix = interfaces
	for n, nom := range interfaces {
		f := ifaceForm{I: n, Nom: nom}
		if k := slices.IndexFunc(p.Interfaces, func(i agentproto.InterfaceProfil) bool { return i.Nom == nom }); k >= 0 {
			i := p.Interfaces[k]
			f.Mode, f.Adresses, f.MTU, f.Vitesse, f.Duplex = i.Mode, slices.Clone(i.Adresses), i.MTU, i.Vitesse, i.Duplex
		}
		f.Adresses = append(f.Adresses, make([]string, adressesEnPlus)...)
		e.Interfaces = append(e.Interfaces, f)
	}
	for n, v := range p.VLANs {
		e.VLANs = append(e.VLANs, vlanForm{I: n, ID: v.ID, MTU: v.MTU, Parent: v.Parent, Mode: v.Mode,
			Adresses: append(slices.Clone(v.Adresses), make([]string, adressesEnPlus)...)})
	}
	for k := range vlansEnPlus {
		e.VLANs = append(e.VLANs, vlanForm{I: len(p.VLANs) + k, Mode: "fixe", Adresses: make([]string, adressesEnPlus)})
	}
	for n, rt := range p.Routes {
		e.Routes = append(e.Routes, routeForm{I: n, Reseau: rt.Reseau, Via: rt.Via, Interface: rt.Interface})
	}
	for k := range routesEnPlus {
		e.Routes = append(e.Routes, routeForm{I: len(p.Routes) + k})
	}
	if p.Passerelle != nil {
		e.Passerelle, e.PassIf = p.Passerelle.Adresse, p.Passerelle.Interface
	}
	for _, i := range p.Interfaces {
		e.AdressesSaisies = append(e.AdressesSaisies, hotes(i.Adresses)...)
	}
	for _, v := range p.VLANs {
		e.AdressesSaisies = append(e.AdressesSaisies, hotes(v.Adresses)...)
		if iface := v.Parent + "." + strconv.Itoa(v.ID); !slices.Contains(e.Choix, iface) {
			e.Choix = append(e.Choix, iface)
		}
	}
	return e
}

// hotes rend les adresses sans masque.
func hotes(cidrs []string) []string {
	var h []string
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			h = append(h, p.Addr().String())
		}
	}
	return h
}

// lireFormulaire relit le profil saisi dans l'éditeur.
func lireFormulaire(r *http.Request) agentproto.Profil {
	r.ParseForm()
	f := r.PostForm
	p := agentproto.Profil{Nom: strings.TrimSpace(f.Get("nom"))}
	nonVides := func(vs []string) []string {
		var r []string
		for _, v := range vs {
			if v = strings.TrimSpace(v); v != "" {
				r = append(r, v)
			}
		}
		return r
	}
	entier := func(cle string) int { n, _ := strconv.Atoi(strings.TrimSpace(f.Get(cle))); return n }
	for n := range maxLignes {
		k := "if_" + strconv.Itoa(n) + "_"
		if !f.Has(k + "nom") {
			break
		}
		mode := f.Get(k + "mode")
		if mode == "" {
			continue // interface hors du profil
		}
		p.Interfaces = append(p.Interfaces, agentproto.InterfaceProfil{
			Nom: f.Get(k + "nom"), Mode: mode, Adresses: nonVides(f[k+"adr"]),
			MTU: entier(k + "mtu"), Vitesse: entier(k + "vitesse"), Duplex: f.Get(k + "duplex"),
		})
	}
	for n := range maxLignes {
		k := "vlan_" + strconv.Itoa(n) + "_"
		if !f.Has(k + "id") {
			break
		}
		if strings.TrimSpace(f.Get(k+"id")) == "" {
			continue
		}
		p.VLANs = append(p.VLANs, agentproto.VLANProfil{
			ID: entier(k + "id"), Parent: f.Get(k + "parent"), Mode: f.Get(k + "mode"),
			Adresses: nonVides(f[k+"adr"]), MTU: entier(k + "mtu"),
		})
	}
	for n := range maxLignes {
		k := "route_" + strconv.Itoa(n) + "_"
		if !f.Has(k + "reseau") {
			break
		}
		reseau, via := strings.TrimSpace(f.Get(k+"reseau")), strings.TrimSpace(f.Get(k+"via"))
		if reseau == "" && via == "" {
			continue
		}
		p.Routes = append(p.Routes, agentproto.Route{Reseau: reseau, Via: via, Interface: f.Get(k + "if")})
	}
	if gw := strings.TrimSpace(f.Get("gw")); gw != "" {
		p.Passerelle = &agentproto.Passerelle{Adresse: gw, Interface: f.Get("gw_if")}
	}
	p.DNS = nonVides(f["dns"])
	return p
}

// propositions remplit les valeurs proposées : VLAN déjà déclarés et DNS
// récents parmi les profils en cours.
func propositions(ctx context.Context, d *app.Deps, e *editeur, lignes []Ligne) error {
	for _, l := range lignes {
		for _, v := range l.Profil.VLANs {
			if !slices.Contains(e.VLANConnus, v.ID) {
				e.VLANConnus = append(e.VLANConnus, v.ID)
			}
		}
	}
	slices.Sort(e.VLANConnus)
	rows, err := d.DB.QueryContext(ctx, `SELECT DISTINCT j.value FROM profils_reseau p, json_each(p.contenu, '$.dns') j
		WHERE p.remplace_le IS NULL AND p.retire_le IS NULL AND j.type = 'text' ORDER BY p.cree_le DESC LIMIT 10`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var dns string
		if err := rows.Scan(&dns); err != nil {
			return err
		}
		e.DNSRecents = append(e.DNSRecents, dns)
	}
	return rows.Err()
}

// interfacesConnues rend les interfaces ethernet remontées par les
// boîtiers de c (le boîtier, ou les boîtiers du site), eth0 si aucun n'en
// remonte, puis les interfaces des profils donnés.
func interfacesConnues(ctx context.Context, d *app.Deps, c Cible, lignes []Ligne) ([]string, error) {
	requete, id := `SELECT IFNULL(reseau_json, '') FROM boitiers WHERE site_id = ? AND revoque_le IS NULL`, c.SiteID
	if c.BoitierID != nil {
		requete, id = `SELECT IFNULL(reseau_json, '') FROM boitiers WHERE id = ?`, c.BoitierID
	}
	var ifaces []string
	if id != nil {
		rows, err := d.DB.QueryContext(ctx, requete, *id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var brut string
			if err := rows.Scan(&brut); err != nil {
				return nil, err
			}
			var r agentproto.Reseau
			if brut == "" || json.Unmarshal([]byte(brut), &r) != nil {
				continue
			}
			for _, i := range r.Interfaces {
				if i.Type == "ethernet" && !slices.Contains(ifaces, i.Nom) {
					ifaces = append(ifaces, i.Nom)
				}
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	if len(ifaces) == 0 {
		ifaces = []string{"eth0"} // boîtier d'un agent antérieur, ou site sans boîtier
	}
	for _, l := range lignes {
		for _, i := range l.Profil.Interfaces {
			if !slices.Contains(ifaces, i.Nom) {
				ifaces = append(ifaces, i.Nom)
			}
		}
	}
	return ifaces, nil
}

func pageEditeurBoitier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	ctx := r.Context()
	ls, _, err := Liste(ctx, d, b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var p agentproto.Profil
	var ancien int64
	if v := r.PathValue("pid"); v != "" {
		pid, err := strconv.ParseInt(v, 10, 64)
		i := slices.IndexFunc(ls, func(l Ligne) bool { return l.ID == pid })
		if err != nil || i < 0 {
			introuvable(w, r, nil)
			return
		}
		p = ls[i].Profil
		if !ls[i].Modele() {
			ancien = pid // un modèle modifié ici devient un profil du boîtier
		}
	}
	ifaces, err := interfacesConnues(ctx, d, Cible{BoitierID: &b.ID}, ls)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t, err := teteReseau(r, d, b.ID)
	if err != nil {
		introuvable(w, r, err)
		return
	}
	e := nouvelEditeur(p, ifaces)
	e.Tete = &t
	e.Ancien = ancien
	if ancien != 0 {
		e.Retirer = "/devices/" + strconv.FormatInt(b.ID, 10) + "/profiles/" + strconv.FormatInt(ancien, 10) + "/retire"
	}
	e.AuSite = r.PathValue("pid") == "" && peutCreerAuSite(r, b)
	e.Titre = b.Nom
	e.Action = "/devices/" + strconv.FormatInt(b.ID, 10) + "/profiles"
	e.Retour = reseauDe(b.ID)
	afficherEditeur(w, r, d, e, ls, http.StatusOK, "")
}

func pageEditeurSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, nom, ok, err := siteVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	ctx := r.Context()
	ls, err := ModelesDuSite(ctx, d, site)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var p agentproto.Profil
	var ancien int64
	if v := r.PathValue("pid"); v != "" {
		pid, _ := strconv.ParseInt(v, 10, 64)
		i := slices.IndexFunc(ls, func(l Ligne) bool { return l.ID == pid })
		if i < 0 {
			introuvable(w, r, nil)
			return
		}
		p, ancien = ls[i].Profil, pid
	}
	ifaces, err := interfacesConnues(ctx, d, Cible{SiteID: &site}, ls)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	e := nouvelEditeur(p, ifaces)
	e.Ancien = ancien
	e.Titre = nom
	e.Action = "/sites/" + strconv.FormatInt(site, 10) + "/profiles"
	e.Retour = e.Action
	if ancien != 0 {
		e.Retirer = e.Action + "/" + strconv.FormatInt(ancien, 10) + "/retire"
	}
	if e.TeteSite, err = teteSite(r, d, site); err != nil {
		introuvable(w, r, err)
		return
	}
	afficherEditeur(w, r, d, e, ls, http.StatusOK, "")
}

func afficherEditeur(w http.ResponseWriter, r *http.Request, d *app.Deps, e editeur, ls []Ligne, code int, message string) {
	if err := propositions(r.Context(), d, &e, ls); err != nil {
		erreurInterne(w, r, err)
		return
	}
	// Toujours ouvert depuis un boîtier (Tete) ou un site (TeteSite).
	nav := "boitiers"
	if e.TeteSite != nil {
		nav = "sites"
	}
	ui.Afficher(w, r, gabarits, "editeur", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "profiles.editor.title"), Nav: nav, Donnees: e, Message: message})
}

// peutCreerAuSite dit si un profil créé depuis le boîtier b peut être un
// profil de son site : boîtier rattaché, et droit de gérer ceux du site.
func peutCreerAuSite(r *http.Request, b boitierVu) bool {
	u := app.UtilisateurDe(r.Context())
	return b.SiteID != nil && u != nil && u.Peut(droits.AdressesGerer)
}

func enregistrerBoitier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	b, ok, err := boitierVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	ls, _, err := Liste(r.Context(), d, b.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	c := Cible{BoitierID: &b.ID}
	// Un profil neuf va au site du boîtier quand la case est cochée : ses
	// autres boîtiers le reçoivent aussi.
	if r.PostFormValue("ancien") == "0" && r.PostFormValue("au_site") == "1" && peutCreerAuSite(r, b) {
		c = Cible{SiteID: b.SiteID}
	}
	enregistrerFormulaire(w, r, d, c, b.Nom, "/devices/"+strconv.FormatInt(b.ID, 10)+"/profiles", reseauDe(b.ID), ls)
}

func enregistrerSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	site, nom, ok, err := siteVisible(r, d)
	if err != nil || !ok {
		introuvable(w, r, err)
		return
	}
	ls, err := ModelesDuSite(r.Context(), d, site)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	id := strconv.FormatInt(site, 10)
	enregistrerFormulaire(w, r, d, Cible{SiteID: &site}, nom, "/sites/"+id+"/profiles", "/sites/"+id+"/profiles", ls)
}

func enregistrerFormulaire(w http.ResponseWriter, r *http.Request, d *app.Deps, c Cible, titre, action, retour string, ls []Ligne) {
	p := lireFormulaire(r)
	ancien, _ := strconv.ParseInt(r.PostFormValue("ancien"), 10, 64)
	_, err := Enregistrer(r.Context(), d, acteurDe(r), c, ancien, p, "hub")
	if err == nil {
		http.Redirect(w, r, retour, http.StatusSeeOther)
		return
	}
	var message string
	switch {
	case errors.Is(err, ErrInvalide):
		message = Message(r.Context(), err)
	case errors.Is(err, ErrNomPris):
		message = i18n.TC(r.Context(), "profiles.error.name_taken")
	case errors.Is(err, ErrIntrouvable):
		introuvable(w, r, nil)
		return
	default:
		erreurInterne(w, r, err)
		return
	}
	ifaces, err := interfacesConnues(r.Context(), d, c, ls)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	e := nouvelEditeur(p, ifaces)
	e.Ancien, e.Titre, e.Action, e.Retour = ancien, titre, action, retour
	// Créé depuis la page d'un boîtier pour son site : l'éditeur reste
	// celui du boîtier.
	if strings.HasPrefix(action, "/devices/") && c.SiteID != nil {
		if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err == nil {
			c, e.AuSite = Cible{BoitierID: &id}, true
		}
	}
	if c.BoitierID != nil {
		t, err := teteReseau(r, d, *c.BoitierID)
		if err != nil {
			introuvable(w, r, err)
			return
		}
		e.Tete = &t
	}
	if c.SiteID != nil {
		if e.TeteSite, err = teteSite(r, d, *c.SiteID); err != nil {
			introuvable(w, r, err)
			return
		}
	}
	afficherEditeur(w, r, d, e, ls, http.StatusBadRequest, message)
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("profils: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

// teteSite lit l'en-tête de la fiche du site, onglet Profils réseau.
func teteSite(r *http.Request, d *app.Deps, site int64) (*fiche.TeteSite, error) {
	t, err := fiche.Site(r.Context(), d, app.UtilisateurDe(r.Context()), site)
	if errors.Is(err, fiche.ErrIntrouvable) {
		return nil, ErrIntrouvable
	}
	t.Onglet = "profiles"
	return &t, err
}

// modelesSite est la donnée du gabarit modeles.
type modelesSite struct {
	Tete    *fiche.TeteSite
	Modeles []Ligne
	// Boitiers : profils propres aux boîtiers du site.
	Boitiers []LigneBoitier
	// Interfaces : celles que règle au moins un modèle, une colonne chacune.
	Interfaces []string
}

// Interface rend le réglage de l'interface nom dans le profil, nil s'il
// ne la règle pas.
func (l Ligne) Interface(nom string) *agentproto.InterfaceProfil {
	for i := range l.Profil.Interfaces {
		if l.Profil.Interfaces[i].Nom == nom {
			return &l.Profil.Interfaces[i]
		}
	}
	return nil
}

// pageModelesSite sert GET /sites/{id}/profiles : modèles de profils du
// site, modifiables par l'admin seulement.
func pageModelesSite(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		introuvable(w, r, nil)
		return
	}
	afficherModelesSite(w, r, d, id, http.StatusOK, "")
}

// afficherModelesSite rend l'onglet Profils réseau du site : ses profils,
// puis ceux qui restent propres à l'un de ses boîtiers.
func afficherModelesSite(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, code int, message string) {
	t, err := teteSite(r, d, id)
	if err != nil {
		introuvable(w, r, err)
		return
	}
	ls, err := ModelesDuSite(r.Context(), d, id)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	v := modelesSite{Tete: t, Modeles: ls}
	if v.Boitiers, err = ProfilsDesBoitiersDuSite(r.Context(), d, id); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ajouter := func(p agentproto.Profil) {
		for _, i := range p.Interfaces {
			if !slices.Contains(v.Interfaces, i.Nom) {
				v.Interfaces = append(v.Interfaces, i.Nom)
			}
		}
	}
	for _, l := range ls {
		ajouter(l.Profil)
	}
	for _, l := range v.Boitiers {
		ajouter(l.Profil)
	}
	slices.Sort(v.Interfaces)
	ui.Afficher(w, r, gabarits, "modeles", ui.Page{Titre: t.Nom + " · " + i18n.TC(r.Context(), "profiles.title"), Nav: "sites", Donnees: v, Code: code, Message: message})
}
