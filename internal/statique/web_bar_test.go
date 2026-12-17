package statique

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// webHarness runs web.js in a fake DOM: b holds the bar's buttons,
// credentials its credentials menu, champ the address field; sockets the
// WebSockets opened (screens and navigation channels), screens the noVNC
// screens; elevate() grants the pending elevations; creds is the
// credentials list, dialog the fill confirmation, text(x) the text of an
// element with what was appended to it. bar() sums up the bar; the
// scenario prints its lines with out.push.
const webHarness = `
const vm = require('vm'), fs = require('fs');
function E(tag, init) {
  const a = {};
  const e = {
    tagName: tag, hidden: false, disabled: false, inert: false, open: false, value: '', dataset: {}, ev: {},
    setAttribute(k, v) { a[k] = String(v); }, getAttribute(k) { return k in a ? a[k] : null; },
    removeAttribute(k) { delete a[k]; },
    addEventListener(t, f) { (e.ev[t] = e.ev[t] || []).push(f); },
    fire(t, x) { (e.ev[t] || []).slice().forEach((f) => f(Object.assign({ preventDefault() {}, target: e }, x))); },
    click() { if (!e.disabled) e.fire('click'); },
    blur() { if (document.activeElement === e) document.activeElement = null; },
    focus() { document.activeElement = e; },
    replaceChildren() {}, append(...x) { e.kids = (e.kids || []).concat(x); }, querySelectorAll: () => e.items || [],
    classList: { toggle(c, on) { const l = (a.class || '').split(' ').filter((x) => x && x !== c); if (on) l.push(c); a.class = l.join(' '); },
      contains: (c) => (a.class || '').split(' ').includes(c) },
    getBoundingClientRect: () => ({ width: 800, height: 600 }),
  };
  for (const [k, v] of Object.entries(init || {})) {
    if (k === 'attrs') Object.entries(v).forEach(([n, x]) => e.setAttribute(n, x)); else e[k] = v;
  }
  return e;
}
const off = { disabled: true, attrs: { 'aria-disabled': 'true' } };
const b = {};
['arriere', 'avant', 'actualiser', 'fermer'].forEach((n) => { b[n] = E('BUTTON', off); });
b.arreter = E('BUTTON', { hidden: true });
const summary = E('SUMMARY', { attrs: { 'aria-disabled': 'true' } });
const credentials = E('DETAILS', { inert: true, dataset: {} });
const creds = E('DIV');
const all = E('BUTTON', { hidden: true });
const myself = E('BUTTON', { hidden: true });
credentials.querySelector = (s) => ({ summary, '[data-credentials]': creds, '[data-credentials-all]': all, '[data-auth-myself]': myself }[s] || E('DIV'));
const question = E('P');
const dialog = E('DIALOG', { showModal() { dialog.open = true; } });
dialog.querySelector = (s) => (s === '[data-fill-question]' ? question : null);
const text = (x) => (typeof x === 'string' ? x : (x.textContent || '') + (x.kids || []).map(text).join(''));
const unverified = E('SPAN', { hidden: true });
const champ = E('INPUT');
const etat = E('SPAN');
const barre = E('FORM', { elements: { url: champ } });
barre.querySelector = (s) => {
  const m = /^\[data-action="(\w+)"\]$/.exec(s);
  if (m) return b[m[1]] || null;
  return { '[data-etat]': etat, '[data-unverified]': unverified, '[data-identifiants]': credentials, '[data-nav]': E('SPAN') }[s] || null;
};
const el = E('DIV', { dataset: { boitier: '1', opening: 'opening', closed: 'closed', failed: 'failed', refused: 'refused' } });
const sockets = [], keys = [], screens = [], pending = [];
let fetches = 0;
class WebSocket {
  constructor(url) { this.url = url; this.ev = {}; this.sent = []; this.readyState = 0; sockets.push(this); }
  addEventListener(t, f) { (this.ev[t] = this.ev[t] || []).push(f); }
  fire(t, x) { (this.ev[t] || []).forEach((f) => f(x || {})); }
  send(m) { this.sent.push(JSON.parse(m).op); }
  close() {}
}
WebSocket.OPEN = 1;
class RFB {
  constructor(t, ws) { this.ev = {}; this.ws = ws; this.gone = false; screens.push(this); }
  addEventListener(t, f) { this.ev[t] = f; }
  sendKey(k, c, down) { keys.push(c + (down === undefined ? '' : down ? '+' : '-')); }
  focus() {} disconnect() { this.gone = true; }
}
const document = {
  activeElement: null,
  querySelector: (s) => ({ '[data-web]': el, '[data-web-barre]': barre, '[data-fill-dialog]': dialog }[s] || null),
  createElement: (t) => E(t.toUpperCase()),
};
const ctx = vm.createContext({
  document, RFB, WebSocket, URL, URLSearchParams, Promise, Uint8Array, Array, JSON, Number,
  window: { addEventListener() {}, RelaisElevation: { obtenir: () => new Promise((r) => pending.push(r)) } },
  location: { protocol: 'http:', host: 'hub', search: '', pathname: '/devices/1/web' },
  history: { replaceState() {} }, crypto: { getRandomValues: (x) => { x.forEach((v, i) => { x[i] = Math.floor(Math.random() * 256); }); return x; } },
  getComputedStyle: () => ({}), fetch: () => { fetches++; return Promise.resolve({}); },
});
vm.runInContext(fs.readFileSync(process.argv[1], 'utf8').replace(/^import .*$/m, ''), ctx);

const state = (x) => {
  if (x.hidden) return 'hidden';
  if (x.tagName === 'DETAILS') {
    const s = x.querySelector('summary');
    if (s.getAttribute('aria-disabled') === 'true' && x.inert && !x.open) return 'off';
    return s.getAttribute('aria-disabled') === null && !x.inert ? 'on' : 'mixed';
  }
  if (x.disabled && x.getAttribute('aria-disabled') === 'true') return 'off';
  return !x.disabled && x.getAttribute('aria-disabled') === null ? 'on' : 'mixed';
};
const bar = () => ['arriere', 'avant', 'actualiser', 'arreter', 'fermer'].map((n) => n + ':' + state(b[n])).join(' ') +
  ' credentials:' + state(credentials) + ' unverified:' + (unverified.hidden ? 'hidden' : 'shown');
const tick = () => new Promise((r) => setImmediate(r));
const elevate = async () => { pending.splice(0).forEach((r) => r('')); await tick(); };
const submit = (a) => { champ.value = a; barre.fire('submit'); };
const navs = () => sockets.filter((s) => s.url.includes('/ws/web/nav'));
const out = [];
`

