package publication

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/selecteur"
	"github.com/Ops-Lorva/relais/internal/signature"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// codeErreur returns the HTTP code and the i18n key of a key, signature
// or publication error; ok false for an internal error.
func codeErreur(err error) (int, string, bool) {
	for _, e := range []struct {
		err  error
		code int
		cle  string
	}{
		{ErrPhrase, http.StatusForbidden, "publication.error.passphrase"},
		{ErrClePublique, http.StatusBadRequest, "publication.error.public_key"},
		{ErrSignature, http.StatusBadRequest, "publication.error.signature"},
		{ErrHorsLigne, http.StatusBadRequest, "publication.error.signature"},
		{ErrCleExiste, http.StatusConflict, "publication.error.key_exists"},
		{ErrPasDeCle, http.StatusConflict, "publication.error.no_key"},
		{ErrCible, http.StatusBadRequest, "publication.error.target"},
		{ErrNomScript, http.StatusBadRequest, "publication.error.script_name"},
		{ErrIntrouvable, http.StatusNotFound, "publication.error.not_found"},
	} {
		if errors.Is(err, e.err) {
			return e.code, e.cle, true
		}
	}
	return 0, "", false
}

func erreurInterne(w http.ResponseWriter, r *http.Request, err error) {
	logf("%s %s : %v", r.Method, r.URL.Path, err)
	ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(r.Context(), "ui.error.internal"))
}

// donneesCles is the data of cles.html.
type donneesCles struct {
	Active    *Cle
	Anciennes []Cle
	// Rotation: payload to sign with relais-sign for a new offline key, when
	// the old one is offline too.
	Rotation *rotationVue
}

type rotationVue struct {
	ID, Publique, Charge string
}

// PageSources displays Réglages › Sources et signature with a message and
// the given Signature card; set by the sources package, which imports
// publication. Nil (the package's tests), the card is displayed alone.
var PageSources func(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, carte template.HTML)

// CarteSignature renders the Signature card of Réglages › Sources et
// signature.
func CarteSignature(r *http.Request, d *app.Deps) (template.HTML, error) {
	return carteSignature(r, d, nil)
}

func carteSignature(r *http.Request, d *app.Deps, rot *rotationVue) (template.HTML, error) {
	l, err := cles(r.Context(), d)
	if err != nil {
		return "", err
	}
	f := donneesCles{Rotation: rot}
	for i := range l {
		if l[i].RetireeLe == 0 && f.Active == nil {
			f.Active = &l[i]
		} else {
			f.Anciennes = append(f.Anciennes, l[i])
		}
	}
	return ui.Fragment(r, gabarits, "cles", "carte-signature", f)
}

func afficherCles(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, rot *rotationVue) {
	carte, err := carteSignature(r, d, rot)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	if PageSources != nil {
		PageSources(w, r, d, code, message, carte)
		return
	}
	ui.Afficher(w, r, gabarits, "cles", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "ui.settings.sources"), Nav: "reglages",
		Donnees: carte, Message: message})
}

// refusCles redisplays the keys page with the error, without anything
// entered.
func refusCles(w http.ResponseWriter, r *http.Request, d *app.Deps, err error) {
	code, cle, ok := codeErreur(err)
	if !ok {
		erreurInterne(w, r, err)
		return
	}
	afficherCles(w, r, d, code, i18n.TC(r.Context(), cle), nil)
}

func creerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	_, err := CreerCle(r.Context(), d, app.UtilisateurDe(r.Context()))
	if err != nil {
		refusCles(w, r, d, err)
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

func declarerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	if _, err := declarerCle(r.Context(), d, app.UtilisateurDe(r.Context()), r.PostFormValue("publique")); err != nil {
		refusCles(w, r, d, err)
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

func tournerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	rot := Rotation{PhraseAncienne: r.PostFormValue("ancienne_phrase"), Signature: r.PostFormValue("signature")}
	if r.PostFormValue("nouvelle") == "hors_ligne" {
		rot.Publique = r.PostFormValue("publique")
		if rot.Publique == "" {
			rot.Publique = " " // empty key: refused as malformed
		}
	}
	// First step of an offline signed rotation: display the payload.
	if r.PostFormValue("etape") == "charge" {
		id, publique, err := lirePublique(rot.Publique)
		if err != nil {
			refusCles(w, r, d, err)
			return
		}
		afficherCles(w, r, d, http.StatusOK, "", &rotationVue{ID: id, Publique: publique, Charge: string(signature.ChargeCle(id, publique))})
		return
	}
	if _, err := tournerCle(ctx, d, app.UtilisateurDe(ctx), rot); err != nil {
		refusCles(w, r, d, err)
		return
	}
	http.Redirect(w, r, "/settings/sources", http.StatusSeeOther)
}

// choix is a checkbox of the target.
type choix struct {
	ID     int64
	Nom    string
	Ancien bool // agent without scripts: will receive nothing
}

// donneesPublier is the data of publier.html. Selection: the chosen
// target (tous or selection); Sel: sites and groups retained by the
// selector; Coches: checked boxes.
type donneesPublier struct {
	ScriptID      int64
	Nom           string
	Slug, Version string
	Cle           *Cle
	Charge        string
	Selection     bool
	Sel           selecteur.Selecteur
	Boitiers      []choix
	Coches        map[int64]bool
	Anciens       int // boxes whose agent does not serve the scripts
}

// champCible prefixes the fields of the target's selector.
const champCible = "dest"

func idScript(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil
}

func pagePublier(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idScript(r)
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "publication.error.not_found"))
		return
	}
	afficherPublier(w, r, d, id, saisie{}, http.StatusOK, "")
}

