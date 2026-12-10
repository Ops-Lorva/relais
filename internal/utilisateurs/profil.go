package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"net"
	"net/http"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/notifications"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// vuePreferences est Mon compte › Préférences.
type vuePreferences struct {
	Langues     []choixLangue
	Abonnements template.HTML // carte du paquet notifications
	Ko          bool
}

type vueProfil struct {
	Nom         string
	Cles        []Cle
	Ko          bool
	Identifiant string     // identifiant court du boîtier
	PINLe       int64      // 0 : PIN non défini
	PINTire     string     // PIN tout juste tiré, affiché cette seule fois
	PINAChanger bool       // PIN d'avant la règle des 8 chiffres
	Rebond      *vueRebond // nil : rebond SSH désactivé
	// Fichier de config SSH : jeton en cours (nil : aucun), jeton tout
	// juste tiré, affiché cette seule fois, et URL du hub pour curl.
	Jeton     *jetonConfig
	JetonTire string
	URLHub    string
	// Clés d'API : section montrée avec le droit (ClesAPIPermises), clés
	// en cours, clé tout juste tirée, affichée cette seule fois.
	ClesAPIPermises bool
	ClesAPI         []cleAPI
	CleAPITiree     string
}

// tires porte les secrets tout juste tirés, affichés une seule fois.
type tires struct{ PIN, Jeton, CleAPI string }

// vueRebond donne de quoi rebondir en SSH par le hub.
type vueRebond struct {
	Empreinte  string // de la clé d'hôte, SHA256:…
	KnownHosts string // ligne known_hosts ; vide sans RELAIS_PUBLIC_URL ni RELAIS_SSH_HOST
	Hote, Port string
	Saut       string // hôte[:port] pour ssh -J, port omis s'il vaut 22
}

// rebondSSH rend la vue du rebond SSH, nil s'il est désactivé ; l'adresse
// et le port sont ceux de Réglages → Réseau, à défaut de l'environnement.
func rebondSSH(ctx context.Context, d *app.Deps) (*vueRebond, error) {
	p, err := bastion.LirePublication(ctx, d)
	if err != nil || p.Coupe {
		return nil, err
	}
	pub, err := bastion.CleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	v := &vueRebond{Empreinte: ssh.FingerprintSHA256(pub), Hote: p.Hote, Port: p.PortPublie}
	if v.Hote != "" && v.Port != "" {
		hote := v.Hote
		v.Saut = v.Hote
		if strings.Contains(v.Hote, ":") {
			v.Saut = "[" + v.Hote + "]"
		}
		if v.Port != "22" {
			hote = "[" + v.Hote + "]:" + v.Port
			v.Saut = net.JoinHostPort(v.Hote, v.Port)
		}
		v.KnownHosts = hote + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	}
	return v, nil
}

// choixLangue est une langue de la liste, nommée dans sa propre langue.
type choixLangue struct {
	Code, Nom string
	Choisie   bool
}

// pageProfil affiche le profil de l'utilisateur connecté, avec un message
// (ko : message d'erreur).
func pageProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	afficherProfil(w, r, d, code, message, ko, tires{})
}

// afficherProfil est pageProfil avec le PIN ou le jeton de config SSH qui
// viennent d'être tirés.
func afficherProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool, t tires) {
	u := app.UtilisateurDe(r.Context())
	// A key created by the previous request is shown on this page only.
	if r.Method == http.MethodGet && t.CleAPI == "" {
		if t.CleAPI = clesTirees.prendre(u.ID); t.CleAPI != "" {
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	cles, err := clesDe(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	identifiant, err := techniciens.Identifiant(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var pinLe sql.NullInt64
	if err := d.DB.QueryRowContext(r.Context(), `SELECT pin_le FROM utilisateurs WHERE id = ? AND pin_empreinte IS NOT NULL`, u.ID).Scan(&pinLe); err != nil && !errors.Is(err, sql.ErrNoRows) {
		erreurInterne(w, r, err)
		return
	}
	aChanger, err := techniciens.PINAChanger(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	rebond, err := rebondSSH(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	jeton, err := jetonEnCours(r.Context(), d, u.ID)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	var clesAPI []cleAPI
	permises := u.Peut(droits.APICles)
	if permises {
		if clesAPI, err = clesAPIDe(r.Context(), d, u.ID); err != nil {
			erreurInterne(w, r, err)
			return
		}
	}
	urlHub := d.Cfg.URLPublique
	if urlHub == "" {
		urlHub = "https://" + r.Host
	}
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "ui.account.field"), Nav: "compte.terrain", Message: message,
		Donnees: vueProfil{Nom: u.Nom, Cles: cles, Ko: ko, Identifiant: identifiant, PINLe: pinLe.Int64, PINTire: t.PIN, PINAChanger: aChanger && t.PIN == "", Rebond: rebond,
			Jeton: jeton, JetonTire: t.Jeton, URLHub: urlHub, ClesAPIPermises: permises, ClesAPI: clesAPI, CleAPITiree: t.CleAPI}})
}

// pagePreferences affiche Mon compte › Préférences : langue (seul endroit
// où elle se choisit), thème, notifications par mail.
func pagePreferences(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool) {
	courante := i18n.LangueDe(r.Context())
	v := vuePreferences{Ko: ko}
	for _, l := range i18n.Langues {
		v.Langues = append(v.Langues, choixLangue{Code: l, Nom: i18n.T(l, "profile.language.name"), Choisie: l == courante})
	}
	var err error
	if v.Abonnements, err = notifications.CarteAbonnements(r, d); err != nil {
		erreurInterne(w, r, err)
		return
	}
	ui.Afficher(w, r, gabarits, "preferences", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "ui.account.preferences"), Nav: "compte.preferences",
		Message: message, Donnees: v})
}

func changerMotDePasse(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	ancien, nouveau := r.PostFormValue("ancien"), r.PostFormValue("nouveau")
	var hash string
	if err := d.DB.QueryRowContext(ctx, `SELECT mdp_hash FROM utilisateurs WHERE id = ?`, u.ID).Scan(&hash); err != nil {
		erreurInterne(w, r, err)
		return
	}
	message := ""
	switch {
	case !auth.VerifierMotDePasse(hash, ancien):
		message = i18n.TC(ctx, "profile.password.wrong")
	case len([]rune(nouveau)) < minMotDePasse:
		message = messageErreur(ctx, errCourt)
	case nouveau != r.PostFormValue("confirmation"):
		message = i18n.TC(ctx, "profile.password.mismatch")
	}
	if message != "" {
		auth.AfficherSecurite(w, r, message, http.StatusBadRequest)
		return
	}
	hash, err := auth.HacherMotDePasse(nouveau)
	if err == nil {
		_, err = d.DB.ExecContext(ctx, `UPDATE utilisateurs SET mdp_hash = ? WHERE id = ?`, hash, u.ID)
	}
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.password_changed", "")
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	auth.AfficherSecurite(w, r, i18n.TC(ctx, "profile.password.changed"), http.StatusOK)
}

// changerLangue enregistre la langue de l'utilisateur connecté.
func changerLangue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	langue := r.PostFormValue("langue")
	if !slices.Contains(i18n.Langues, langue) {
		pagePreferences(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.language.unknown"), true)
		return
	}
	_, err := d.DB.ExecContext(ctx, `UPDATE utilisateurs SET langue = ? WHERE id = ?`, langue, u.ID)
	if err == nil {
		err = journal.Ecrire(ctx, d.DB, &u.ID, u.Nom, nil, "journal.language_changed", langue)
	}
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	http.Redirect(w, r, "/account/preferences", http.StatusSeeOther)
}
