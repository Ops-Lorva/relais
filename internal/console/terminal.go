package console

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/executions"
	"github.com/Ops-Lorva/relais/internal/fiche"
	"github.com/Ops-Lorva/relais/internal/formulaire"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/ui"
)

// cShell is the value of parameter c that opens the box's shell.
const cShell = "shell"

// choix is a connection of the terminal's selector: a console, a declared
// address (ssh, telnet) or the box's shell.
type choix struct {
	connexions.Connexion
	// C is the value of parameter c: "console1", "ssh:192.0.2.10", "shell".
	C string
}

// Console says whether the connection is a serial console.
func (c choix) Console() bool { return c.Type == "console" }

// Shell says whether the connection is the box's shell.
func (c choix) Shell() bool { return c.Type == cShell }

// SSH says whether the connection is a declared SSH address.
func (c choix) SSH() bool { return c.Type == "ssh" }

// Port returns the port identifier of a console ("console1").
func (c choix) Port() string { return strings.TrimPrefix(c.Valeur, "console:") }

// segment is a button of the segmented selector.
type segment struct {
	URL, Libelle, Icone string
	On                  bool
}

// vueTerminal is the data of the terminal template.
type vueTerminal struct {
	Tete     fiche.TeteBoitier
	Segments []segment
	Choisie  choix
	// Terminal: the page carries the xterm of the chosen connection;
	// otherwise HorsLigne, or Badge (translated) says why, Attention in red.
	Terminal  bool
	HorsLigne bool
	Badge     string
	Attention bool
	// Muet: plugged-in console that does not answer (its probe).
	Muet bool
	// Clavier: state of the bar expected at connection, rendered as is so
	// that terminal.js has nothing to move: ClavierMoi (alone, control is
	// ours), ClavierAutre (someone is in the room), empty (SSH address,
	// nothing before "Se connecter"). EtatClavier: its text.
	Clavier     string
	EtatClavier string
	// Renommer: the user can rename the chosen connection.
	Renommer bool
	// SSH address: the vault credentials the user can carry there (names
	// only, never a value), the one proposed, and the changed host key that
	// blocks the connection.
	Identifiants      []formulaire.Option
	IdentifiantDefaut string
	CleChangee        *cleChangee
	// Maintenance actions (I5): bar, panel on the right and result line above
	// the terminal, rendered by executions.
	executions.Actions
}

// States of the terminal's bar (vueTerminal.Clavier).
const (
	ClavierMoi   = "moi"
	ClavierAutre = "autre"
)

// cleChangee describes a changed host key: fingerprints of the retained
// key and of the one presented; Admin: the user can accept the new one.
type cleChangee struct {
	Retenue, Vue string
	Admin        bool
}

// adresseTerminal returns /devices/{id}/terminal?c=… with the given
// parameters, encoded.
func adresseTerminal(id int64, c string, autres ...string) string {
	q := url.Values{}
	if c != "" {
		q.Set("c", c)
	}
	for i := 0; i+1 < len(autres); i += 2 {
		if autres[i+1] != "" {
			q.Set(autres[i], autres[i+1])
		}
	}
	s := "/devices/" + strconv.FormatInt(id, 10) + "/terminal"
	if e := q.Encode(); e != "" {
		s += "?" + e
	}
	return s
}

// choixDe returns the box's connections the account may open, consoles
// then declared addresses, then the shell: the consoles and the shell
// with console.ouvrir, the SSH and telnet addresses with ssh.declare.
func choixDe(r *http.Request, d *app.Deps, id int64) ([]choix, error) {
	l, err := connexions.Liste(r.Context(), d, id)
	if err != nil {
		return nil, err
	}
	u := app.UtilisateurDe(r.Context())
	console, ssh := u.Peut(droits.ConsoleOuvrir), u.Peut(droits.SSHDeclare)
	cs := make([]choix, 0, len(l)+1)
	for _, c := range l {
		x := choix{Connexion: c, C: c.Valeur}
		if c.Type == "console" {
			x.C = strings.TrimPrefix(c.Valeur, "console:")
		}
		if x.Console() && console || !x.Console() && ssh {
			cs = append(cs, x)
		}
	}
	if !console {
		return cs, nil
	}
	shell := connexions.Connexion{Valeur: cShell, Type: cShell, Nom: i18n.TC(r.Context(), "console.terminal.shell"), Etat: "on"}
	return append(cs, choix{Connexion: shell, C: cShell}), nil
}

// choisir returns the connection requested by c if it belongs to the box,
// otherwise the default connection: first console that answers, otherwise
// first declared address, otherwise the first connection (the shell at
// worst); none when cs is empty.
func choisir(cs []choix, c string) choix {
	if len(cs) == 0 {
		return choix{}
	}
	for _, x := range cs {
		if x.C == c {
			return x
		}
	}
	for _, x := range cs {
		if x.Console() && x.Etat == "on" {
			return x
		}
	}
	for _, x := range cs {
		if !x.Console() && !x.Shell() {
			return x
		}
	}
	return cs[0]
}

// pageTerminal serves GET /devices/{id}/terminal?c=: the sheet's Terminal
// tab, one connection at a time chosen in the selector. The stream is
// opened by terminal.js on /ws/terminal (elevation requested there). An
// absent, revoked or invisible box returns 404.
func pageTerminal(d *app.Deps, s *Salles) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, ok := lireTerminal(w, r, d, s)
		if !ok {
			return
		}
		afficherTerminal(w, r, v, 0, "")
	}
}

