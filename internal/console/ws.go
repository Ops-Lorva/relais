package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/connexions"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	intervallePing = 30 * time.Second
	delaiEcriture  = 10 * time.Second
)

// commande is a text message from the browser.
type commande struct {
	T      string `json:"t"` // main | rendre | taille | break
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// terminal serves GET /ws/terminal?device=<id>&port=<port_id>[&cols=n&rows=n]
// for a console, GET /ws/terminal?device=<id>&type=shell[&cols=n&rows=n]
// for the box's shell, without a port, or GET
// /ws/terminal?device=<id>&type=ssh&address=<adresse>[&credential=<id>]
// for a declared SSH address (vault credential, otherwise entered in the
// terminal): cols and rows, optional, serve if the stream is opened by
// this connection. A missing, malformed or extra parameter, or one under
// its old name (boitier, lignes), returns 400. The session must be
// revalidated (auth.ExigerElevation, token as subprotocol); each opening
// publishes terminal.ouvert.
func terminal(s *Salles) http.HandlerFunc {
	return auth.ExigerElevation(s.d, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		id, err := strconv.ParseInt(q.Get("device"), 10, 64)
		typ := q.Get("type")
		portValide := q.Get("port") != "" && !q.Has("address") && !q.Has("credential")
		switch typ {
		case "", "console":
		case "shell":
			portValide = !q.Has("port") && !q.Has("address") && !q.Has("credential")
		case "ssh":
			portValide = !q.Has("port") && q.Get("address") != ""
		default:
			portValide = false
		}
		if err != nil || !portValide || q.Has("boitier") || q.Has("lignes") {
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "console.error.bad_request"))
			return
		}
		u := app.UtilisateurDe(ctx)
		var cible Cible
		var ok bool
		if typ == "ssh" {
			var refus *erreurSSH
			cible, refus, err = chercherSSH(r, s.d, u, id, q.Get("address"), q.Get("credential"))
			if refus != nil {
				ui.Erreur(w, r, refus.code, i18n.TC(ctx, refus.cle))
				return
			}
			ok = true
		} else {
			cible, ok, err = chercherCible(r, s.d, u, id, q.Get("port"))
			if typ == "shell" {
				cible.Type = typ
			}
		}
		if errors.Is(err, errInterdit) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
			return
		}
		if err != nil {
			log.Printf("console: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
			return
		}
		if !ok {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "console.error.not_found"))
			return
		}
		if !s.d.Agents.EnLigne(cible.BoitierID) {
			ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "console.error.offline"))
			return
		}
		cols, lignes := dimension(r, "cols", 80), dimension(r, "rows", 24)
		langue := i18n.LangueDe(ctx)

		// terminal.js offers "relais" and its elevation token as subprotocols;
		// only "relais" is kept.
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{auth.ProtocoleRelais}})
		if err != nil {
			return
		}
		defer ws.CloseNow()

		// A too-old agent ignores the shell request without answering: the reason
		// is given without waiting for the opening timeout. An agent older than
		// 0.7.0 would refuse the address: nothing is attempted.
		if cible.shell() && cible.agentAncien {
			finir(ctx, ws, i18n.T(langue, "console.error.agent_outdated"))
			return
		}
		if cible.ssh != nil {
			if cible.agentAncien {
				finir(ctx, ws, i18n.T(langue, "console.terminal.agent_update"))
				return
			}
			// Host key changed: blocked until an admin accepts it, without opening
			// anything.
			if a, err := connexions.AdresseDeclaree(ctx, s.d, cible.BoitierID, cible.Port); err != nil || a.CleVue != "" {
				finir(ctx, ws, i18n.T(langue, "console.end.ssh_host_key", cible.ssh.adresse.Addr().String()))
				return
			}
			if err := ouvrirApercu(ctx, s.d, cible); err != nil {
				log.Printf("console: %s : identifiant : %v", r.URL.Path, err)
				finir(ctx, ws, i18n.T(langue, "console.error.not_found"))
				return
			}
		}
		c, err := s.Rejoindre(cible, u, langue, cols, lignes)
		if err != nil {
			cle := "console.end.open_failed"
			if cible.shell() {
				cle = "console.end.shell_open_failed"
			}
			finir(ctx, ws, i18n.T(langue, cle, err.Error()))
			return
		}
		defer c.Quitter()
		detail := map[string]string{"port": cible.NomPort}
		switch {
		case cible.shell():
			detail = map[string]string{"type": "shell"}
		case cible.ssh != nil:
			detail = map[string]string{"type": "ssh", "adresse": cible.ssh.adresse.Addr().String()}
		}
		s.d.Evenements.Publier(evenements.Evenement{Type: evenements.TerminalOuvert, Quand: time.Now(), BoitierID: &cible.BoitierID,
			ActeurID: &u.ID, Acteur: u.Nom, Detail: detail})

		go func() {
			defer ws.CloseNow()
			ping := time.NewTicker(intervallePing)
			defer ping.Stop()
			for {
				select {
				case e, ouvert := <-c.Sortie():
					if !ouvert {
						ws.Close(websocket.StatusNormalClosure, "")
						return
					}
					typ := websocket.MessageText
					if e.Binaire {
						typ = websocket.MessageBinary
					}
					if ecrire(ctx, ws, typ, e.Donnees) != nil {
						return
					}
				case <-ping.C:
					pctx, annuler := context.WithTimeout(ctx, delaiEcriture)
					err := ws.Ping(pctx)
					annuler()
					if err != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()

		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageBinary {
				c.Taper(b)
				continue
			}
			var m commande
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			switch m.T {
			case "main":
				c.Main()
			case "rendre":
				c.Rendre()
			case "taille":
				c.Taille(m.Cols, m.Lignes)
			case "break":
				c.Break()
			}
		}
	})
}

