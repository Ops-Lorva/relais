package ecranweb

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
	"github.com/Ops-Lorva/relais/internal/auth"
	"github.com/Ops-Lorva/relais/internal/droits"
	"github.com/Ops-Lorva/relais/internal/evenements"
	"github.com/Ops-Lorva/relais/internal/i18n"
	"github.com/Ops-Lorva/relais/internal/identifiants"
	"github.com/Ops-Lorva/relais/internal/journal"
	"github.com/Ops-Lorva/relais/internal/screenproto"
	"github.com/Ops-Lorva/relais/internal/ui"
)

const (
	// navMessageMax bounds a message of the navigation channel.
	navMessageMax = 4 << 10
	// navBurst messages at most per navWindow; the others are dropped.
	navBurst  = 30
	navWindow = 10 * time.Second
	// fillTimeout bounds the typing of a credential.
	fillTimeout = 15 * time.Second
	// masked replaces a typed password in an address.
	masked = "••••"
	// fillLimit: the screen already masks maxMasks passwords; nothing
	// typed.
	fillLimit = "limit"
)

// tabID is the id a tab gives its screen (?screen=), which its navigation
// channel and its fills name.
var tabID = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// navigation is the control channel of a screen of relais-screen
// (screenproto.FeatureControl): the state of the page in front, the
// commands, the fills. Only the hub talks to it.
type navigation struct {
	conn net.Conn
	r    *bufio.Reader

	wmu sync.Mutex
	// fmu: one fill at a time, its result on fills.
	fmu   sync.Mutex
	fills chan string

	mu sync.Mutex
	// state: shown to the tab, its address masked and cut (displayURL);
	// raw, rawCut: the address as relais-screen gave it, for the hub only.
	state  screenproto.State
	raw    string
	rawCut bool
	have   bool
	// long: relais-screen gives the addresses up to MaxLongURL;
	// releases: it takes OpRelease; onAuth: called with the origin of each
	// new HTTP authentication the page asks for.
	long     bool
	releases bool
	onAuth   func(origin string)
	subs     map[chan struct{}]struct{}
	// masks: the passwords typed in this screen, never shown in an
	// address; forgotten with the screen.
	masks []string

	done chan struct{}
	once sync.Once
}

// openNavigation opens the control channel of the session of token.
func openNavigation(ctx context.Context, socket, token string) (*navigation, error) {
	var dl net.Dialer
	dctx, cancel := context.WithTimeout(ctx, screenDial)
	c, err := dl.DialContext(dctx, "unix", socket)
	cancel()
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(screenDial))
	r := bufio.NewReader(c)
	// Long addresses, so that a password is masked before the cut. An
	// older relais-screen ignores the asking and gives MaxURL at most.
	err = screenproto.WriteRequest(c, screenproto.Request{Control: token, LongURL: true})
	var features []string
	if err == nil {
		features, err = screenproto.ReadReady(r)
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	n := &navigation{conn: c, r: r, fills: make(chan string, 1), subs: map[chan struct{}]struct{}{}, done: make(chan struct{}),
		long: slices.Contains(features, screenproto.FeatureLongURL), releases: slices.Contains(features, screenproto.FeatureAuthRelease)}
	go n.run()
	return n, nil
}

// run reads relais-screen's events until the channel ends.
func (n *navigation) run() {
	defer n.close()
	for {
		ev, err := screenproto.ReadEvent(n.r)
		if err != nil {
			return
		}
		if ev.Fill != "" {
			select {
			case n.fills <- ev.Fill:
			default:
			}
			continue
		}
		n.update(*ev.State)
	}
}

// update takes a state of relais-screen: its address kept for the hub,
// masked and cut for the tab.
func (n *navigation) update(s screenproto.State) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.raw, n.rawCut = s.URL, s.Cut
	s.URL, s.Cut = displayURL(n.raw, n.rawCut, n.long, n.masks), false
	if s.Auth != "" && s.Auth != n.state.Auth && n.onAuth != nil {
		go n.onAuth(s.Auth)
	}
	n.state, n.have = s, true
	n.notify()
}

// whenAuth calls f with the origin of each new HTTP authentication the
// page asks for.
func (n *navigation) whenAuth(f func(origin string)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.onAuth = f
}

// release gives the HTTP authentication of origin the page waits on to
// the browser's own sign-in box; nothing for an older relais-screen, whose
// box comes after its wait.
func (n *navigation) release(origin string) error {
	if !n.releases || origin == "" {
		return nil
	}
	return n.send(screenproto.Command{Op: screenproto.OpRelease, Origin: origin})
}

