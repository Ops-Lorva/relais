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

// commande est un message texte du navigateur.
type commande struct {
	T      string `json:"t"` // main | rendre | taille | break
	Cols   int    `json:"cols"`
	Lignes int    `json:"lignes"`
}

// terminal sert GET /ws/terminal?device=<id>&port=<port_id>[&cols=n&rows=n]
// pour une console, GET /ws/terminal?device=<id>&type=shell[&cols=n&rows=n]
// pour le shell du boîtier, sans port, ou GET
// /ws/terminal?device=<id>&type=ssh&address=<adresse>[&credential=<id>]
// pour une adresse SSH déclarée (identifiant du coffre, sinon saisie dans
// le terminal) : cols et rows, facultatifs, servent si le flux est ouvert
// par cette connexion. Un paramètre manquant, mal formé, en trop ou sous
// son ancien nom (boitier, lignes) rend 400. La session doit être revalidée
// (auth.ExigerElevation, jeton en sous-protocole) ; chaque ouverture
// publie terminal.ouvert.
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

		// terminal.js offre « relais » et son jeton d'élévation en
		// sous-protocoles ; seul « relais » est retenu.
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{auth.ProtocoleRelais}})
		if err != nil {
			return
		}
		defer ws.CloseNow()

		// Un agent trop ancien ignore la demande de shell sans répondre :
		// le motif est donné sans attendre le délai d'ouverture. Un agent
		// antérieur à la 0.7.0 refuserait l'adresse : rien n'est tenté.
		if cible.shell() && cible.agentAncien {
			finir(ctx, ws, i18n.T(langue, "console.error.agent_outdated"))
			return
		}
		if cible.ssh != nil {
			if cible.agentAncien {
				finir(ctx, ws, i18n.T(langue, "console.terminal.agent_update"))
				return
			}
			// Clé d'hôte changée : bloqué jusqu'à l'acceptation par un admin,
			// sans rien ouvrir.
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

// finir envoie {"t":"fin"} avec sa raison et ferme le websocket.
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

// chercherCible lit le boîtier id et son port ; ok est faux si le boîtier
// n'existe pas, est révoqué, n'est pas visible par u, ou si u n'a pas le
// droit console.ouvrir.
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
	if !auth.PeutVoirSite(u, site) || !u.Peut(droits.ConsoleOuvrir) {
		return Cible{}, false, nil
	}
	c.agentAncien = agentproto.AgentTropAncien(version)
	c.NomPort = port
	if nomPort.Valid && nomPort.String != "" {
		c.NomPort = nomPort.String
	}
	return c, true, nil
}

// dimension lit un entier de la requête entre 1 et 1000, sinon défaut.
func dimension(r *http.Request, nom string, defaut int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(nom))
	if err != nil || n <= 0 || n > 1000 {
		return defaut
	}
	return n
}
