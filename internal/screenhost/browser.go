package screenhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// callTimeout bounds a call to the browser.
const callTimeout = 10 * time.Second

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
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if json.Unmarshal(m.Params, &p) == nil && p.Frame.ParentID == "" {
			b.refresh(m.SessionID)
		}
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
		b.refresh(r.SessionID)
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
	case screenproto.OpNavigate:
		b.c.call(ctx, s, "Page.navigate", map[string]any{"url": cmd.URL}, nil)
	case screenproto.OpFill:
		return b.fill(ctx, pg, cmd)
	}
	return ""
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
