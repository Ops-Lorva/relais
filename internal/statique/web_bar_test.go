package statique

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWebBar: the Web tab's bar keeps every button through opening, the
// navigation channel and closing; those without a screen are disabled
// (disabled and aria-disabled, the credentials menu out of the tab order)
// and a click on them reaches nothing. Without the navigation channel,
// back and reload send the box browser's shortcuts.
func TestWebBar(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	const scenario = `
const vm = require('vm'), fs = require('fs');
function E(tag, init) {
  const a = {};
  const e = {
    tagName: tag, hidden: false, disabled: false, open: false, value: '', dataset: {}, ev: {},
    setAttribute(k, v) { a[k] = String(v); }, getAttribute(k) { return k in a ? a[k] : null; },
    removeAttribute(k) { delete a[k]; },
    addEventListener(t, f) { (e.ev[t] = e.ev[t] || []).push(f); },
    fire(t, x) { (e.ev[t] || []).slice().forEach((f) => f(Object.assign({ preventDefault() {}, target: e }, x))); },
    click() { if (!e.disabled) e.fire('click'); },
    blur() {}, focus() {}, replaceChildren() {}, append() {}, querySelectorAll: () => [],
    getBoundingClientRect: () => ({ width: 800, height: 600 }),
  };
  Object.defineProperty(e, 'tabIndex', { get: () => ('tabindex' in a ? Number(a.tabindex) : 0), set: (v) => { a.tabindex = String(v); } });
  for (const [k, v] of Object.entries(init || {})) {
    if (k === 'attrs') Object.entries(v).forEach(([n, x]) => e.setAttribute(n, x)); else e[k] = v;
  }
  return e;
}
const off = { disabled: true, attrs: { 'aria-disabled': 'true' } };
const b = {};
['arriere', 'avant', 'actualiser', 'fermer'].forEach((n) => { b[n] = E('BUTTON', off); });
b.arreter = E('BUTTON', { hidden: true });
const summary = E('SUMMARY', { attrs: { 'aria-disabled': 'true', tabindex: '-1' } });
const credentials = E('DETAILS', { dataset: {} });
credentials.querySelector = (s) => (s === 'summary' ? summary : E('DIV'));
const unverified = E('SPAN', { hidden: true });
const champ = E('INPUT');
const barre = E('FORM', { elements: { url: champ } });
barre.querySelector = (s) => {
  const m = /^\[data-action="(\w+)"\]$/.exec(s);
  if (m) return b[m[1]] || null;
  return { '[data-etat]': E('SPAN'), '[data-unverified]': unverified, '[data-identifiants]': credentials, '[data-nav]': E('SPAN') }[s] || null;
};
const el = E('DIV', { dataset: { boitier: '1', opening: 'opening', closed: 'closed', failed: 'failed', refused: 'refused' } });
const sockets = [], keys = [];
let fetches = 0;
class WebSocket {
  constructor(url) { this.url = url; this.ev = {}; this.sent = []; this.readyState = 0; sockets.push(this); }
  addEventListener(t, f) { (this.ev[t] = this.ev[t] || []).push(f); }
  fire(t, x) { (this.ev[t] || []).forEach((f) => f(x || {})); }
  send(m) { this.sent.push(JSON.parse(m).op); }
  close() {}
}
WebSocket.OPEN = 1;
let screen = null;
class RFB {
  constructor() { this.ev = {}; screen = this; }
  addEventListener(t, f) { this.ev[t] = f; }
  sendKey(k, c, down) { keys.push(c + (down === undefined ? '' : down ? '+' : '-')); }
  focus() {} disconnect() {}
}
const document = {
  activeElement: null,
  querySelector: (s) => ({ '[data-web]': el, '[data-web-barre]': barre, '[data-fill-dialog]': E('DIALOG') }[s] || null),
};
const ctx = vm.createContext({
  document, RFB, WebSocket, URL, URLSearchParams, Promise, Uint8Array, Array, JSON, Number,
  window: { addEventListener() {} }, location: { protocol: 'http:', host: 'hub', search: '', pathname: '/devices/1/web' },
  history: { replaceState() {} }, crypto: { getRandomValues: (x) => x }, getComputedStyle: () => ({}),
  fetch: () => { fetches++; return Promise.resolve({}); },
});
const source = fs.readFileSync(process.argv[1], 'utf8').replace(/^import .*$/m, '');
vm.runInContext(source, ctx);

const state = (x) => {
  if (x.hidden) return 'hidden';
  if (x.tagName === 'DETAILS') {
    const s = x.querySelector('summary');
    if (s.getAttribute('aria-disabled') === 'true' && s.tabIndex === -1 && !x.open) return 'off';
    return s.getAttribute('aria-disabled') === null && s.tabIndex === 0 ? 'on' : 'mixed';
  }
  if (x.disabled && x.getAttribute('aria-disabled') === 'true') return 'off';
  return !x.disabled && x.getAttribute('aria-disabled') === null ? 'on' : 'mixed';
};
const bar = () => ['arriere', 'avant', 'actualiser', 'arreter', 'fermer'].map((n) => n + ':' + state(b[n])).join(' ') +
  ' credentials:' + state(credentials) + ' unverified:' + (unverified.hidden ? 'hidden' : 'shown');
const out = [];
const tick = () => new Promise((r) => setImmediate(r));
(async () => {
  out.push('initial ' + bar());
  ['arriere', 'avant', 'actualiser', 'fermer'].forEach((n) => b[n].click());
  out.push('clicks ' + sockets.length + ' sockets ' + fetches + ' fetches ' + keys.length + ' keys');
  champ.value = '192.0.2.1';
  barre.fire('submit');
  await tick();
  screen.ev.connect();
  out.push('box ' + bar());
  b.arriere.click();
  b.actualiser.click();
  out.push('keys ' + keys.join(','));
  const nav = sockets[1];
  nav.readyState = 1;
  nav.fire('open');
  out.push('nav ' + bar());
  nav.fire('message', { data: JSON.stringify({ state: { url: 'https://192.0.2.1/', back: true, forward: false, loading: true, unverified: true } }) });
  out.push('page ' + bar());
  b.arriere.click();
  b.arreter.click();
  out.push('sent ' + nav.sent.join(','));
  credentials.open = true;
  b.fermer.click();
  out.push('closed ' + bar());
  console.log(out.join('\n'));
})();
`
	sortie, err := exec.Command(node, "-e", scenario, "--", filepath.Join("static", "js", "web.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	want := strings.Join([]string{
		"initial arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden",
		"clicks 0 sockets 0 fetches 0 keys",
		"box arriere:on avant:off actualiser:on arreter:hidden fermer:on credentials:off unverified:hidden",
		"keys AltLeft+,ArrowLeft,AltLeft-,F5",
		"nav arriere:off avant:off actualiser:on arreter:hidden fermer:on credentials:on unverified:hidden",
		"page arriere:on avant:off actualiser:hidden arreter:on fermer:on credentials:on unverified:shown",
		"sent back,stop",
		"closed arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden",
	}, "\n") + "\n"
	if string(sortie) != want {
		t.Fatalf("sortie :\n%s\nattendu :\n%s", sortie, want)
	}
}
