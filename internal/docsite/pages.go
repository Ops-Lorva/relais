package docsite

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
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

func listePage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	reseaux, err := Reseaux(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	wifis, err := Wifis(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	equipements, err := Equipements(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	reservations, err := reservationsDuSite(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	t, err := tete(r, d, s)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	lignes := make([]ligneReseau, len(reseaux))
	for k, x := range reseaux {
		v, err := lireReleve(r.Context(), d, x)
		if err != nil {
			erreurInterne(w, r, err)
			return
		}
		lignes[k] = ligneReseau{x, Occuper(x, equipements, reservations[x.ID], v.Hotes)}
	}
	ui.Afficher(w, r, gabarits, "reseaux", ui.Page{Titre: s.Nom, Nav: "sites", Donnees: struct {
		Tete    fiche.TeteSite
		Site    site
		Reseaux []ligneReseau
		Wifis   []Wifi
	}{t, s, lignes, wifis}})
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

type reseauDonnees struct {
	Tete   fiche.TeteSite
	Site   site
	Reseau Reseau
	// VLAN : la saisie, telle quelle.
	VLAN string
}

func afficherReseau(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Reseau, vlan string, erreur error) {
	titre := x.Nom
	if x.ID == 0 {
		titre = i18n.TC(r.Context(), "sitedoc.network.new")
	}
	afficherFormulaire(w, r, d, "reseau", titre, s, func(t fiche.TeteSite) any { return reseauDonnees{t, s, x, vlan} }, erreur)
}

func reseauPage(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	s, ok := lireSite(w, r, d)
	if !ok {
		return
	}
	var x Reseau
	if id := objet(r); id != 0 {
		var err error
		if x, err = lireReseau(r.Context(), d, s.ID, id); err != nil {
			echec(w, r, err)
			return
		}
	}
	vlan := ""
	if x.VLAN != 0 {
		vlan = strconv.Itoa(x.VLAN)
	}
	afficherReseau(w, r, d, s, x, vlan, nil)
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
	case errors.As(err, &saisie):
		afficherReseau(w, r, d, s, x, r.PostFormValue("vlan"), err)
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

type wifiDonnees struct {
	Tete         fiche.TeteSite
	Site         site
	Wifi         Wifi
	Reseaux      []Reseau
	Identifiants []Choix
	Securites    []string
}

func afficherWifi(w http.ResponseWriter, r *http.Request, d *app.Deps, s site, x Wifi, erreur error) {
	reseaux, err := Reseaux(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	identifiants, err := identifiantsDuSite(r.Context(), d, s.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	titre := x.SSID
	if x.ID == 0 {
		titre = i18n.TC(r.Context(), "sitedoc.wifi.new")
	}
	afficherFormulaire(w, r, d, "wifi", titre, s, func(t fiche.TeteSite) any {
		return wifiDonnees{t, s, x, reseaux, identifiants, Securites}
	}, erreur)
}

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
	afficherWifi(w, r, d, s, x, nil)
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
		afficherWifi(w, r, d, s, x, err)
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