// runWeb runs scenario after webHarness on web.js and checks its output.
func runWeb(t *testing.T, scenario string, want ...string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	code := webHarness + "(async () => {\n" + scenario + "\nconsole.log(out.join('\\n'));\n})();\n"
	sortie, err := exec.Command(node, "-e", code, "--", filepath.Join("static", "js", "web.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if w := strings.Join(want, "\n") + "\n"; string(sortie) != w {
		t.Fatalf("sortie :\n%s\nattendu :\n%s", sortie, w)
	}
}

// TestWebBar: the Web tab's bar keeps every button through opening, the
// navigation channel and closing; those without a screen are disabled
// (disabled and aria-disabled, the credentials menu inert) and a click on
// them reaches nothing. Back waits for the screen's mode; without the
// navigation channel, back and reload send the box browser's shortcuts.
// The state message carries its text as a title too.
func TestWebBar(t *testing.T) {
	runWeb(t, `
  out.push('initial ' + bar());
  ['arriere', 'avant', 'actualiser', 'fermer'].forEach((n) => b[n].click());
  out.push('clicks ' + sockets.length + ' sockets ' + fetches + ' fetches ' + keys.length + ' keys');
  credentials.open = true;
  credentials.fire('toggle');
  out.push('forced open ' + credentials.open);
  submit('192.0.2.1');
  out.push('opening ' + bar() + ' etat:' + etat.textContent + '/' + etat.title);
  await elevate();
  screens[0].ev.connect();
  out.push('connected ' + bar());
  navs()[0].fire('close');
  out.push('box ' + bar());
  b.arriere.click();
  b.actualiser.click();
  out.push('keys ' + keys.join(','));
  submit('192.0.2.2');
  await elevate();
  screens[1].ev.connect();
  const nav = navs()[1];
  nav.readyState = 1;
  nav.fire('open');
  out.push('nav ' + bar());
  nav.fire('message', { data: JSON.stringify({ state: { url: 'https://192.0.2.2/', back: true, forward: false, loading: true, unverified: true } }) });
  out.push('page ' + bar());
  b.arriere.click();
  b.arreter.click();
  out.push('sent ' + nav.sent.join(','));
  credentials.open = true;
  b.fermer.focus();
  b.fermer.click();
  out.push('closed ' + bar() + ' etat:' + etat.textContent + '/' + etat.title + ' focus:' + (document.activeElement === champ ? 'address' : 'elsewhere'));`,
		"initial arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden",
		"clicks 0 sockets 0 fetches 0 keys",
		"forced open false",
		"opening arriere:off avant:off actualiser:off arreter:hidden fermer:on credentials:off unverified:hidden etat:opening/opening",
		"connected arriere:off avant:off actualiser:off arreter:hidden fermer:on credentials:off unverified:hidden",
		"box arriere:on avant:off actualiser:on arreter:hidden fermer:on credentials:off unverified:hidden",
		"keys AltLeft+,ArrowLeft,AltLeft-,F5",
		"nav arriere:off avant:off actualiser:on arreter:hidden fermer:on credentials:on unverified:hidden",
		"page arriere:on avant:off actualiser:hidden arreter:on fermer:on credentials:on unverified:shown",
		"sent back,stop",
		"closed arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden etat:closed/closed focus:address",
	)
}

// TestWebBarReopen: while a new screen opens over an open one (Open on
// another address), only Close stays usable.
func TestWebBarReopen(t *testing.T) {
	runWeb(t, `
  const ouvert = async (a) => {
    submit(a);
    await elevate();
    screens[screens.length - 1].ev.connect();
    const n = navs()[navs().length - 1];
    n.readyState = 1;
    n.fire('open');
    n.fire('message', { data: JSON.stringify({ state: { url: 'https://' + a + '/', back: true, forward: true } }) });
    return n;
  };
  let n = await ouvert('192.0.2.1');
  out.push('open ' + bar());
  n.fire('close');
  submit('192.0.2.2');
  out.push('reopening ' + bar() + ' first:' + (screens[0].gone ? 'gone' : 'kept'));
  await elevate();
  out.push('elevated ' + bar());
  screens[1].ev.connect();
  n = navs()[1];
  n.readyState = 1;
  n.fire('open');
  n.fire('message', { data: JSON.stringify({ state: { url: 'https://192.0.2.2/', back: true, forward: true } }) });
  out.push('reopened ' + bar());
  out.push('screens ' + screens.length + ' ' + screens.map((s) => (s.gone ? 'gone' : 'live')).join(','));`,
		"open arriere:on avant:on actualiser:on arreter:hidden fermer:on credentials:on unverified:hidden",
		"reopening arriere:off avant:off actualiser:off arreter:hidden fermer:on credentials:off unverified:hidden first:gone",
		"elevated arriere:off avant:off actualiser:off arreter:hidden fermer:on credentials:off unverified:hidden",
		"reopened arriere:on avant:on actualiser:on arreter:hidden fermer:on credentials:on unverified:hidden",
		"screens 2 gone,live",
	)
}

// TestWebOpeningRefused: a refusal at the opening shows its reason, the
// close reason of code 4000 (the address, the right, the box offline),
// never the generic failure; a handshake that fails without a reason
// shows the generic failure; a navigation channel cannot reopen a screen
// any more.
func TestWebOpeningRefused(t *testing.T) {
	runWeb(t, `
  submit('74.95.233.166');
  await elevate();
  screens[0].ws.fire('close', { code: 4000, reason: 'Address refused: an IP address is expected' });
  out.push('refused etat:' + etat.textContent + ' ' + bar());
  submit('192.0.2.1');
  await elevate();
  screens[1].ws.fire('close', { code: 1006, reason: '' });
  out.push('failed etat:' + etat.textContent);
  submit('192.0.2.2');
  await elevate();
  screens[2].ev.connect();
  const n = navs()[0];
  n.readyState = 1;
  n.fire('open');
  n.fire('message', { data: JSON.stringify({ reopen: 'http://192.0.2.3/' }) });
  await elevate();
  out.push('reopen ignored ' + screens.length);`,
		"refused etat:Address refused: an IP address is expected arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden",
		"failed etat:failed",
		"reopen ignored 3",
	)
}

// TestWebBarOneOpening: Open twice before the elevation answers opens one
// screen, the last address's; Close during the elevation opens none.
func TestWebBarOneOpening(t *testing.T) {
	runWeb(t, `
  submit('192.0.2.1');
  submit('192.0.2.2');
  await elevate();
  out.push('double ' + screens.length + ' ' + screens.map((s) => s.ws.url.match(/url=([^&]*)/)[1]).join(','));
  screens[0].ev.connect();
  navs()[0].fire('close');
  submit('192.0.2.3');
  b.fermer.click();
  out.push('cancelled ' + bar() + ' etat:' + etat.textContent);
  await elevate();
  out.push('after elevation ' + screens.length + ' screens ' + bar());`,
		"double 1 192.0.2.2",
		"cancelled arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden etat:closed",
		"after elevation 1 screens arriere:off avant:off actualiser:off arreter:hidden fermer:off credentials:off unverified:hidden",
	)
}

// TestWebFillNamesHost: the fill confirmation names the exact target, the
// page's origin (scheme, host, port), whatever the address, public ones
// included; an http page's scheme stands out; the request carries that
// origin, which the hub checks against the page before typing.
func TestWebFillNamesHost(t *testing.T) {
	runWeb(t, `
  credentials.dataset.confirm = 'Type “%s” into %s?';
  submit('74.95.233.166');
  await elevate();
  screens[0].ev.connect();
  const n = navs()[0];
  n.readyState = 1;
  n.fire('open');
  const choisir = (url) => {
    n.fire('message', { data: JSON.stringify({ state: { url } }) });
    question.textContent = '';
    question.kids = [];
    creds.fire('click', { target: { closest: () => ({ dataset: { credential: '10', name: 'Pare-feu' } }) } });
    const cible = question.kids[0];
    return text(question) + ' http-marked:' + !!(cible.kids || []).find((k) => k.tagName === 'B');
  };
  let corps = '';
  ctx.window.RelaisElevation.fetch = (u, o) => {
    const p = new URLSearchParams(o.body);
    corps = u + ' credential=' + p.get('credential') + ' origin=' + p.get('origin');
    return Promise.resolve({ json: () => Promise.resolve({ fill: 'done' }) });
  };
  out.push(choisir('https://74.95.233.166:8443/login?next=%2F'));
  dialog.returnValue = 'oui';
  dialog.fire('close');
  await tick();
  out.push(corps);
  out.push(choisir('http://[2001:db8::1]/'));`,
		"Type “Pare-feu” into https://74.95.233.166:8443? http-marked:false",
		"/devices/1/web/fill credential=10 origin=https://74.95.233.166:8443",
		"Type “Pare-feu” into http://[2001:db8::1]? http-marked:true",
	)
}

// openNav is the scenario's start: a screen open with its navigation
// channel, n, on the page of url.
const openNav = `
  const ouvrirNav = async (url) => {
    submit('192.0.2.1');
    await elevate();
    screens[0].ev.connect();
    const n = navs()[0];
    n.readyState = 1;
    n.fire('open');
    n.fire('message', { data: JSON.stringify({ state: { url } }) });
    return n;
  };
  const cred = (id, name, hosts) => E('BUTTON', { dataset: { credential: id, name, hosts } });
  const shown = () => creds.items.filter((x) => !x.hidden).map((x) => x.dataset.name).join(',') + (all.hidden ? '' : ' +all');
  const menu = () => { credentials.open = true; credentials.fire('toggle'); };
`

// TestWebCredentialsOfPage: the menu shows the credentials attached to the
// page's host (its port when the entry names one), with "All" to show the
// others; none but "All" when none is attached (a page whose address has
// no credential of its own).
func TestWebCredentialsOfPage(t *testing.T) {
	runWeb(t, openNav+`
  creds.items = [cred('1', 'Pare-feu', '192.0.2.10 10.0.0.1'), cred('2', 'Switch', '192.0.2.20'), cred('3', 'NAS', '[2001:DB8:0:0::1]:5001'),
    cred('4', 'Admin', ''), cred('5', 'Web', '192.0.2.10:8443'), cred('6', 'Cam', 'CAM.Example.test')];
  const n = await ouvrirNav('https://192.0.2.10/login');
  menu();
  out.push('host ' + shown());
  all.click();
  out.push('all ' + shown());
  menu();
  out.push('reopened ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'https://192.0.2.10:8443/' } }) });
  menu();
  out.push('port ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'https://[2001:db8::1]:5001/' } }) });
  menu();
  out.push('v6 ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'https://[2001:db8::1]/' } }) });
  menu();
  out.push('v6 other port ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'http://192.0.2.99/' } }) });
  menu();
  out.push('none attached ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'http://cam.example.TEST/' } }) });
  menu();
  out.push('name ' + shown());
  n.fire('message', { data: JSON.stringify({ state: { url: 'http://192.0.2.119/camera/index.html', auth: 'http://192.0.2.119', realm: 'AXIS' } }) });
  menu();
  out.push('auth none attached ' + shown());
  all.click();
  out.push('auth all ' + shown());`,
		"host Pare-feu +all",
		"all Pare-feu,Switch,NAS,Admin,Web,Cam",
		"reopened Pare-feu +all",
		"port Pare-feu,Web +all",
		"v6 NAS +all",
		"v6 other port  +all",
		"none attached  +all",
		"name Cam +all",
		"auth none attached  +all",
		"auth all Pare-feu,Switch,NAS,Admin,Web,Cam",
	)
}

// TestWebHTTPAuth: a page that asks for an HTTP authentication puts the
// credentials forward, its origin and realm as their title; the
// confirmation names that origin, the request goes to /web/auth; the
// menu shows the credentials of that origin's host.
func TestWebHTTPAuth(t *testing.T) {
	runWeb(t, openNav+`
  credentials.dataset.confirm = 'Type “%s” into %s?';
  credentials.dataset.authDone = 'sent';
  creds.items = [cred('1', 'Pare-feu', '192.0.2.10'), cred('2', 'Transmission', '192.0.2.30')];
  const n = await ouvrirNav('http://192.0.2.10/');
  out.push('plain pri:' + summary.classList.contains('pri') + ' title:' + summary.title);
  out.push('myself hidden:' + myself.hidden);
  n.fire('message', { data: JSON.stringify({ state: { url: 'http://192.0.2.30:9091/transmission/web/', auth: 'http://192.0.2.30:9091', realm: 'Transmission' } }) });
  out.push('asked pri:' + summary.classList.contains('pri') + ' title:' + summary.title + ' myself hidden:' + myself.hidden);
  menu();
  out.push('menu ' + shown());
  // Closed (Escape): nothing released.
  credentials.open = false;
  credentials.fire('toggle');
  out.push('closed sent:' + n.sent.filter((o) => o === 'auth-release').length);
  menu();
  myself.click();
  out.push('myself sent:' + n.sent.filter((o) => o === 'auth-release').length + ' open:' + credentials.open);
  menu();
  let sent = '';
  ctx.window.RelaisElevation.fetch = (u, o) => {
    const p = new URLSearchParams(o.body);
    sent = u + ' credential=' + p.get('credential') + ' origin=' + p.get('origin');
    return Promise.resolve({ json: () => Promise.resolve({ fill: 'done' }) });
  };
  question.textContent = '';
  question.kids = [];
  creds.fire('click', { target: { closest: () => creds.items[1] } });
  out.push(text(question));
  dialog.returnValue = 'oui';
  dialog.fire('close');
  await tick();
  out.push(sent + ' etat:' + etat.textContent);
  n.fire('message', { data: JSON.stringify({ state: { url: 'http://192.0.2.30:9091/transmission/web/' } }) });
  out.push('signed in pri:' + summary.classList.contains('pri') + ' title:' + summary.title + ' myself hidden:' + myself.hidden);`,
		"plain pri:false title:",
		"myself hidden:true",
		"asked pri:true title:http://192.0.2.30:9091 · Transmission myself hidden:false",
		"menu Transmission +all",
		"closed sent:0",
		"myself sent:1 open:false",
		"Type “Transmission” into http://192.0.2.30:9091?",
		"/devices/1/web/auth credential=2 origin=http://192.0.2.30:9091 etat:sent",
		"signed in pri:false title: myself hidden:true",
	)
}
