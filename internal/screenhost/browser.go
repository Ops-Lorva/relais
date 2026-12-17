package screenhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// callTimeout bounds a call to the browser.
const callTimeout = 10 * time.Second

// authWait bounds the pause of a document's HTTP authentication for the
// hub's credential: past it, the browser's own sign-in box. authHold
// bounds the wait of a credential the hub sent for a challenge left to
// the browser, for the next one. Variables for the tests.
var (
	authWait = 20 * time.Second
	authHold = 30 * time.Second
)

// page is a tab of the browser the session follows: its target, the
// DevTools session attached to it.
type page struct {
	target, session string
	loading         bool
	unverified      bool
	state           screenproto.State
	// cut: state.URL was cut to MaxLongURL.
	cut bool
	// seq: the last reading of the history asked for; an older one that
	// answers late is dropped.
	seq int
	// auth: the HTTP authentication the page asks for, nil when none;
	// answer: the credential the hub sent for it, nil when none.
	auth   *authAsked
	answer *authAnswer
	// settled: the first document the page shows since it is followed was
	// checked for an authentication met before (settle).
	settled bool
	// origin: of the document the page last committed, "" before the
	// first (then the state's address stands).
	origin string
}

// docOrigin returns the origin of the document pg shows; b.mu held.
func (pg *page) docOrigin() string {
	if pg.origin != "" {
		return pg.origin
	}
	return screenproto.Origin(pg.state.URL)
}

// authAsked is an HTTP authentication a document of the page met, or a
// request of its own origin (a script's call to an API): the origin and
// realm of the server's challenge, and the address to ask again ("" for a
// frame's or a call's: the page is reloaded); request: the challenge
// paused for the hub's credential, "" once left to the browser; others:
// the calls of its origin that met it while it waited, paused with it;
// call: it is a call's.
type authAsked struct {
	origin, realm, url string
	request            string
	others             []string
	call               bool
}

// paused returns the challenges of a waiting for the hub's credential.
func (a *authAsked) paused() []string {
	if a == nil || a.request == "" {
		return nil
	}
	return append([]string{a.request}, a.others...)
}

// authAnswer is a credential the hub sent for origin, given to its next
// challenge until expiry: a document's once; each call's once (sent: the
// calls it went to), a call it went to asked again (refused) ending it.
type authAnswer struct {
	origin, user, password string
	expiry                 time.Time
	sent                   []string
}

// browser drives the session's Chromium through its DevTools pipe
// (FeatureControl): it follows the page in front (the last tab opened
// that is still there) for the address bar, and applies the hub's
// commands to it. It closes any developer tools window.
type browser struct {
	c *cdp

	mu    sync.Mutex
	pages []*page
	// out: the hub's control connection, nil when none; one at a time.
	out net.Conn
	// long: the hub of out takes addresses up to MaxLongURL.
	long    bool
	wmu     sync.Mutex
	last    screenproto.State
	started bool
	// stopped: run has returned.
	stopped chan struct{}
}

func newBrowser(c *cdp) *browser {
	b := &browser{c: c, stopped: make(chan struct{})}
	go func() {
		defer close(b.stopped)
		b.run()
	}()
	return b
}

// run follows the browser's tabs until its channel ends.
func (b *browser) run() {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	err := b.c.call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)
	cancel()
	if err != nil {
		// A channel closed with its session is no failure.
		if !errors.Is(err, errCDPClosed) {
			log.Printf("screen: browser control: %v", err)
		}
		return
	}
	for {
		select {
		case m := <-b.c.events:
			b.event(m)
		case <-b.c.done:
			return
		}
	}
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
}

