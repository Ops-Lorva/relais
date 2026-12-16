package screenhost

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/screenproto"
)

// TestChromiumRowWindows: the row windows with the hub's real stylesheet and
// scripts (lignes.js, fenetre.js) in a real Chromium: open, Cancel, open
// the same row again, Escape, another row, no jump of position, a row
// whose link is a plain one, the window returned open by the server.
func TestChromiumRowWindows(t *testing.T) {
	static := http.FileServer(http.Dir("../statique/static"))
	dialog := func(id, title string) string {
		return fmt.Sprintf(`<dialog class="dlg" id="%s" data-fenetre><form method="post" action="/save" onsubmit="return false"><header><h3>%s</h3></header>
<div style="padding:12px"><input class="in" name="n" value="x"></div><footer><a class="btn" href="/page#rules" data-fermer>Cancel</a><button class="btn pri" type="submit">Save</button></footer></form></dialog>`, id, title)
	}
	page := func(open string) string {
		var sb strings.Builder
		sb.WriteString(`<!doctype html><html><head><meta charset=utf-8><link rel=stylesheet href="/static/relais.css"></head><body>`)
		sb.WriteString(`<div style="height:1500px">tall</div><section id="rules"><table class="t"><tbody>`)
		sb.WriteString(`<tr id="r1"><td><a class="rl" href="/page?vue=rules&rule=1#rules" data-ouvre="nat-1">Rule one</a></td><td>cell 1</td><td><button class="btn sm" id="b1" type="button" onclick="window.pressed=(window.pressed||0)+1">edit</button></td></tr>`)
		sb.WriteString(`<tr id="r2"><td><a class="rl" href="/page?vue=rules&rule=2#rules" data-ouvre="nat-2">Rule two</a></td><td>cell 2</td><td></td></tr>`)
		sb.WriteString(`<tr id="r3"><td><a href="/boitier/9">Box nine</a></td><td>cell 3</td><td></td></tr>`)
		sb.WriteString(`</tbody></table></section>`)
		sb.WriteString(dialog("nat-1", "Rule one"))
		sb.WriteString(strings.Replace(dialog("nat-2", "Rule two"), "data-fenetre", "data-fenetre"+open, 1))
		sb.WriteString(`<script src="/static/js/fenetre.js"></script><script src="/static/js/lignes.js"></script></body></html>`)
		return sb.String()
	}
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, "/static")
			static.ServeHTTP(w, r)
			return
		}
		hits = append(hits, r.URL.RequestURI())
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/page":
			open := ""
			if r.URL.Query().Get("rule") == "2" {
				open = " open"
			}
			fmt.Fprint(w, page(open))
		default:
			fmt.Fprint(w, "<h1>elsewhere</h1>")
		}
	}))
	defer srv.Close()
	b := startChromium(t, "about:blank", "--window-size=1200,800")
	state := func() string {
		return evaluate(t, b, `JSON.stringify({y:Math.round(scrollY), href:location.pathname+location.search+location.hash,
 d:[...document.querySelectorAll('dialog')].map(d=>d.id+':'+(d.open?(d.matches(':modal')?'modal':'NONMODAL'):'closed')+(d.open?'@'+Math.round(d.getBoundingClientRect().left+d.getBoundingClientRect().width/2-innerWidth/2)+','+Math.round(d.getBoundingClientRect().top+d.getBoundingClientRect().height/2-innerHeight/2):'')).join(' ')})`)
	}
	click := func(sel string, dx float64) {
		t.Helper()
		var r struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		pg := b.front()
		if err := b.c.call(ctx, pg.session, "Runtime.evaluate", map[string]any{"returnByValue": true,
			"expression": fmt.Sprintf(`(()=>{const e=document.querySelector(%q);e.scrollIntoView({block:'center'});const r=e.getBoundingClientRect();return Math.round(r.left+r.width/2+%v)+','+Math.round(r.top+r.height/2)})()`, sel, dx)}, &r); err != nil {
			t.Fatal(err)
		}
		var x, y int
		fmt.Sscanf(r.Result.Value, "%d,%d", &x, &y)
		for _, typ := range []string{"mousePressed", "mouseReleased"} {
			if err := b.c.call(ctx, pg.session, "Input.dispatchMouseEvent", map[string]any{"type": typ, "x": x, "y": y, "button": "left", "clickCount": 1}, nil); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	key := func(k string) {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		for _, typ := range []string{"keyDown", "keyUp"} {
			b.c.call(ctx, b.front().session, "Input.dispatchKeyEvent", map[string]any{"type": typ, "key": k, "code": k, "windowsVirtualKeyCode": 27}, nil)
		}
		time.Sleep(300 * time.Millisecond)
	}
	step := func(what string) string {
		s := state()
		t.Logf("%-38s %s", what, s)
		return s
	}
	open(b, srv.URL+"/page")
	chromiumUntil(t, b, "page", func(s screenproto.State) bool { return strings.HasSuffix(s.URL, "/page") && !s.Loading })
	time.Sleep(time.Second)
	evaluate(t, b, "window.scrollTo(0, 1400); 'x'")
	step("loaded, scrolled")
	click("#r1 td:nth-child(2)", 0)
	s := step("click on cell of row 1")
	if !centered(s, "nat-1") {
		t.Errorf("row 1 not open as a centered modal: %s", s)
	}
	click("#nat-1 [data-fermer]", 0)
	if s = step("Cancel"); !strings.Contains(s, "nat-1:closed") {
		t.Errorf("Cancel: %s", s)
	}
	click("#r1 td:nth-child(2)", 0)
	if s = step("reopen the same row"); !strings.Contains(s, "nat-1:modal") {
		t.Errorf("reopen: %s", s)
	}
	key("Escape")
	if s = step("Escape"); !strings.Contains(s, "nat-1:closed") {
		t.Errorf("Escape: %s", s)
	}
	click("#r1 td:nth-child(2)", 0)
	click("#r2 td:nth-child(2)", 0)
	s = step("click row 2 while row 1 is open")
	t.Logf("(behaviour with a modal open, informational)")
	key("Escape")
	click("#r2 td:nth-child(2)", 0)
	if s = step("row 2 after closing"); !centered(s, "nat-2") {
		t.Errorf("row 2: %s", s)
	}
	key("Escape")
	click("#b1", 0)
	if v := evaluate(t, b, "String(window.pressed)"); v != "1" || strings.Contains(step("button inside a row"), "modal") {
		t.Errorf("button in a row: pressed %s", v)
	}
	before := len(hits)
	click("#r3 td:nth-child(2)", 0)
	s = step("row with a plain link")
	if !strings.Contains(s, "/boitier/9") {
		t.Errorf("plain row did not navigate: %s (%d hits before, %d after)", s, before, len(hits))
	}
	// The window returned open by the server.
	open(b, srv.URL+"/page?vue=rules&rule=2")
	chromiumUntil(t, b, "page", func(s screenproto.State) bool { return strings.Contains(s.URL, "rule=2") && !s.Loading })
	time.Sleep(time.Second)
	if s = step("direct link ?rule=2"); !centered(s, "nat-2") {
		t.Errorf("direct link: %s", s)
	}
	click("#nat-2 [data-fermer]", 0)
	if s = step("Cancel on the direct link"); !strings.Contains(s, "nat-2:closed") {
		t.Errorf("cancel direct: %s", s)
	}
	click("#r2 td:nth-child(2)", 0)
	if s = step("reopen after the direct link"); !strings.Contains(s, "nat-2:modal") {
		t.Errorf("reopen after direct: %s", s)
	}
}

// centered: the window id is a modal at the middle of the view (the
// scrollbar's half width apart).
func centered(s, id string) bool {
	i := strings.Index(s, id+":modal@")
	if i < 0 {
		return false
	}
	var x, y int
	fmt.Sscanf(s[i+len(id)+7:], "%d,%d", &x, &y)
	return x >= -12 && x <= 2 && y >= -2 && y <= 2
}