// finir sends {"t":"fin"} with its reason and closes the websocket.
func finir(ctx context.Context, ws *websocket.Conn, raison string) {
	fin, _ := json.Marshal(map[string]string{"t": "fin", "raison": raison})
	ecrire(ctx, ws, websocket.MessageText, fin)
	ws.Close(websocket.StatusNormalClosure, "")
}

func ecrire(ctx context.Context, ws *websocket.Conn, typ websocket.MessageType, b []byte) error {
	ctx, annuler := context.WithTimeout(ctx, delaiEcriture)
	defer annuler()
	return ws.Write(ctx, typ, b)
}

// errInterdit: the account sees the box but may not open its console nor
// its shell (console.ouvrir).
var errInterdit = errors.New("console: console.ouvrir required")

// chercherCible reads box id and its port; ok is false if the box does
// not exist, is revoked or is not visible to u; errInterdit if u does not
// have the console.ouvrir right.
func chercherCible(r *http.Request, d *app.Deps, u *app.Utilisateur, id int64, port string) (Cible, bool, error) {
	c := Cible{BoitierID: id, Port: port}
	var site *int64
	var nomPort sql.NullString
	var version string
	err := d.DB.QueryRowContext(r.Context(), `SELECT b.nom, b.site_id, p.nom, IFNULL(b.version_agent, '') FROM boitiers b
		LEFT JOIN ports_console p ON p.boitier_id = b.id AND p.port_id = ?
		WHERE b.id = ? AND b.revoque_le IS NULL`, port, id).Scan(&c.Boitier, &site, &nomPort, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Cible{}, false, nil
	}
	if err != nil {
		return Cible{}, false, err
	}
	if !auth.PeutVoirSite(u, site) {
		return Cible{}, false, nil
	}
	// A box the account sees: the right's refusal reveals nothing.
	if !u.Peut(droits.ConsoleOuvrir) {
		return Cible{}, false, errInterdit
	}
	c.agentAncien = agentproto.AgentTropAncien(version)
	c.NomPort = port
	if nomPort.Valid && nomPort.String != "" {
		c.NomPort = nomPort.String
	}
	return c, true, nil
}

// dimension reads an integer from the request between 1 and 1000,
// otherwise defaut.
func dimension(r *http.Request, nom string, defaut int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(nom))
	if err != nil || n <= 0 || n > 1000 {
		return defaut
	}
	return n
}
