package utilisateurs

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/bastion"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/techniciens"
	"github.com/Ops-Lorva/relais/internal/ui"
)

type vueProfil struct {
	Nom         string
	Cles        []Cle
	Langues     []choixLangue
	Ko          bool
	Identifiant string     // identifiant court du boîtier
	PINLe       int64      // 0 : PIN non défini
	PINTire     string     // PIN tout juste tiré, affiché cette seule fois
	Rebond      *vueRebond // nil : rebond SSH désactivé
}

// vueRebond donne de quoi rebondir en SSH par le hub.
type vueRebond struct {
	Empreinte  string // de la clé d'hôte, SHA256:…
	KnownHosts string // ligne known_hosts ; vide sans RELAIS_PUBLIC_URL ni RELAIS_SSH_HOST
	Hote, Port string
	Saut       string // hôte[:port] pour ssh -J, port omis s'il vaut 22
}

// rebondSSH rend la vue du rebond SSH, nil s'il est désactivé.
func rebondSSH(ctx context.Context, d *app.Deps) (*vueRebond, error) {
	if d.Cfg.SSHListen == "" {
		return nil, nil
	}
	pub, err := bastion.CleHote(ctx, d)
	if err != nil {
		return nil, err
	}
	v := &vueRebond{Empreinte: ssh.FingerprintSHA256(pub)}
	if _, port, err := net.SplitHostPort(d.Cfg.SSHListen); err == nil {
		v.Port = port
	}
	if u, err := url.Parse(d.Cfg.URLPublique); err == nil {
		v.Hote = u.Hostname()
	}
	if d.Cfg.SSHHote != "" {
		v.Hote = d.Cfg.SSHHote
	}
	if d.Cfg.SSHPort != "" {
		v.Port = d.Cfg.SSHPort
	}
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
	afficherProfil(w, r, d, code, message, ko, "")
}

// afficherProfil est pageProfil avec, s'il n'est pas vide, le PIN qui
// vient d'être tiré.
func afficherProfil(w http.ResponseWriter, r *http.Request, d *app.Deps, code int, message string, ko bool, pinTire string) {
	u := app.UtilisateurDe(r.Context())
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
	rebond, err := rebondSSH(r.Context(), d)
	if err != nil {
		erreurInterne(w, r, err)
		return
	}
	courante := i18n.LangueDe(r.Context())
	var langues []choixLangue
	for _, l := range i18n.Langues {
		langues = append(langues, choixLangue{Code: l, Nom: i18n.T(l, "profile.language.name"), Choisie: l == courante})
	}
	ui.Afficher(w, r, gabarits, "profil", ui.Page{Code: code, Titre: i18n.TC(r.Context(), "profile.title"), Nav: "profil", Message: message,
		Donnees: vueProfil{Nom: u.Nom, Cles: cles, Langues: langues, Ko: ko, Identifiant: identifiant, PINLe: pinLe.Int64, PINTire: pinTire, Rebond: rebond}})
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
		pageProfil(w, r, d, http.StatusBadRequest, message, true)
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
	pageProfil(w, r, d, http.StatusOK, i18n.TC(ctx, "profile.password.changed"), false)
}

// changerLangue enregistre la langue de l'utilisateur connecté.
func changerLangue(w http.ResponseWriter, r *http.Request, d *app.Deps) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	langue := r.PostFormValue("langue")
	if !slices.Contains(i18n.Langues, langue) {
		pageProfil(w, r, d, http.StatusBadRequest, i18n.TC(ctx, "profile.language.unknown"), true)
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
	http.Redirect(w, r, "/profile", http.StatusSeeOther)
}
