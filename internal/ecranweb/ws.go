package ecranweb

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	delaiEcriture  = 10 * time.Second
	intervallePing = 30 * time.Second
	// dureeInactive : écran fermé sans clavier ni souris pendant ce temps.
	dureeInactive = 30 * time.Minute
	// dureeMax : durée d'un écran, quoi qu'il arrive.
	dureeMax = 8 * time.Hour
	// codeFin : code de fermeture du websocket dont la raison (traduite)
	// est à montrer telle quelle.
	codeFin websocket.StatusCode = 4000
	// tailleMessageMax borne un message du navigateur (RFB client : clavier,
	// souris, demandes d'image).
	tailleMessageMax = 64 << 10
)

// raisons traduit les refus de l'agent en clés i18n.
var raisons = map[string]string{
	"navigateur absent":            "web.end.no_browser",
	"écran virtuel absent":         "web.end.no_browser",
	"cible refusée":                "web.end.refused",
	"écran web occupé":             "web.end.busy",
	"écran web indisponible":       "web.end.unavailable",
	"écran : démarrage impossible": "web.end.unavailable",
	"type de flux non servi":       "web.end.agent_outdated",
}

// servir sert GET /ws/web?device=<id>&url=<adresse>[&w=<px>&h=<px>] : le
// flux RFB de l'écran d'un navigateur du boîtier ouvert sur l'adresse,
// en messages binaires dans les deux sens. La session doit être
// revalidée (auth.ExigerElevation, jeton en sous-protocole) ; le compte
// doit voir le site du boîtier et avoir le droit web.ouvrir ; sans
// web.libre, l'hôte doit être une adresse déclarée du boîtier. Une fin anormale ferme le websocket avec
// le code 4000 et sa raison traduite. Chaque ouverture est écrite au
// journal (journal.web_opened, hôte visé) et publie terminal.ouvert.
func (e *ecrans) servir() http.HandlerFunc {
	return auth.ExigerElevation(e.d, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		id, err := strconv.ParseInt(q.Get("device"), 10, 64)
		cible, ok := agentproto.CibleWeb(q.Get("url"))
		if err != nil || !ok {
			ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "web.error.bad_address"))
			return
		}
		u := app.UtilisateurDe(ctx)
		var site *int64
		var version string
		err = e.d.DB.QueryRowContext(ctx, `SELECT site_id, IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`, id).Scan(&site, &version)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !auth.PeutVoirSite(u, site) {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
			return
		}
		if err != nil {
			log.Printf("ecranweb: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
			return
		}
		if !u.Peut(droits.WebOuvrir) || !u.Peut(droits.WebLibre) && !declaree(ctx, e.d, id, cible) {
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
			return
		}
		if !e.d.Agents.EnLigne(id) {
			ui.Erreur(w, r, http.StatusConflict, i18n.TC(ctx, "web.error.offline"))
			return
		}
		largeur, hauteur := agentproto.TailleWeb(entier(q.Get("w")), entier(q.Get("h")))
		langue := i18n.LangueDe(ctx)

		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{auth.ProtocoleRelais}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(tailleMessageMax)
		if agentproto.AgentSansWeb(version) {
			finir(ws, i18n.T(langue, "web.end.agent_outdated"))
			return
		}
		octx, annuler := context.WithTimeout(ctx, 15*time.Second)
		flux, err := e.d.Agents.OuvrirFlux(octx, id, agentproto.OuvrirFlux{Type: agentproto.TypeWeb, Cible: cible, Cols: largeur, Lignes: hauteur})
		annuler()
		if err != nil {
			finir(ws, i18n.T(langue, cleRefus(err)))
			return
		}
		defer flux.Close()

		ctx, arreter := context.WithTimeout(ctx, dureeMax)
		defer arreter()
		var une sync.Once
		terminer := func(cle string) {
			une.Do(func() {
				if cle != "" {
					finir(ws, i18n.T(langue, cle))
				}
				arreter()
			})
		}
		x := &ecran{utilisateurID: u.ID, boitierID: id, fermer: terminer}
		e.ajouter(x)
		defer e.retirer(x)

		hote := cible
		if p, err := url.Parse(cible); err == nil {
			hote = p.Host
		}
		if err := journal.Ecrire(context.Background(), e.d.DB, &u.ID, u.Nom, &id, "journal.web_opened", hote); err != nil {
			log.Printf("ecranweb: journal : %v", err)
		}
		e.d.Evenements.Publier(evenements.Evenement{Type: evenements.TerminalOuvert, Quand: time.Now(), BoitierID: &id,
			ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"type": "web", "adresse": hote}})

		var dernier atomic.Int64
		dernier.Store(time.Now().UnixNano())

		// Boîtier → navigateur.
		go func() {
			buf := make([]byte, 32<<10)
			for {
				n, err := flux.Read(buf)
				if n > 0 {
					wctx, fin := context.WithTimeout(ctx, delaiEcriture)
					werr := ws.Write(wctx, websocket.MessageBinary, buf[:n])
					fin()
					if werr != nil {
						terminer("")
						return
					}
				}
				if err != nil {
					cle := "web.end.closed"
					if !errors.Is(err, io.EOF) {
						cle = "web.end.lost"
					}
					terminer(cle)
					return
				}
			}
		}()
		// Veille : ping, inactivité, durée maximale.
		go func() {
			t := time.NewTicker(intervallePing)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					if time.Since(time.Unix(0, dernier.Load())) > dureeInactive {
						terminer("web.end.idle")
						return
					}
					pctx, fin := context.WithTimeout(ctx, delaiEcriture)
					err := ws.Ping(pctx)
					fin()
					if err != nil {
						terminer("")
						return
					}
				case <-ctx.Done():
					if errors.Is(ctx.Err(), context.DeadlineExceeded) {
						terminer("web.end.max")
					}
					return
				}
			}
		}()
		// Navigateur → boîtier.
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				terminer("")
				return
			}
			if typ != websocket.MessageBinary {
				continue
			}
			if activite(b) {
				dernier.Store(time.Now().UnixNano())
			}
			if _, err := flux.Write(b); err != nil {
				terminer("web.end.lost")
				return
			}
		}
	})
}

// activite dit si un message RFB du navigateur porte une frappe ou un
// geste de souris (types 4 et 5), et non une simple demande d'image.
func activite(b []byte) bool { return len(b) > 0 && (b[0] == 4 || b[0] == 5) }

// cleRefus rend la clé i18n d'un refus d'ouverture.
func cleRefus(err error) string {
	s := err.Error()
	for raison, cle := range raisons {
		if len(s) >= len(raison) && s[len(s)-len(raison):] == raison {
			return cle
		}
	}
	return "web.end.unavailable"
}

// finir ferme le websocket avec le code 4000 et la raison, coupée à ce
// qu'une trame de fermeture porte (123 octets).
func finir(ws *websocket.Conn, raison string) {
	for len(raison) > 120 {
		_, n := utf8.DecodeLastRuneInString(raison)
		raison = raison[:len(raison)-n]
	}
	ws.Close(codeFin, raison)
}

func entier(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
