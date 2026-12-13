package docsite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// site is the site of the address /sites/{id}/….
type site struct {
	ID  int64
	Nom string
}

// Chemin returns the address of the site's Réseaux tab.
func (s site) Chemin() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/networks" }

// CheminWifi returns the base of the addresses of the site's Wi-Fi networks.
func (s site) CheminWifi() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/wifi" }

// lireSite returns the URL's site if it exists and the user sees it; 404
// otherwise, without saying which of the two.
func lireSite(w http.ResponseWriter, r *http.Request, d *app.Deps) (site, bool) {
	var s site
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = d.DB.QueryRowContext(r.Context(), `SELECT id, nom FROM sites WHERE id = ?`, id).Scan(&s.ID, &s.Nom)
	}
	switch {
	case err == nil && auth.CanReadSiteDoc(app.UtilisateurDe(r.Context()), &s.ID):
		return s, true
	case err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
		introuvable(w, r)
	default:
		erreurInterne(w, r, err)
	}
	return s, false
}

// objet returns the id {oid} of the URL, 0 for a creation (…/new), -1 if
// it is unreadable.
func objet(r *http.Request) int64 {
	v := r.PathValue("oid")
	if v == "" {
		return 0
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return -1
	}
	return id
}

func tete(r *http.Request, d *app.Deps, s site) (fiche.TeteSite, error) {
	t, err := fiche.Site(r.Context(), d, app.UtilisateurDe(r.Context()), s.ID)
	t.Onglet = "networks"
	return t, err
}

func introuvable(w http.ResponseWriter, r *http.Request) {
	ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "sitedoc.error.not_found"))
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("docsite: %s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

// echec answers a write error: 404 for an object not found, 500
// otherwise. Input errors are rendered by the form.
func echec(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrIntrouvable) {
		introuvable(w, r)
		return
	}
	erreurInterne(w, r, err)
}

// saisieReseau is the input of a network's window (creation or
// modification); Ouverte: the server returns it open (without a script,
// or input refused). VLAN: the input, as is.
type saisieReseau struct {
	Ouverte bool
	Reseau  Reseau
	VLAN    string
}

// saisieDuReseau returns a network's window prefilled with what it is.
func saisieDuReseau(x Reseau, ouverte bool) saisieReseau {
	v := saisieReseau{Ouverte: ouverte, Reseau: x}
	if x.VLAN != 0 {
		v.VLAN = strconv.Itoa(x.VLAN)
	}
	return v
}

// fenetreWifi is the window of a Wi-Fi of the list: Wifi, its input
// (Wifi.ID is 0 for creation); Nom, the saved SSID.
type fenetreWifi struct {
	Wifi    Wifi
	Nom     string
	Ouverte bool
}

// Cle returns the window's id: "wifi-0" for creation.
func (f fenetreWifi) Cle() string { return "wifi-" + strconv.FormatInt(f.Wifi.ID, 10) }

type reseauxDonnees struct {
	Tete    fiche.TeteSite
	Site    site
	Reseaux []ligneReseau
	Wifis   []Wifi
	// Nouveau: the network creation window; FenetresWifi: the Wi-Fi creation
	// window then that of each Wi-Fi, with what is needed to fill them.
	// Empty without the right to document.
	Nouveau      saisieReseau
	FenetresWifi []fenetreWifi
	Securites    []string
	// Reveler: the account reveals the Wi-Fi passwords, as a credential's
	// values (droits.IdentifiantsVoir).
	Reveler bool
}