// saisie is what the page redisplays of a submission: choice of the
// target, retained sites and groups, checked boxes, selector search.
type saisie struct {
	Selection bool
	Sel       selecteur.Selection
	Boitiers  []int64
	Q         string
	Ouvrir    bool
}

func afficherPublier(w http.ResponseWriter, r *http.Request, d *app.Deps, id int64, sa saisie, code int, message string) {
	ctx := r.Context()
	s, err := lireScript(ctx, d, id)
	if errors.Is(err, ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "publication.error.not_found"))
		return
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	f := donneesPublier{ScriptID: id, Nom: s.Nom, Slug: s.Slug, Version: s.Version, Selection: sa.Selection, Coches: map[int64]bool{}}
	for _, b := range sa.Boitiers {
		f.Coches[b] = true
	}
	if f.Sel, err = selecteur.Construire(ctx, d, champCible, "gsd", sa.Sel); err != nil {
		erreurInterne(w, r, err)
		return
	}
	if sa.Ouvrir {
		if err := f.Sel.Ouvrir(ctx, d, sa.Q); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	if c, err := CleActive(ctx, d); err == nil {
		f.Cle = &c
	} else if !errors.Is(err, ErrPasDeCle) {
		erreurInterne(w, r, err)
		return
	}
	charge, _, err := ChargeScript(ctx, d, id)
	switch {
	case errors.Is(err, ErrNomScript):
		if message == "" {
			message, code = i18n.TC(ctx, "publication.error.script_name"), http.StatusBadRequest
		}
	case err != nil:
		erreurInterne(w, r, err)
		return
	default:
		f.Charge = string(charge)
	}
	if err := lireChoix(ctx, d, &f); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "publier", ui.Page{Code: code, Titre: i18n.TC(ctx, "publication.publish.title", s.Nom), Nav: "scripts", Donnees: f, Message: message})
}

// lireChoix reads the non-revoked boxes offered as targets.
func lireChoix(ctx context.Context, d *app.Deps, f *donneesPublier) error {
	rows, err := d.DB.QueryContext(ctx, `SELECT b.id, IFNULL(b.nom, ''), IFNULL(s.nom, ''), IFNULL(b.version_agent, '')
		FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id WHERE b.revoque_le IS NULL ORDER BY b.nom, b.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c choix
		var site, version string
		if err := rows.Scan(&c.ID, &c.Nom, &site, &version); err != nil {
			return err
		}
		if site != "" {
			c.Nom += " · " + site
		}
		c.Ancien = agentproto.AgentSansScripts(version)
		if c.Ancien {
			f.Anciens++
		}
		f.Boitiers = append(f.Boitiers, c)
	}
	return rows.Err()
}

// lireIDs reads the integers of a repeated field; an unreadable value
// makes the target invalid.
func lireIDs(valeurs []string) ([]int64, bool) {
	var ids []int64
	for _, v := range valeurs {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

func publierHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idScript(r)
	if !ok {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "publication.error.not_found"))
		return
	}
	ctx := r.Context()
	sel, action, q := selecteur.Lire(r, champCible)
	c := Cible{Tous: r.PostForm.Get("cible") == cibleTous}
	sites, ok1 := lireIDs(r.PostForm["site"]) // old form
	boitiers, ok2 := lireIDs(r.PostForm["boitier"])
	sa := saisie{Selection: !c.Tous, Boitiers: boitiers, Q: q}
	if action != "" {
		// Selector action: the page is redisplayed, nothing is published.
		var err error
		if sa.Sel, err = selecteur.AppliquerTypes(ctx, d, "gsd", sel, action); err != nil {
			erreurInterne(w, r, err)
			return
		}
		sa.Ouvrir = action == "?"
		afficherPublier(w, r, d, id, sa, http.StatusOK, "")
		return
	}
	sa.Sel = sel
	if !c.Tous {
		c.Sites, c.Boitiers, c.Groupes = append(sel.Sites, sites...), boitiers, sel.Groupes
	}
	var err error
	if !ok1 || !ok2 {
		err = ErrCible
	} else {
		_, err = signerEtPublier(ctx, d, app.UtilisateurDe(ctx), id, r.PostForm.Get("phrase"), r.PostForm.Get("signature"), c)
	}
	if err != nil {
		code, cle, ok := codeErreur(err)
		if !ok {
			erreurInterne(w, r, err)
			return
		}
		if code == http.StatusNotFound {
			ui.Erreur(w, r, code, i18n.TC(ctx, cle))
			return
		}
		afficherPublier(w, r, d, id, sa, code, i18n.TC(ctx, cle))
		return
	}
	http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func retirerHTTP(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	id, ok := idScript(r)
	pub, err := strconv.ParseInt(r.PathValue("pub"), 10, 64)
	if ok && err == nil {
		ctx := r.Context()
		err = retirer(ctx, d, app.UtilisateurDe(ctx), id, pub)
	}
	switch {
	case !ok || err != nil && (errors.Is(err, ErrIntrouvable) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, sql.ErrNoRows)):
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(r.Context(), "publication.error.not_found"))
	case err != nil:
		erreurInterne(w, r, err)
	default:
		http.Redirect(w, r, "/scripts/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
	}
}
