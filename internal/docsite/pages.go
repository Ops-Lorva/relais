package docsite

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// site est le site de l'adresse /sites/{id}/….
type site struct {
	ID  int64
	Nom string
}

// Chemin rend l'adresse de l'onglet Réseaux du site.
func (s site) Chemin() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/networks" }

// CheminWifi rend la base des adresses des Wi-Fi du site.
func (s site) CheminWifi() string { return "/sites/" + strconv.FormatInt(s.ID, 10) + "/wifi" }

// lireSite rend le site de l'URL s'il existe et que l'utilisateur le voit ;
// 404 sinon, sans dire lequel des deux.
func lireSite(w http.ResponseWriter, r *http.Request, d *app.Deps) (site, bool) {
	var s site
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = d.DB.QueryRowContext(r.Context(), `SELECT id, nom FROM sites WHERE id = ?`, id).Scan(&s.ID, &s.Nom)
	}
	switch {
	case err == nil && auth.PeutVoirSite(app.UtilisateurDe(r.Context()), &s.ID):
		return s, true
	case err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
		introuvable(w, r)
	default:
		erreurInterne(w, r, err)
	}
	return s, false
}

// objet rend l'id {oid} de l'URL, 0 pour une création (…/new), -1 s'il
// est illisible.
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

// echec répond à une erreur d'écriture : 404 pour un objet introuvable,
// 500 sinon. Les erreurs de saisie sont rendues par le formulaire.
func echec(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrIntrouvable) {
		introuvable(w, r)
		return
	}
	erreurInterne(w, r, err)
}

// saisieReseau est la saisie de la fenêtre d'un réseau (création ou
// modification) ; Ouverte : le serveur la rend ouverte (sans script, ou
// saisie refusée). VLAN : la saisie, telle quelle.
type saisieReseau struct {
	Ouverte bool
	Reseau  Reseau
	VLAN    string
}

// saisieDuReseau rend la fenêtre d'un réseau préremplie de ce qu'il est.
func saisieDuReseau(x Reseau, ouverte bool) saisieReseau {
	v := saisieReseau{Ouverte: ouverte, Reseau: x}
	if x.VLAN != 0 {
		v.VLAN = strconv.Itoa(x.VLAN)
	}
	return v
}

// fenetreWifi est la fenêtre d'un Wi-Fi de la liste : Wifi, sa saisie
// (Wifi.ID vaut 0 pour la création) ; Nom, le SSID enregistré.
type fenetreWifi struct {
	Wifi    Wifi
	Nom     string
	Ouverte bool
}

// Cle rend l'id de la fenêtre : « wifi-0 » pour la création.
func (f fenetreWifi) Cle() string { return "wifi-" + strconv.FormatInt(f.Wifi.ID, 10) }

type reseauxDonnees struct {
	Tete    fiche.TeteSite
	Site    site
	Reseaux []ligneReseau
	Wifis   []Wifi
	// Nouveau : la fenêtre de création d'un réseau ; FenetresWifi : celle
	// de création d'un Wi-Fi puis celle de chaque Wi-Fi, avec ce qu'il
	// faut pour les remplir. Vides sans le droit de documenter.
	Nouveau      saisieReseau
	FenetresWifi []fenetreWifi
	Identifiants []Choix
	Securites    []string
}

// afficherListe rend la page des réseaux et des Wi-Fi ; nouveau et wifi
// disent quelle fenêtre est rendue ouverte, et avec quelle saisie (wifi
// nil : aucune). Une erreur de saisie la rend en 400.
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
	x := reseauxDonnees{Site: s, Wifis: wifis, Nouveau: nouveau}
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
		if x.Identifiants, err = identifiantsDuSite(ctx, d, s.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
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

// afficherFormulaire rend un formulaire (gabarit nom) ; une erreur de
// saisie le rend en 400 avec son message.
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

// reseauPage rend, sans script, la fenêtre d'un réseau ouverte : celle de
// création sur la liste (…/new), celle de modification sur la page du
// réseau (…/edit).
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
		// La page montre le réseau tel qu'il est, la fenêtre la saisie.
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

// wifiPage rend, sans script, la liste avec la fenêtre d'un Wi-Fi ouverte :
// création (…/wifi/new) ou modification (…/wifi/{id}).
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
	identifiant, _ := strconv.ParseInt(r.PostFormValue("identifiant"), 10, 64)
	x := Wifi{ID: objet(r), SiteID: s.ID, SSID: r.PostFormValue("ssid"), Securite: r.PostFormValue("securite"),
		Note: r.PostFormValue("note"), ReseauID: reseau, IdentifiantID: identifiant}
	if x.ID < 0 {
		introuvable(w, r)
		return
	}
	_, err := ecrireWifi(r.Context(), d, app.UtilisateurDe(r.Context()), s, x)
	var saisie ErrSaisie
	switch {
	case errors.As(err, &saisie):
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