// afficherListe returns the page of networks and Wi-Fi; nouveau and wifi
// say which window is returned open, and with which input (wifi nil:
// none). An input error returns it with 400.
func afficherListe(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, nouveau saisieReseau, wifi *Wifi, erreur error) {
	ctx := r.Context()
	reseaux, err := Reseaux(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	wifis, err := Wifis(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	equipements, err := Equipements(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reservations, err := reservationsDuSite(ctx, d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	x := reseauxDonnees{Site: s, Wifis: wifis, Nouveau: nouveau, Reveler: app.UtilisateurDe(ctx).Peut(droits.IdentifiantsVoir)}
	x.Reseaux = make([]ligneReseau, len(reseaux))
	for k, n := range reseaux {
		v, err := lireReleve(ctx, d, n)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		x.Reseaux[k] = ligneReseau{n, Occuper(n, equipements, reservations[n.ID], v.Hotes)}
	}
	if app.UtilisateurDe(ctx).Peut(droits.SiteDocumenter) {
		x.Securites = Securites
		x.FenetresWifi = append(x.FenetresWifi, fenetreWifi{})
		for _, f := range wifis {
			x.FenetresWifi = append(x.FenetresWifi, fenetreWifi{Wifi: f, Nom: f.SSID})
		}
		if wifi != nil {
			for k := range x.FenetresWifi {
				if x.FenetresWifi[k].Wifi.ID == wifi.ID {
					x.FenetresWifi[k].Wifi, x.FenetresWifi[k].Ouverte = *wifi, true
				}
			}
		}
	} else {
		x.Nouveau = saisieReseau{}
	}
	afficherFormulaire(w, r, d, "reseaux", s.Nom, s, func(t fiche.TeteSite) any {
		x.Tete = t
		return x
	}, erreur)
}

func listePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	afficherListe(w, r, d, s, saisieReseau{}, nil, nil)
}

// afficherFormulaire returns a form (template nom); an input error
// returns it with 400 and its message.
func afficherFormulaire(w http.ResponseWriter, r *http.Request, d *app.Deps, nom, titre string, s site, donnees func(fiche.TeteSite) any, erreur error) {
	t, err := tete(r, d, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	p := ui.Page{Titre: titre, Nav: "sites", Donnees: donnees(t)}
	var saisie ErrSaisie
	if errors.As(erreur, &saisie) {
		p.Code, p.Message = http.StatusBadRequest, i18n.TC(r.Context(), saisie.Cle)
	}
	ui.Afficher(w, r, gabarits, nom, p)
}

// reseauPage returns, without a script, a network's window open: the
// creation one on the list (…/new), the edit one on the network's page
// (…/edit).
func reseauPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	id := objet(r)
	if id == 0 {
		afficherListe(w, r, d, s, saisieReseau{Ouverte: true}, nil, nil)
		return
	}
	x, err := lireReseau(r.Context(), d, s.ID, id)
	if err != nil {
		echec(w, r, err)
		return
	}
	afficherReseauVue(w, r, d, s, x, r.URL.Query().Get("a"), "", saisieDuReseau(x, true), nil)
}

func reseauEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	x := Reseau{ID: objet(r), SiteID: s.ID, Nom: r.PostFormValue("nom"), VLAN: entier(r.PostFormValue("vlan")),
		SousReseau: r.PostFormValue("sous_reseau"), Passerelle: r.PostFormValue("passerelle"),
		DHCPDebut: r.PostFormValue("dhcp_debut"), DHCPFin: r.PostFormValue("dhcp_fin"), Note: r.PostFormValue("note")}
	if x.ID < 0 {
		introuvable(w, r)
		return
	}
	id, err := ecrireReseau(r.Context(), d, app.UtilisateurDe(r.Context()), s, x)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie) && x.ID == 0:
		afficherListe(w, r, d, s, saisieReseau{true, x, r.PostFormValue("vlan")}, nil, err)
	case errors.As(err, &saisie):
		// The page shows the network as it is, the window the input.
		avant, e := lireReseau(r.Context(), d, s.ID, x.ID)
		if e != nil {
			echec(w, r, e)
			return
		}
		afficherReseauVue(w, r, d, s, avant, "", "", saisieReseau{true, x, r.PostFormValue("vlan")}, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.Chemin()+"/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}

func reseauRetirer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	if err := retirerReseau(r.Context(), d, app.UtilisateurDe(r.Context()), s, objet(r)); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
}

// wifiPage returns, without a script, the list with a Wi-Fi's window
// open: creation (…/wifi/new) or modification (…/wifi/{id}).
func wifiPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	var x Wifi
	if id := objet(r); id != 0 {
		var err error
		if x, err = lireWifi(r.Context(), d, s.ID, id); err != nil {
			echec(w, r, err)
			return
		}
	}
	afficherListe(w, r, d, s, saisieReseau{}, &x, nil)
}

func wifiEnregistrer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	reseau, _ := strconv.ParseInt(r.PostFormValue("reseau"), 10, 64)
	x := Wifi{ID: objet(r), SiteID: s.ID, SSID: r.PostFormValue("ssid"), Securite: r.PostFormValue("securite"),
		Note: r.PostFormValue("note"), ReseauID: reseau,
		MotDePasse: r.PostFormValue(colonneMotDePasse), EffacerMotDePasse: r.PostFormValue("effacer_"+colonneMotDePasse) != ""}
	if x.ID < 0 {
		introuvable(w, r)
		return
	}
	_, err := ecrireWifi(r.Context(), d, app.UtilisateurDe(r.Context()), s, x)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
		// The window comes back without the typed password.
		x.MotDePasse, x.EffacerMotDePasse = "", false
		if avant, e := lireWifi(r.Context(), d, s.ID, x.ID); e == nil {
			x.AvecMotDePasse = avant.AvecMotDePasse
		}
		afficherListe(w, r, d, s, saisieReseau{}, &x, err)
	case err != nil:
		echec(w, r, err)
	default:
		http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
	}
}

func wifiRetirer(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	if err := retirerWifi(r.Context(), d, app.UtilisateurDe(r.Context()), s, objet(r)); err != nil {
		echec(w, r, err)
		return
	}
	http.Redirect(w, r, s.Chemin(), http.StatusSeeOther)
}

// revelerWifi serves POST /sites/{id}/wifi/{oid}/reveal, under elevation
// and with the right to display a credential's values, as a credential's
// reveal: the password in JSON never kept (no-store), under the key
// reveler.js reads. Each reveal is logged: who, which Wi-Fi, which site,
// never the value. No password (or an open Wi-Fi): 404.
func revelerWifi(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	ctx := r.Context()
	x, err := lireWifi(ctx, d, s.ID, objet(r))
	if err == nil && (!x.AvecMotDePasse || x.Securite == "ouvert") {
		err = ErrIntrouvable
	}
	if err != nil {
		echec(w, r, err)
		return
	}
	mdp, err := motDePasseWifi(ctx, d, s.ID, x.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	u := app.UtilisateurDe(ctx)
	if err := journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.site_wifi_revealed", x.SSID+" · "+s.Nom); err != nil {
		// No reveal without a trace.
		erreurInterne(w, r, err)
		return
	}
	rep := struct {
		Valeurs map[string]string `json:"valeurs"`
	}{map[string]string{colonneMotDePasse: mdp}}
	defer clear(rep.Valeurs)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := json.NewEncoder(w).Encode(rep); err != nil {
		log.Printf("docsite: reveal of Wi-Fi %d: %v", x.ID, err)
	}
}