// notify signals the subscribers; n.mu held.
func (n *navigation) notify() {
	for ch := range n.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// origin is the origin of the page in front, from its real address: the
// masked one may hide its host.
func (n *navigation) origin() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return screenproto.Origin(n.raw)
}

// host is the host:port of the page in front, from its real address.
func (n *navigation) host() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return hostOf(n.raw)
}

// canMask tells whether password can be typed: already masked, or room
// for it.
func (n *navigation) canMask(password string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Contains(n.masks, password) || len(n.masks) < maxMasks
}

// current returns the state of the page in front; false before the
// first.
func (n *navigation) current() (screenproto.State, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.state, n.have
}

// subscribe returns a channel signalled at each new state, and its end.
func (n *navigation) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	n.subs[ch] = struct{}{}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		delete(n.subs, ch)
		n.mu.Unlock()
	}
}

func (n *navigation) send(c screenproto.Command) error {
	n.wmu.Lock()
	defer n.wmu.Unlock()
	n.conn.SetWriteDeadline(time.Now().Add(delaiEcriture))
	return screenproto.WriteCommand(n.conn, c)
}

// fill types user and password into the page in front (op
// screenproto.OpFill), or answers its HTTP authentication with them
// (OpAuth), if its origin, or the authentication's, is still origin;
// relais-screen's answer (screenproto.Fill*), or fillLimit without typing
// when the screen masks maxMasks other passwords already: none is ever
// forgotten while the screen lives.
func (n *navigation) fill(ctx context.Context, op, origin, user, password string) (string, error) {
	n.fmu.Lock()
	defer n.fmu.Unlock()
	n.mu.Lock()
	if !slices.Contains(n.masks, password) {
		if len(n.masks) >= maxMasks {
			n.mu.Unlock()
			return fillLimit, nil
		}
		n.masks = append(n.masks, password)
		if n.have {
			n.state.URL = displayURL(n.raw, n.rawCut, n.long, n.masks)
			n.notify()
		}
	}
	n.mu.Unlock()
	select {
	case <-n.fills:
	default:
	}
	if err := n.send(screenproto.Command{Op: op, Origin: origin, User: user, Password: password}); err != nil {
		return "", err
	}
	select {
	case r := <-n.fills:
		return r, nil
	case <-n.done:
		return "", net.ErrClosed
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (n *navigation) close() {
	n.once.Do(func() {
		n.conn.Close()
		close(n.done)
		n.mu.Lock()
		n.masks = nil
		n.mu.Unlock()
	})
}

// trouver returns the screen of box opened by user from tab, when it has
// a navigation channel; nil otherwise.
func (e *ecrans) trouver(user, box int64, tab string) *ecran {
	if !tabID.MatchString(tab) {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for x := range e.ouverts {
		if x.utilisateurID == user && x.boitierID == box && x.onglet == tab && x.nav != nil {
			return x
		}
	}
	return nil
}

// navOut is a message of the navigation channel to the tab.
type navOut struct {
	State   *screenproto.State `json:"state,omitempty"`
	Refused bool               `json:"refused,omitempty"`
}

// navIn is a message of the tab.
type navIn struct {
	Op  string `json:"op"`
	URL string `json:"url"`
}

// servirNav serves GET /ws/web/nav?device=<id>&screen=<tab>: the
// navigation channel of the screen this account opened on the box from
// this tab, as JSON text messages. Out: the state of the page in front
// (address, history, loading, unverified certificate), refused. In: back,
// forward, reload, stop, navigate (an address under the opening's rules).
// 403 without web.ouvrir; 404 for a screen without a channel (rendered by
// the box, older relais-screen). It ends with the screen.
func (e *ecrans) servirNav(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	// The right first: it says nothing of the box.
	if !u.Peut(droits.WebOuvrir) {
		ui.Erreur(w, r, http.StatusForbidden, i18n.TC(ctx, "auth.error.forbidden"))
		return
	}
	id, err := strconv.ParseInt(r.URL.Query().Get("device"), 10, 64)
	var x *ecran
	if err == nil {
		x = e.trouver(u.ID, id, r.URL.Query().Get("screen"))
	}
	if x == nil {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(navMessageMax)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	write := func(m navOut) error {
		b, _ := json.Marshal(m)
		wctx, fin := context.WithTimeout(ctx, delaiEcriture)
		defer fin()
		return ws.Write(wctx, websocket.MessageText, b)
	}
	ch, unsubscribe := x.nav.subscribe()
	defer unsubscribe()
	go func() {
		defer cancel()
		var last screenproto.State
		sent := false
		for {
			if s, ok := x.nav.current(); ok && (!sent || s != last) {
				if write(navOut{State: &s}) != nil {
					return
				}
				last, sent = s, true
			}
			select {
			case <-ch:
			case <-x.fin:
				ws.Close(websocket.StatusNormalClosure, "")
				return
			case <-x.nav.done:
				ws.Close(websocket.StatusNormalClosure, "")
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	var recent []time.Time
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			return
		}
		now := time.Now()
		recent = slices.DeleteFunc(recent, func(t time.Time) bool { return now.Sub(t) > navWindow })
		if typ != websocket.MessageText || len(recent) >= navBurst {
			continue
		}
		recent = append(recent, now)
		var m navIn
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		x.toucher()
		switch m.Op {
		case screenproto.OpBack, screenproto.OpForward, screenproto.OpReload, screenproto.OpStop:
			if x.nav.send(screenproto.Command{Op: m.Op}) != nil {
				return
			}
		case screenproto.OpRelease:
			// "Type it myself": the authentication the page asks for.
			if s, ok := x.nav.current(); ok && x.nav.release(s.Auth) != nil {
				return
			}
		case screenproto.OpNavigate:
			out, err := e.naviguer(ctx, u, x, m.URL)
			if err != nil {
				return
			}
			if out != (navOut{}) && write(out) != nil {
				return
			}
		}
	}
}

// naviguer applies a typed address to screen x under the opening's rule
// (agentproto.CibleWeb): refused, or sent to the page. A host other than
// the page's is journaled.
func (e *ecrans) naviguer(ctx context.Context, u *app.Utilisateur, x *ecran, address string) (navOut, error) {
	c, ok := agentproto.CibleWeb(address)
	if !ok {
		return navOut{Refused: true}, nil
	}
	p, _ := url.Parse(c)
	if x.nav.host() != p.Host {
		if err := journal.Ecrire(context.Background(), e.d.DB, &u.ID, u.Nom, &x.boitierID, "journal.web_navigated", p.Host); err != nil {
			log.Printf("ecranweb: journal : %v", err)
		}
	}
	return navOut{}, x.nav.send(screenproto.Command{Op: screenproto.OpNavigate, URL: c})
}

func hostOf(address string) string {
	if u, err := url.Parse(address); err == nil {
		return u.Host
	}
	return ""
}

// boitierVu answers 404, before any right or elevation, for a box that
// does not exist or whose site the account does not see.
func (e *ecrans) boitierVu(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		var site *int64
		if err == nil {
			err = e.d.DB.QueryRowContext(ctx, `SELECT site_id FROM boitiers WHERE id = ? AND revoque_le IS NULL`, id).Scan(&site)
		}
		switch {
		case err == nil && auth.PeutVoirSite(app.UtilisateurDe(ctx), site):
			h(w, r)
		case err == nil || errors.Is(err, sql.ErrNoRows) || errors.Is(err, strconv.ErrSyntax) || errors.Is(err, strconv.ErrRange):
			ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
		default:
			log.Printf("ecranweb: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		}
	}
}

// remplir serves POST /devices/{id}/web/fill (op screenproto.OpFill) and
// /devices/{id}/web/auth (OpAuth) (screen, credential, origin), for whoever
// may reveal the credentials (identifiants.voir, under elevation, like a
// reveal) and open the Web tab: it types a credential of the box's site
// into the page of the screen this account opened from this tab, if that
// page is still of origin, the host the tab confirmed; or answers with it
// the HTTP authentication the page asks for, if its origin is origin
// (State.Auth). The hub sends the values from the vault to relais-screen
// and into the page only: never to the tab, nor to the journal, whose line
// (who, which credential, which site, which origin, on which box) is
// written before. The page itself may still show the password (a "show
// password" toggle, an echo), and the screen then shows it: the masking of
// the addresses the screen reports (maskIn) is defence in depth, not a
// guarantee. Answers {"fill": screenproto.Fill*}; 409 {"fill":"closed"} for
// a screen gone or of another site, {"fill":"origin"} for a page of
// another origin.
func (e *ecrans) remplir(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { e.saisir(w, r, op) }
}

func (e *ecrans) saisir(w http.ResponseWriter, r *http.Request, op string) {
	ctx := r.Context()
	u := app.UtilisateurDe(ctx)
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	credential, err := strconv.ParseInt(r.PostFormValue("credential"), 10, 64)
	if err != nil {
		ui.Erreur(w, r, http.StatusBadRequest, i18n.TC(ctx, "web.error.not_found"))
		return
	}
	origin := r.PostFormValue("origin")
	x := e.trouver(u.ID, id, r.PostFormValue("screen"))
	var site *int64
	var siteName string
	if x != nil {
		err := e.d.DB.QueryRowContext(ctx, `SELECT b.site_id, IFNULL(s.nom, '') FROM boitiers b LEFT JOIN sites s ON s.id = b.site_id
			WHERE b.id = ? AND b.revoque_le IS NULL`, id).Scan(&site, &siteName)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("ecranweb: %s : %v", r.URL.Path, err)
			ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
			return
		}
	}
	// The screen is the one of the box on the site it was opened for.
	if x == nil || site == nil || x.site == nil || *site != *x.site {
		repondre(w, http.StatusConflict, "closed")
		return
	}
	s, ok := x.nav.current()
	target, action := x.nav.origin(), "journal.web_credential_filled"
	if op == screenproto.OpAuth {
		target, action = s.Auth, "journal.web_credential_http_auth"
	}
	if !ok || origin == "" || target != origin {
		repondre(w, http.StatusConflict, screenproto.FillOrigin)
		return
	}
	detail := origin
	if op == screenproto.OpAuth && s.Realm != "" {
		// The server's text: quoted, cut, its control characters escaped.
		detail += " · " + strconv.QuoteToGraphic(coupe(s.Realm, journalRealm))
	}
	name, user, password, err := identifiants.ForWebFill(ctx, e.d, u, *site, credential)
	if errors.Is(err, identifiants.ErrIntrouvable) {
		ui.Erreur(w, r, http.StatusNotFound, i18n.TC(ctx, "web.error.not_found"))
		return
	}
	if err == nil && !x.nav.canMask(password) {
		repondre(w, http.StatusConflict, fillLimit)
		return
	}
	trace := name + " · " + siteName + " · " + detail
	if err == nil {
		// No typing without a trace.
		err = journal.Ecrire(ctx, e.d.DB, &u.ID, u.Nom, &id, action, trace)
	}
	if err != nil {
		log.Printf("ecranweb: %s : %v", r.URL.Path, err)
		ui.Erreur(w, r, http.StatusInternalServerError, i18n.TC(ctx, "ui.error.internal"))
		return
	}
	fctx, cancel := context.WithTimeout(ctx, fillTimeout)
	defer cancel()
	res, err := x.nav.fill(fctx, op, origin, user, password)
	if err != nil {
		res = "closed"
	}
	if res != screenproto.FillDone {
		// The trace above, of a credential the screen did not take.
		if err := journal.Ecrire(ctx, e.d.DB, &u.ID, u.Nom, &id, "journal.web_credential_not_sent", name+" · "+siteName+" · "+origin+" · "+res); err != nil {
			log.Printf("ecranweb: %s : %v", r.URL.Path, err)
		}
	}
	if err != nil {
		repondre(w, http.StatusConflict, res)
		return
	}
	x.toucher()
	repondre(w, http.StatusOK, res)
}

// journalRealm bounds the realm a journal line quotes, in characters.
const journalRealm = 100

// coupe cuts s to n characters at most.
func coupe(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func repondre(w http.ResponseWriter, code int, fill string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"fill": fill})
}

// deplace ends the screens of a box moved to another site, whoever
// opened them and whatever the engine: its browser, its cookies, its
// storage and its history go with them (relais-screen and the box throw
// each session's profile away). One journal line per screen, in the name
// of the move's author.
func (e *ecrans) deplace(ev evenements.Evenement) {
	if ev.Type != evenements.BoitierDeplace || ev.BoitierID == nil {
		return
	}
	e.mu.Lock()
	var l []*ecran
	for x := range e.ouverts {
		if x.boitierID == *ev.BoitierID {
			l = append(l, x)
		}
	}
	e.mu.Unlock()
	acteur := ev.Acteur
	if acteur == "" {
		acteur = "système"
	}
	for _, x := range l {
		if err := journal.Ecrire(context.Background(), e.d.DB, ev.ActeurID, acteur, ev.BoitierID, "journal.web_closed_moved", x.utilisateur); err != nil {
			log.Printf("ecranweb: journal : %v", err)
		}
		x.fermer("web.end.moved")
	}
}
