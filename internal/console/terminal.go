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

// cShell est la valeur du paramètre c qui ouvre le shell du boîtier.
const cShell = "shell"

// choix est une connexion du sélecteur du terminal : une console, une
// adresse déclarée (ssh, telnet) ou le shell du boîtier.
type choix struct {
	connexions.Connexion
	// C est la valeur du paramètre c : « console1 », « ssh:192.0.2.10 »,
	// « shell ».
	C string
}

// Console dit si la connexion est une console série.
func (c choix) Console() bool { return c.Type == "console" }

// Shell dit si la connexion est le shell du boîtier.
func (c choix) Shell() bool { return c.Type == cShell }

// SSH dit si la connexion est une adresse SSH déclarée.
func (c choix) SSH() bool { return c.Type == "ssh" }

// Port rend l'identifiant du port d'une console (« console1 »).
func (c choix) Port() string { return strings.TrimPrefix(c.Valeur, "console:") }

// segment est un bouton du sélecteur segmenté.
type segment struct {
	URL, Libelle, Icone string
	On                  bool
}

// vueTerminal est la donnée du gabarit terminal.
type vueTerminal struct {
	Tete     fiche.TeteBoitier
	Segments []segment
	Choisie  choix
	// Terminal : la page porte le xterm de la connexion choisie ; sinon
	// HorsLigne, ou Badge (traduit) dit pourquoi, Attention en rouge.
	Terminal  bool
	HorsLigne bool
	Badge     string
	Attention bool
	// Muet : console branchée qui ne répond pas (sa sonde).
	Muet bool
	// Clavier : état de la barre attendu à la connexion, rendu tel quel
	// pour que terminal.js n'ait rien à déplacer : ClavierMoi (seul, la
	// main est à soi), ClavierAutre (quelqu'un est dans la salle), vide
	// (adresse SSH, rien avant « Se connecter »). EtatClavier : son texte.
	Clavier     string
	EtatClavier string
	// Renommer : l'utilisateur peut renommer la connexion choisie.
	Renommer bool
	// Adresse SSH : identifiants du coffre que l'utilisateur peut y porter
	// (noms seulement, jamais une valeur), celui proposé, et la clé d'hôte
	// changée qui bloque la connexion.
	Identifiants      []formulaire.Option
	IdentifiantDefaut string
	CleChangee        *cleChangee
	// Actions de maintenance (I5) : barre, panneau à droite et ligne de
	// résultat au-dessus du terminal, rendus par executions.
	executions.Actions
}

// États de la barre du terminal (vueTerminal.Clavier).
const (
	ClavierMoi   = "moi"
	ClavierAutre = "autre"
)

// cleChangee décrit une clé d'hôte changée : empreintes de la clé retenue
// et de celle présentée ; Admin : l'utilisateur peut accepter la nouvelle.
type cleChangee struct {
	Retenue, Vue string
	Admin        bool
}

// adresseTerminal rend /devices/{id}/terminal?c=… avec les paramètres
// donnés, encodés.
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

// choixDe rend les connexions du boîtier, consoles puis adresses
// déclarées, puis le shell.
func choixDe(r *http.Request, d *app.Deps, id int64) ([]choix, error) {
	l, err := connexions.Liste(r.Context(), d, id)
	if err != nil {
		return nil, err
	}
	cs := make([]choix, 0, len(l)+1)
	for _, c := range l {
		x := choix{Connexion: c, C: c.Valeur}
		if c.Type == "console" {
			x.C = strings.TrimPrefix(c.Valeur, "console:")
		}
		cs = append(cs, x)
	}
	shell := connexions.Connexion{Valeur: cShell, Type: cShell, Nom: i18n.TC(r.Context(), "console.terminal.shell"), Etat: "on"}
	return append(cs, choix{Connexion: shell, C: cShell}), nil
}

// choisir rend la connexion demandée par c si elle est au boîtier, sinon
// la connexion par défaut : première console qui répond, sinon première
// adresse déclarée, sinon la première connexion (le shell au pire).
func choisir(cs []choix, c string) choix {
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

// pageTerminal sert GET /devices/{id}/terminal?c= : l'onglet Terminal de
// la fiche, une connexion à la fois choisie dans le sélecteur. Le flux
// s'ouvre par terminal.js sur /ws/terminal (élévation demandée là). Un
// boîtier absent, révoqué ou invisible rend 404.
func pageTerminal(d *app.Deps, s *Salles) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, ok := lireTerminal(w, r, d, s)
		if !ok {
			return
		}
		afficherTerminal(w, r, v, 0, "")
	}
}

// lireTerminal lit la tête du boîtier et la connexion choisie ; 404 ou
// 500 déjà écrits si ok est faux.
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
	v.Renommer = t.PeutAgir && !x.Shell()
	if v.Actions, err = executions.ActionsDuTerminal(r, d, id, x.C); err != nil {
		log.Printf("console: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return v, false
	}
	switch {
	case !t.EnLigne:
		v.HorsLigne = true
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

// afficherTerminal rend l'onglet Terminal.
func afficherTerminal(w http.ResponseWriter, r *http.Request, v vueTerminal, code int, message string) {
	ui.Afficher(w, r, gabarits, "terminal", ui.Page{Titre: v.Tete.Nom + " · " + v.Choisie.Nom, Nav: "boitiers", Donnees: v, Code: code, Message: message})
}

// brancher donne à executions la page qui remontre l'onglet Terminal
// après un lancement refusé, avec son panneau et ses erreurs.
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
