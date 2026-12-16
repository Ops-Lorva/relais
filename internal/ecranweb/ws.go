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
	// dureeInactive: screen closed without keyboard or mouse for this long.
	dureeInactive = 30 * time.Minute
	// dureeMax: duration of a screen, whatever happens.
	dureeMax = 8 * time.Hour
	// codeFin: websocket close code whose (translated) reason is to be shown
	// as is.
	codeFin websocket.StatusCode = 4000
	// tailleMessageMax bounds a message from the browser (RFB client:
	// keyboard, mouse, image requests).
	tailleMessageMax = 64 << 10
)

// raisons translates the agent's refusals into i18n keys.
var raisons = map[string]string{
	"navigateur absent":            "web.end.no_browser",
	"écran virtuel absent":         "web.end.no_browser",
	"cible refusée":                "web.end.refused",
	"écran web occupé":             "web.end.busy",
	"écran web indisponible":       "web.end.unavailable",
	"écran : démarrage impossible": "web.end.unavailable",
	"type de flux non servi":       "web.end.agent_outdated",
}

// servir serves GET /ws/web?device=<id>&url=<adresse>[&w=<px>&h=<px>][&screen=<tab>]:
// the RFB stream of the screen of a browser on the box, or in relais-screen
// (engine.go), opened on the address, as binary messages in both
// directions. The session must be revalidated (auth.ExigerElevation,
// token as subprotocol); the account must see the box's site (404) and
// have the web.ouvrir right (403), the only right of the Web tab: any
// literal address (agentproto.CibleWeb) is then opened, the box's routing
// deciding where it goes. The other refusals (address, box offline, lite
// box without the hub's engine, refusal of the engine) close the websocket
// with code 4000 and their translated reason: a browser cannot read the
// body of a refused handshake. Each refusal is logged (box, host, reason);
// each opening is written to the audit log (journal.web_opened, targeted
// host) and publishes terminal.ouvert.
func (e *ecrans) servir() http.HandlerFunc {
	return auth.ExigerElevation(e.d, func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		q := r.URL.Query()
		u := app.UtilisateurDe(ctx)
		id, err := strconv.ParseInt(q.Get("device"), 10, 64)
		if err != nil {
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
			return
		}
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
		// Logged as typed when it is not an address.
		saisie := q.Get("url")
		cible, ok := agentproto.CibleWeb(saisie)
		if ok {
			saisie = cible
		}
		if !u.Peut(droits.WebOuvrir) {
			refusOuverture(id, saisie, "auth.error.forbidden", u.Nom)
			ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
			return
		}

		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{auth.ProtocoleRelais}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ws.SetReadLimit(tailleMessageMax)
		langue := i18n.LangueDe(ctx)
		refuser := func(hote, cle string) {
			refusOuverture(id, hote, cle, u.Nom)
			finir(ws, i18n.T(langue, cle))
		}
		if !ok {
			refuser(saisie, "web.error.bad_address")
			return
		}
		if !e.d.Agents.EnLigne(id) {
			refuser(cible, "web.error.offline")
			return
		}
		largeur, hauteur := agentproto.TailleWeb(entier(q.Get("w")), entier(q.Get("h")))
		lite := e.d.Agents.Lite(id)
		op := e.opener(ctx, id, lite, version)
		if op == nil {
			refuser(cible, "web.error.lite")
			return
		}
		flux, engine, err := e.ouvrirEcran(ctx, op, id, lite, version, cible, largeur, hauteur)
		if err != nil {
			cle := cleRefus(err)
			var se screenError
			if errors.As(err, &se) {
				cle = se.key
			}
			refuser(cible, cle)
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
		var dernier atomic.Int64
		dernier.Store(time.Now().UnixNano())
		x := &ecran{utilisateurID: u.ID, boitierID: id, fermer: terminer, utilisateur: u.Nom, site: site,
			toucher: func() { dernier.Store(time.Now().UnixNano()) }, fin: make(chan struct{})}
		if tabID.MatchString(q.Get("screen")) {
			x.onglet = q.Get("screen")
		}
		if hs, ok := flux.(*hubStream); ok && hs.nav != nil {
			x.nav = hs.nav
			// Nothing to offer: the browser's box at once.
			x.nav.whenAuth(func(origin string) {
				if !e.offre(context.Background(), u, site, origin) {
					x.nav.release(origin)
				}
			})
		}
		e.ajouter(x)
		defer e.retirer(x)
		defer close(x.fin)
		// A move between the reading of the site and the registration
		// would not have closed it.
		var maintenant *int64
		if err := e.d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ?`, id).Scan(&maintenant); err != nil ||
			(maintenant == nil) != (site == nil) || maintenant != nil && *maintenant != *site {
			terminer("web.end.moved")
			return
		}

		hote := cible
		if p, err := url.Parse(cible); err == nil {
			hote = p.Host
		}
		if err := journal.Ecrire(context.Background(), e.d.DB, &u.ID, u.Nom, &id, "journal.web_opened", hote); err != nil {
			log.Printf("ecranweb: journal : %v", err)
		}
		e.d.Evenements.Publier(evenements.Evenement{Type: evenements.TerminalOuvert, Quand: time.Now(), BoitierID: &id,
			ActeurID: &u.ID, Acteur: u.Nom, Detail: map[string]string{"type": "web", "adresse": hote, "engine": engine}})

		// Box → browser.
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
		// Watch: ping, inactivity, maximum duration.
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
		// The hub's engine: the screen does not depend on the box's
		// connection, which carries every request of the page.
		if engine == engineHub {
			go func() {
				t := time.NewTicker(onlineEvery)
				defer t.Stop()
				for {
					select {
					case <-t.C:
						if !e.d.Agents.EnLigne(id) {
							terminer("web.end.lost")
							return
						}
					case <-ctx.Done():
						return
					}
				}
			}()
		}
		// Browser → box.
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

// ouvrirEcran opens the screen with op and returns the engine that serves
// it. When relais-screen does not answer, a full box falls back to its own
// screen.
func (e *ecrans) ouvrirEcran(ctx context.Context, op screenOpener, id int64, lite bool, version, cible string, largeur, hauteur int) (io.ReadWriteCloser, string, error) {
	if op.engine() == engineHub {
		flux, err := op.open(ctx, id, cible, largeur, hauteur)
		if !errors.Is(err, errScreenDown) || lite {
			return flux, engineHub, err
		}
		log.Printf("ecranweb: %v: screen of box %d rendered by the box", err, id)
		op = boxScreen{e.d}
	}
	if agentproto.AgentSansWeb(version) {
		return nil, engineBox, screenError{"web.end.agent_outdated"}
	}
	octx, annuler := context.WithTimeout(ctx, 15*time.Second)
	defer annuler()
	flux, err := op.open(octx, id, cible, largeur, hauteur)
	return flux, engineBox, err
}

// activite says whether an RFB message from the browser carries a
// keystroke or a mouse gesture (types 4 and 5), and not a mere image
// request.
func activite(b []byte) bool { return len(b) > 0 && (b[0] == 4 || b[0] == 5) }

// refusOuverture logs the refusal of a screen of box id on hote (as
// typed when it is not an address) to user, with its reason (i18n key).
func refusOuverture(id int64, hote, cle, user string) {
	if len(hote) > 256 {
		hote = hote[:256]
	}
	log.Printf("ecranweb: box %d, %q: opening refused: %s (%s)", id, hote, cle, user)
}

// cleRefus returns the i18n key of an opening refusal: the agent's
// reason when it names one, otherwise a failed opening.
func cleRefus(err error) string {
	s := err.Error()
	for raison, cle := range raisons {
		if len(s) >= len(raison) && s[len(s)-len(raison):] == raison {
			return cle
		}
	}
	return "web.end.failed"
}

// finir closes the websocket with code 4000 and the reason, cut to what a
// close frame carries (123 bytes).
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