// event handles one event of the browser.
func (b *browser) event(m cdpMessage) {
	switch m.Method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		var p struct {
			TargetInfo targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		t := p.TargetInfo
		if strings.HasPrefix(t.URL, "devtools:") {
			// The developer tools are not the screen's: they would show
			// what the hub typed into a page.
			b.callAsync("", "Target.closeTarget", map[string]any{"targetId": t.TargetID})
			return
		}
		if t.Type == "page" && (strings.HasPrefix(t.URL, "chrome:") || strings.HasPrefix(t.URL, "chrome-untrusted:")) {
			// A browser page a shortcut opened (new tab or window,
			// history, downloads…): the policy blocks it, and its window
			// would have an address bar of its own.
			b.callAsync("", "Target.closeTarget", map[string]any{"targetId": t.TargetID})
			return
		}
		if m.Method == "Target.targetCreated" && t.Type == "page" {
			b.attach(t.TargetID)
		}
	case "Target.targetDestroyed", "Target.detachedFromTarget":
		var p struct {
			TargetID  string `json:"targetId"`
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		b.mu.Lock()
		for i, pg := range b.pages {
			if p.TargetID != "" && pg.target == p.TargetID || p.SessionID != "" && pg.session == p.SessionID {
				b.pages = append(b.pages[:i], b.pages[i+1:]...)
				break
			}
		}
		b.mu.Unlock()
		b.publish()
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ID          string `json:"id"`
				ParentID    string `json:"parentId"`
				URL         string `json:"url"`
				Unreachable string `json:"unreachableUrl"`
			} `json:"frame"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Frame.ParentID == "" {
			b.authNavigated(m.SessionID, p.Frame.URL, p.Frame.Unreachable)
			b.refresh(m.SessionID)
		}
	case "Fetch.requestPaused":
		// Only documents are paused (attach): on their way.
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			b.callAsync(m.SessionID, "Fetch.continueRequest", map[string]any{"requestId": p.RequestID})
		}
	case "Fetch.authRequired":
		b.authRequired(m)
	case "Page.navigatedWithinDocument":
		var p struct {
			FrameID string `json:"frameId"`
		}
		if json.Unmarshal(m.Params, &p) == nil && b.mainFrame(m.SessionID, p.FrameID) {
			b.refresh(m.SessionID)
		}
	case "Page.frameStartedLoading", "Page.frameStoppedLoading":
		var p struct {
			FrameID string `json:"frameId"`
		}
		if json.Unmarshal(m.Params, &p) != nil || !b.mainFrame(m.SessionID, p.FrameID) {
			return
		}
		b.mu.Lock()
		if pg := b.find(m.SessionID); pg != nil {
			pg.loading = m.Method == "Page.frameStartedLoading"
		}
		b.mu.Unlock()
		b.refresh(m.SessionID)
	case "Security.visibleSecurityStateChanged":
		var p struct {
			State struct {
				Certificate *struct {
					NetworkError string `json:"certificateNetworkError"`
				} `json:"certificateSecurityState"`
			} `json:"visibleSecurityState"`
		}
		if json.Unmarshal(m.Params, &p) != nil {
			return
		}
		b.mu.Lock()
		if pg := b.find(m.SessionID); pg != nil {
			pg.unverified = p.State.Certificate != nil && p.State.Certificate.NetworkError != ""
		}
		b.mu.Unlock()
		b.publish()
	}
}

// mainFrame says whether frame is the main frame of the page of session:
// a page target's main frame bears its id.
func (b *browser) mainFrame(session, frame string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	pg := b.find(session)
	return pg != nil && pg.target == frame
}

func (b *browser) find(session string) *page {
	for _, pg := range b.pages {
		if pg.session == session {
			return pg
		}
	}
	return nil
}

// front returns the page in front, nil when none.
func (b *browser) front() *page {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pages) == 0 {
		return nil
	}
	return b.pages[len(b.pages)-1]
}

func (b *browser) callAsync(session, method string, params any) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		b.c.call(ctx, session, method, params, nil)
	}()
}

// attach follows a new tab: it comes in front.
func (b *browser) attach(target string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		var r struct {
			SessionID string `json:"sessionId"`
		}
		if err := b.c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &r); err != nil {
			return
		}
		b.mu.Lock()
		b.pages = append(b.pages, &page{target: target, session: r.SessionID})
		b.mu.Unlock()
		for _, m := range []string{"Page.enable", "Security.enable"} {
			if err := b.c.call(ctx, r.SessionID, m, nil, nil); err != nil {
				return
			}
		}
		// The HTTP authentications of the documents and of the scripts'
		// calls (a camera's page loads freely, its API asks): they alone
		// wait for relais-screen, the other requests never do. The proxy's
		// filtering is the same for all.
		if err := b.c.call(ctx, r.SessionID, "Fetch.enable", map[string]any{"handleAuthRequests": true,
			"patterns": []map[string]any{{"urlPattern": "*", "resourceType": "Document"},
				{"urlPattern": "*", "resourceType": "XHR"}, {"urlPattern": "*", "resourceType": "Fetch"}}}, nil); err != nil {
			log.Printf("screen: http authentication: %v", err)
		}
		b.refresh(r.SessionID)
		b.settle(ctx, r.SessionID)
	}()
}

type history struct {
	CurrentIndex int `json:"currentIndex"`
	Entries      []struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	} `json:"entries"`
}

// refresh rereads the history of the page of session, then publishes.
func (b *browser) refresh(session string) {
	b.mu.Lock()
	pg := b.find(session)
	if pg == nil {
		b.mu.Unlock()
		return
	}
	pg.seq++
	seq := pg.seq
	b.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		var h history
		if err := b.c.call(ctx, session, "Page.getNavigationHistory", nil, &h); err != nil ||
			h.CurrentIndex < 0 || h.CurrentIndex >= len(h.Entries) {
			return
		}
		b.mu.Lock()
		if pg.seq == seq {
			u := h.Entries[h.CurrentIndex].URL
			pg.state = screenproto.State{URL: cut(u, screenproto.MaxLongURL),
				Back: h.CurrentIndex > 0, Forward: h.CurrentIndex < len(h.Entries)-1}
			pg.cut = len(pg.state.URL) < len(u)
		}
		b.mu.Unlock()
		b.publish()
	}()
}

// cut cuts s to at most n bytes, on a character boundary.
func cut(s string, n int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	for len(s) > n {
		_, k := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-k]
	}
	return s
}

// state returns the state of the page in front.
func (b *browser) state() screenproto.State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pages) == 0 {
		return screenproto.State{}
	}
	pg := b.pages[len(b.pages)-1]
	s := pg.state
	// The hub masks a typed password before cutting the address: one
	// that does not ask for long addresses gets MaxURL at most.
	s.Cut = pg.cut
	if limit := screenproto.MaxURL; !b.long && len(s.URL) > limit {
		s.URL, s.Cut = cut(s.URL, limit), true
	}
	s.Loading = pg.loading
	// Only an https page has a certificate to speak of.
	s.Unverified = pg.unverified && strings.HasPrefix(s.URL, "https:")
	if pg.auth != nil {
		s.Auth, s.Realm = pg.auth.origin, pg.auth.realm
	}
	return s
}

// publish sends the state of the page in front to the hub, when it
// changed.
func (b *browser) publish() {
	s := b.state()
	b.wmu.Lock()
	defer b.wmu.Unlock()
	b.mu.Lock()
	out := b.out
	b.mu.Unlock()
	if out == nil || b.started && s == b.last {
		return
	}
	b.last, b.started = s, true
	out.SetWriteDeadline(time.Now().Add(callTimeout))
	if screenproto.WriteEvent(out, screenproto.Event{State: &s}) != nil {
		out.Close()
	}
}

// serve is the hub's control connection: the current state at once, then
// the commands, until conn or the browser's channel closes. A new
// connection replaces the previous one.
func (b *browser) serve(conn net.Conn, r *bufio.Reader, long bool) {
	b.mu.Lock()
	if b.out != nil {
		b.out.Close()
	}
	b.out, b.long = conn, long
	b.mu.Unlock()
	b.wmu.Lock()
	b.started = false
	b.wmu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.out == conn {
			b.out = nil
		}
		b.mu.Unlock()
		conn.Close()
	}()
	go func() {
		select {
		case <-b.c.done:
			conn.Close()
		}
	}()
	b.publish()
	for {
		cmd, err := screenproto.ReadCommand(r)
		if err != nil {
			return
		}
		res := b.apply(cmd)
		if res != "" {
			b.wmu.Lock()
			conn.SetWriteDeadline(time.Now().Add(callTimeout))
			err := screenproto.WriteEvent(conn, screenproto.Event{Fill: res})
			b.wmu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

// apply applies a command to the page in front; the result of a fill.
func (b *browser) apply(cmd screenproto.Command) string {
	pg := b.front()
	if pg == nil {
		if cmd.Op == screenproto.OpFill {
			return screenproto.FillNoField
		}
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	s := pg.session
	switch cmd.Op {
	case screenproto.OpBack, screenproto.OpForward:
		var h history
		if b.c.call(ctx, s, "Page.getNavigationHistory", nil, &h) != nil {
			return ""
		}
		i := h.CurrentIndex - 1
		if cmd.Op == screenproto.OpForward {
			i = h.CurrentIndex + 1
		}
		if i >= 0 && i < len(h.Entries) {
			b.c.call(ctx, s, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[i].ID}, nil)
		}
	case screenproto.OpReload:
		b.c.call(ctx, s, "Page.reload", nil, nil)
	case screenproto.OpStop:
		b.c.call(ctx, s, "Page.stopLoading", nil, nil)
		// A paused challenge goes with its request.
		b.mu.Lock()
		ids := pg.auth.paused()
		if len(ids) > 0 {
			pg.auth = nil
		}
		b.mu.Unlock()
		for _, id := range ids {
			b.c.call(ctx, s, "Fetch.continueWithAuth", map[string]any{"requestId": id, "authChallengeResponse": map[string]any{"response": "CancelAuth"}}, nil)
		}
		if len(ids) > 0 {
			b.publish()
		}
	case screenproto.OpNavigate:
		b.c.call(ctx, s, "Page.navigate", map[string]any{"url": cmd.URL}, nil)
	case screenproto.OpFill:
		return b.fill(ctx, pg, cmd)
	case screenproto.OpAuth:
		return b.authAnswer(ctx, pg, cmd)
	case screenproto.OpRelease:
		b.mu.Lock()
		asked := pg.auth
		b.mu.Unlock()
		if asked != nil && asked.origin == cmd.Origin {
			b.authLeave(pg, asked)
		}
	}
	return ""
}

// authRequired answers a challenge a document of a page met. A server's
// is paused for the hub's credential (authAnswer), the page's state naming
// it, until authWait; a challenge left to the browser (its own sign-in
// box) and met again for the same address stays its own. A credential the
// hub sent for a challenge left to the browser answers the next one of
// its origin, once. A call's challenge is the page's when of its origin
// (it joins the one paused for that origin), left to the browser
// otherwise. A proxy's challenge (the hub's) never gets a credential, and
// ends what the page asked before.
func (b *browser) authRequired(m cdpMessage) {
	var p struct {
		RequestID    string `json:"requestId"`
		FrameID      string `json:"frameId"`
		ResourceType string `json:"resourceType"`
		Request      struct {
			URL string `json:"url"`
		} `json:"request"`
		Challenge struct {
			Source string `json:"source"`
			Origin string `json:"origin"`
			Realm  string `json:"realm"`
		} `json:"authChallenge"`
	}
	if json.Unmarshal(m.Params, &p) != nil {
		return
	}
	var answer map[string]any
	var ended []string // the challenges paused before, given to the browser
	origin := screenproto.Origin(p.Challenge.Origin + "/")
	call := p.ResourceType != "Document"
	b.mu.Lock()
	pg := b.find(m.SessionID)
	if pg != nil && pg.answer != nil && slices.Contains(pg.answer.sent, p.RequestID) {
		// Refused: asked again, as without it.
		pg.answer = nil
	}
	switch {
	case pg == nil:
	case p.Challenge.Source != "Server" || origin == "":
		if p.FrameID == pg.target && pg.auth != nil {
			ended, pg.auth = pg.auth.paused(), nil
		}
	case pg.answer != nil && pg.answer.origin == origin && time.Now().Before(pg.answer.expiry):
		answer = map[string]any{"response": "ProvideCredentials", "username": pg.answer.user, "password": pg.answer.password}
		if call {
			pg.answer.sent = append(pg.answer.sent, p.RequestID)
		} else {
			pg.answer = nil
		}
	case call && origin != pg.docOrigin():
		// Another origin's call: the browser's, as before.
	case call && pg.auth != nil && pg.auth.request != "" && pg.auth.origin == origin:
		pg.auth.others = append(pg.auth.others, p.RequestID)
		answer = map[string]any{}
	default:
		url := ""
		if p.FrameID == pg.target && !call {
			url = p.Request.URL
		}
		if a := pg.auth; a != nil && a.request == "" && a.origin == origin && a.url == url {
			break
		}
		ended = pg.auth.paused()
		asked := &authAsked{origin: origin, realm: cut(p.Challenge.Realm, screenproto.MaxRealm), url: url, request: p.RequestID, call: call}
		pg.auth = asked
		time.AfterFunc(authWait, func() { b.authLeave(pg, asked) })
		answer = map[string]any{}
	}
	b.mu.Unlock()
	for _, id := range ended {
		if id != p.RequestID {
			b.callAsync(m.SessionID, "Fetch.continueWithAuth", map[string]any{"requestId": id, "authChallengeResponse": map[string]any{"response": "Default"}})
		}
	}
	if answer == nil {
		answer = map[string]any{"response": "Default"}
	}
	if len(answer) > 0 {
		b.callAsync(m.SessionID, "Fetch.continueWithAuth", map[string]any{"requestId": p.RequestID, "authChallengeResponse": answer})
	}
	// The history read when the page's document came may predate it; no
	// other event of the page comes while a frame's challenge waits.
	b.refresh(m.SessionID)
}

// authLeave gives the challenge asked, if still paused, to the browser's
// own sign-in box; the page's state still names it.
func (b *browser) authLeave(pg *page, asked *authAsked) {
	b.mu.Lock()
	var ids []string
	if pg.auth == asked {
		ids = asked.paused()
		asked.request, asked.others = "", nil
	}
	b.mu.Unlock()
	for _, id := range ids {
		b.callAsync(pg.session, "Fetch.continueWithAuth", map[string]any{"requestId": id, "authChallengeResponse": map[string]any{"response": "Default"}})
	}
}

// settle checks the document the page shows once it is followed: one
// refused by an HTTP authentication before (the browser's sign-in box
// over an error page, or the refusal's page) is asked again in place
// (again), so that the challenge goes through relais-screen; not one
// that met a network error, whose request may have acted. A page still
// blank leaves it to the first document it shows (authNavigated).
func (b *browser) settle(ctx context.Context, session string) {
	b.mu.Lock()
	pg := b.find(session)
	b.mu.Unlock()
	if pg == nil {
		return
	}
	protocol, status, ok := b.status(ctx, pg)
	if !ok || protocol == "about:" {
		return
	}
	b.mu.Lock()
	first := !pg.settled
	pg.settled = true
	b.mu.Unlock()
	var h history
	if first && status == 401 && b.c.call(ctx, session, "Page.getNavigationHistory", nil, &h) == nil &&
		h.CurrentIndex >= 0 && h.CurrentIndex < len(h.Entries) {
		b.again(ctx, pg, h.Entries[h.CurrentIndex].URL)
	}
}

// again asks the page of pg for address again, in place of the current
// entry of its history (an error page's included, which a reload would
// not send through Fetch), from a world of its own.
func (b *browser) again(ctx context.Context, pg *page, address string) {
	u, err := json.Marshal(address)
	if err != nil {
		return
	}
	var w struct {
		ContextID int64 `json:"executionContextId"`
	}
	if b.c.call(ctx, pg.session, "Page.createIsolatedWorld", map[string]any{"frameId": pg.target, "worldName": "relais"}, &w) != nil {
		return
	}
	b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"expression": "location.replace(" + string(u) + ")",
		"contextId": w.ContextID, "returnByValue": true, "silent": true}, nil)
}

// status reads the scheme of the document of pg and its HTTP status (0
// when unknown), from a world of its own.
func (b *browser) status(ctx context.Context, pg *page) (string, int, bool) {
	var w struct {
		ContextID int64 `json:"executionContextId"`
	}
	if b.c.call(ctx, pg.session, "Page.createIsolatedWorld", map[string]any{"frameId": pg.target, "worldName": "relais"}, &w) != nil {
		return "", 0, false
	}
	var r struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"expression": `location.protocol + " " + ((performance.getEntriesByType("navigation")[0] || {}).responseStatus || 0)`,
		"contextId": w.ContextID, "returnByValue": true, "silent": true}, &r) != nil {
		return "", 0, false
	}
	protocol, code, ok := strings.Cut(r.Result.Value, " ")
	n, err := strconv.Atoi(code)
	return protocol, n, ok && err == nil
}

// authNavigated follows the main frame of the page of session to address
// (unreachable: an error page's, the sign-in box over it, for which it
// stands): the authentication asked is forgotten once the page is of
// another origin, or of its origin and no longer refused. The first
// document shown since the page is followed is checked as settle does.
func (b *browser) authNavigated(session, address, unreachable string) {
	b.mu.Lock()
	pg := b.find(session)
	if pg == nil {
		b.mu.Unlock()
		return
	}
	first := !pg.settled
	pg.settled = true
	if unreachable != "" {
		address = unreachable
	}
	pg.origin = screenproto.Origin(address)
	asked := pg.auth
	forgot := asked != nil && screenproto.Origin(address) != asked.origin
	if forgot {
		pg.auth, asked = nil, nil
	}
	b.mu.Unlock()
	if forgot {
		b.publish()
	}
	if asked == nil && !first {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		_, status, ok := b.status(ctx, pg)
		switch {
		case !ok:
		case status == 401:
			if first && asked == nil {
				b.again(ctx, pg, address)
			}
		case asked != nil:
			b.mu.Lock()
			if pg.auth == asked {
				pg.auth = nil
			}
			b.mu.Unlock()
			b.publish()
		}
	}()
}

// authAnswer answers the authentication the page asks for with the hub's
// credential, if it is still of the origin asked: the paused challenge at
// once (the request goes on, the page's state forgets it: a refused
// credential is asked again); one left to the browser by asking the page
// again, the credential kept for its next challenge until authHold. A
// call's credential is kept too, for the calls the page makes meanwhile.
func (b *browser) authAnswer(ctx context.Context, pg *page, cmd screenproto.Command) string {
	b.mu.Lock()
	asked := pg.auth
	if asked == nil || asked.origin != cmd.Origin {
		b.mu.Unlock()
		return screenproto.FillOrigin
	}
	ids := asked.paused()
	if len(ids) == 0 || asked.call {
		a := &authAnswer{origin: cmd.Origin, user: cmd.User, password: cmd.Password, expiry: time.Now().Add(authHold), sent: ids}
		pg.answer = a
		time.AfterFunc(authHold, func() {
			b.mu.Lock()
			if pg.answer == a {
				pg.answer = nil
			}
			b.mu.Unlock()
		})
	}
	if len(ids) > 0 {
		pg.auth = nil
		b.mu.Unlock()
		b.publish()
		res := screenproto.FillOrigin
		for _, id := range ids {
			err := b.c.call(ctx, pg.session, "Fetch.continueWithAuth", map[string]any{"requestId": id,
				"authChallengeResponse": map[string]any{"response": "ProvideCredentials", "username": cmd.User, "password": cmd.Password}}, nil)
			// An error: the request is over, the page went elsewhere.
			if err == nil {
				res = screenproto.FillDone
			}
		}
		return res
	}
	b.mu.Unlock()
	if asked.url != "" {
		b.again(ctx, pg, asked.url)
	} else {
		b.c.call(ctx, pg.session, "Page.reload", nil, nil)
	}
	return screenproto.FillDone
}

// fill types the credential into the page of pg, from a world of its own
// (the page's scripts do not see the function nor its arguments), only if
// the page is still of the origin the hub was asked for.
func (b *browser) fill(ctx context.Context, pg *page, cmd screenproto.Command) string {
	var w struct {
		ContextID int64 `json:"executionContextId"`
	}
	if err := b.c.call(ctx, pg.session, "Page.createIsolatedWorld", map[string]any{"frameId": pg.target, "worldName": "relais"}, &w); err != nil {
		return screenproto.FillNoField
	}
	args, err := json.Marshal([]string{cmd.Origin, cmd.User, cmd.Password})
	if err != nil {
		return screenproto.FillNoField
	}
	expr := "(" + fillScript + ")(..." + string(args) + ")"
	clear(args)
	var r struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	err = b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"expression": expr, "contextId": w.ContextID,
		"returnByValue": true, "silent": true, "includeCommandLineAPI": false}, &r)
	if err != nil {
		return screenproto.FillNoField
	}
	switch r.Result.Value {
	case screenproto.FillDone, screenproto.FillOrigin:
		return r.Result.Value
	}
	return screenproto.FillNoField
}

// close ends the browser's channel and the hub's connection.
// close ends the control of the browser, once run has returned.
func (b *browser) close() {
	b.c.close()
	b.mu.Lock()
	if b.out != nil {
		b.out.Close()
	}
	b.mu.Unlock()
	<-b.stopped
}

// fillScript types the user name and the password into the page: the
// focused password field, or the first visible one, of the page or of a
// frame of the same origin; the user name into the last text field before
// it in its form. Without a password field, the user name alone into the
// focused text field, or the only visible one (login in two steps).
// Answers screenproto.FillDone, FillOrigin, FillNoField.
const fillScript = `function (origin, user, pass) {
  if (location.origin !== origin) return "origin";
  var docs = [];
  (function walk(w) {
    try { if (w.location.origin !== origin) return; docs.push(w.document); } catch (e) { return; }
    for (var i = 0; i < w.frames.length; i++) walk(w.frames[i]);
  })(window);
  function usable(e) { return e && !e.disabled && !e.readOnly && e.getClientRects().length > 0; }
  function isText(e) { return e.tagName === "INPUT" && /^(text|email|tel|)$/.test((e.getAttribute("type") || "").toLowerCase()); }
  function set(e, v) {
    e.focus();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(e, v);
    e.dispatchEvent(new Event("input", { bubbles: true }));
    e.dispatchEvent(new Event("change", { bubbles: true }));
  }
  var focused = null, pw = null, texts = [];
  docs.forEach(function (d) {
    var a = d.activeElement;
    if (a && a.tagName === "INPUT" && usable(a)) focused = a;
  });
  if (focused && focused.type === "password") pw = focused;
  docs.forEach(function (d) {
    d.querySelectorAll("input[type=password]").forEach(function (e) { if (!pw && usable(e)) pw = e; });
  });
  if (pw) {
    var scope = pw.form || pw.ownerDocument;
    var user_ = null;
    scope.querySelectorAll("input").forEach(function (e) {
      if (isText(e) && usable(e) && (e.compareDocumentPosition(pw) & Node.DOCUMENT_POSITION_FOLLOWING)) user_ = e;
    });
    if (user_ && user) set(user_, user);
    set(pw, pass);
    return "done";
  }
  if (!user) return "nofield";
  if (focused && isText(focused)) { set(focused, user); return "done"; }
  docs.forEach(function (d) { d.querySelectorAll("input").forEach(function (e) { if (isText(e) && usable(e)) texts.push(e); }); });
  if (texts.length === 1) { set(texts[0], user); return "done"; }
  return "nofield";
}`