// lireTerminal reads the box's header and the chosen connection; 404 or
// 500 already written if ok is false.
func lireTerminal(w http.ResponseWriter, r *http.Request, d *app.Deps, s *Salles) (vueTerminal, bool) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	var v vueTerminal
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "console.error.not_found"))
		return v, false
	}
	t, err := fiche.Boitier(ctx, d, u, id)
	if errors.Is(err, fiche.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "console.error.not_found"))
		return v, false
	}
	if err != nil {
		log.Printf("console: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return v, false
	}
	// The Terminal tab is console.ouvrir's or ssh.declare's: without
	// either, 403.
	if !t.Terminal {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return v, false
	}
	t.Onglet = "terminal"
	cs, err := choixDe(r, d, id)
	if err != nil {
		log.Printf("console: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return v, false
	}
	v = vueTerminal{Tete: t, Choisie: choisir(cs, r.URL.Query().Get("c"))}
	for _, x := range cs {
		icone := "i-term"
		if x.Console() {
			icone = "c-on"
			if x.Etat == "none" {
				icone = "c-none"
			}
		}
		v.Segments = append(v.Segments, segment{URL: adresseTerminal(id, x.C), Libelle: x.Nom, Icone: icone, On: x.C == v.Choisie.C})
	}
	x := v.Choisie
	v.Renommer = t.PeutAgir && !x.Shell() && x.C != ""
	// A lite box runs no script: no maintenance actions on its terminal.
	lite := t.Lite || d.Agents.Lite(id)
	if v.Actions, err = actionsDuTerminal(r, d, id, x.C, lite); err != nil {
		log.Printf("console: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return v, false
	}
	switch {
	case !t.EnLigne:
		v.HorsLigne = true
	case x.C == "":
		// Nothing the account may open: ssh.declare alone, no address yet.
	case x.Console() && x.Etat == "none":
		v.Badge, v.Attention = i18n.TC(ctx, "console.terminal.no_adapter", x.Numero), true
	case x.Shell() && agentproto.AgentTropAncien(t.Version):
		v.Badge, v.Attention = i18n.TC(ctx, "console.error.agent_outdated"), true
	case !x.Console() && !x.Shell() && agentproto.AgentSansConnexions(t.Version):
		v.Badge = i18n.TC(ctx, "console.terminal.agent_update")
	case !x.Console() && !x.Shell() && !x.SSH():
		v.Badge = i18n.TC(ctx, "console.terminal.telnet")
	case x.SSH() && (!t.PeutAgir || !u.Peut(droits.SSHDeclare)):
		v.Badge = i18n.TC(ctx, "console.ssh.forbidden")
	case x.SSH():
		a, err := connexions.AdresseDeclaree(ctx, d, id, x.Valeur)
		if err != nil {
			log.Printf("console: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
			return v, false
		}
		if a.CleVue != "" {
			v.Badge, v.Attention = i18n.TC(ctx, "console.ssh.host_key_changed"), true
			v.CleChangee = &cleChangee{Retenue: connexions.Empreinte(a.CleHote), Vue: connexions.Empreinte(a.CleVue), Admin: u.Peut(droits.AdressesGerer)}
			break
		}
		v.Terminal = true
		var defaut int64
		v.Identifiants, defaut = identifiants.Choisir(ctx, d, u, id, "")
		if defaut != 0 {
			v.IdentifiantDefaut = strconv.FormatInt(defaut, 10)
		}
	default:
		v.Terminal = true
		v.Muet = x.Console() && x.Etat == "idle"
		v.Clavier = ClavierMoi
		if x.Console() && !s.MainLibre(id, x.Port(), u) {
			v.Clavier = ClavierAutre
		}
		if x.Console() && v.Clavier == ClavierMoi {
			v.EtatClavier = i18n.TC(ctx, "console.state.mine")
		}
	}
	return v, true
}

// actionsDuTerminal returns the maintenance actions of the tab
// (executions.ActionsDuTerminal); none for a lite box.
func actionsDuTerminal(r *http.Request, d *app.Deps, id int64, c string, lite bool) (executions.Actions, error) {
	if lite {
		return executions.Actions{}, nil
	}
	return executions.ActionsDuTerminal(r, d, id, c)
}

// afficherTerminal renders the Terminal tab.
func afficherTerminal(w http.ResponseWriter, r *http.Request, v vueTerminal, code int, message string) {
	ui.Afficher(w, r, gabarits, "terminal", ui.Page{Titre: v.Tete.Nom + " · " + v.Choisie.Nom, Nav: "boitiers", Donnees: v, Code: code, Message: message})
}

// brancher gives executions the page that shows the Terminal tab again
// after a refused launch, with its panel and its errors.
func brancher(d *app.Deps, s *Salles) {
	executions.BrancherTerminal(d, func(w http.ResponseWriter, r *http.Request, a executions.Actions, code int, message string) {
		v, ok := lireTerminal(w, r, d, s)
		if !ok {
			return
		}
		v.Actions = a
		afficherTerminal(w, r, v, code, message)
	})
}
