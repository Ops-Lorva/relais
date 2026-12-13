package statique

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bancElevation loads elevation.js into node with a fetch that records
// the requests: GET /auth/elevate/state returns {"libre": arg.libre}, POST
// /auth/elevate a token, GET /auth/elevate a page without a dialog (the
// revalidation fails, which we count as "dialog opened"). Ten obtenir()
// in a row, like ten terminal openings.
const bancElevation = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const arg = JSON.parse(process.argv[2]);
const requetes = [], stockage = {};
function reponse(code, corps) {
  return { ok: code < 400, status: code, json: () => Promise.resolve(corps), text: () => Promise.resolve(''), clone() { return this; } };
}
const ctx = vm.createContext({
  window: { fetch(u, o) {
    const m = (o && o.method) || 'GET';
    requetes.push(m + ' ' + u);
    if (u === '/auth/elevate/state') return Promise.resolve(reponse(200, { libre: !!arg.libre }));
    if (m === 'POST') return Promise.resolve(arg.libre ? reponse(200, { jeton: 'j', expire: Date.now() / 1000 + 900 }) : reponse(403, { elevation: 'code' }));
    return Promise.resolve(reponse(200, {}));
  } },
  document: { addEventListener() {} },
  sessionStorage: { getItem: k => stockage[k] || null, setItem(k, v) { stockage[k] = v; }, removeItem(k) { delete stockage[k]; } },
  DOMParser: class { parseFromString() { return { querySelector: () => null }; } },
  Promise, JSON, Date, Object, Headers: class {}, URLSearchParams
});
vm.runInContext(src, ctx);
const E = ctx.window.RelaisElevation;
let jetons = 0, boites = 0;
(async () => {
  for (let i = 0; i < 10; i++) {
    try { await E.obtenir(); jetons++; } catch (e) { boites++; }
  }
  console.log(JSON.stringify({ requetes, jetons, boites }));
})();
`

func lancerElevation(t *testing.T, libre bool) (res struct {
	Requetes []string `json:"requetes"`
	Jetons   int      `json:"jetons"`
	Boites   int      `json:"boites"`
}) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/elevation.js")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "elevation.js")
	if err := os.WriteFile(f, js, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(map[string]bool{"libre": libre})
	sortie, err := exec.Command(node, "-e", bancElevation, "--", f, string(a)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if err := json.Unmarshal(sortie, &res); err != nil {
		t.Fatalf("sortie illisible (%v) : %s", err, sortie)
	}
	return res
}

// TestElevationSansSondage: ten openings without a token of a TOTP session
// never post /auth/elevate without a code (403 then 429, input quota
// used up): the dialog opens directly.
func TestElevationSansSondage(t *testing.T) {
	r := lancerElevation(t, false)
	for _, q := range r.Requetes {
		if q == "POST /auth/elevate" {
			t.Fatalf("POST /auth/elevate sans code : %v", r.Requetes)
		}
	}
	if r.Boites != 10 {
		t.Fatalf("%d boîtes sur 10 : %v", r.Boites, r.Requetes)
	}
}

// TestElevationPasskeySansBoite: a passkey session obtains its token
// without a dialog, once, then keeps it for the tab.
func TestElevationPasskeySansBoite(t *testing.T) {
	r := lancerElevation(t, true)
	if r.Jetons != 10 || r.Boites != 0 {
		t.Fatalf("jetons %d boîtes %d : %v", r.Jetons, r.Boites, r.Requetes)
	}
	n := 0
	for _, q := range r.Requetes {
		if q == "POST /auth/elevate" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d POST /auth/elevate : %v", n, r.Requetes)
	}
}

// bancBoite opens the revalidation dialog (TOTP session without a token)
// with a reduced DOM: the dialog receives the "elevation" class (opaque
// theme background, veil), the code field takes the focus, Escape closes
// and rejects.
const bancBoite = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const res = { focus: false, classe: '', styleFond: '', ferme: false, rejete: false, modal: false };
function el(tag) {
  const e = { tag, ecoute: {}, enfants: [], style: {}, classList: { add(c) { res.classe += c + ' '; } }, className: '',
    addEventListener(t, f) { (this.ecoute[t] = this.ecoute[t] || []).push(f); },
    appendChild(n) { this.enfants.push(n); return n; }, querySelector(s) { return this.trouver(s); },
    trouver(s) { for (const n of this.enfants) { if (n.sel === s) return n; const r = n.trouver && n.trouver(s); if (r) return r; } return null; },
    showModal() { res.modal = true; }, close() { res.ferme = true; }, remove() {} };
  return e;
}
const champ = Object.assign(el('input'), { sel: 'input[name="code"]', focus() { res.focus = true; } });
const form = Object.assign(el('form'), { sel: 'form[data-elevation-code]' });
form.enfants.push(champ);
const boite = Object.assign(el('div'), { sel: '[data-elevation-boite]' });
boite.enfants.push(form);
let dialogue = null;
const ctx = vm.createContext({
  window: { fetch(u, o) {
    if (u === '/auth/elevate/state') return Promise.resolve({ ok: true, json: () => Promise.resolve({ libre: false }) });
    return Promise.resolve({ ok: true, text: () => Promise.resolve('<html>') });
  } },
  document: { addEventListener() {}, createElement(t) { const d = el(t); if (t === 'dialog') dialogue = d; return d; },
    importNode: n => n, body: { appendChild() {} } },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  DOMParser: class { parseFromString() { return { querySelector: () => boite }; } },
  Promise, JSON, Date, Object, Headers: class {}, URLSearchParams
});
vm.runInContext(src, ctx);
ctx.window.RelaisElevation.obtenir().then(() => {}, () => { res.rejete = true; });
setTimeout(() => {
  res.styleFond = dialogue && dialogue.style.background || '';
  const ev = { key: 'Escape', defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  (dialogue.ecoute.cancel || []).forEach(f => f(ev));
  setTimeout(() => console.log(JSON.stringify(res)), 10);
}, 20);
`

// TestBoiteElevationLisible: the dialog takes the theme's opaque
// background (no transparent background set inline), the focus goes to
// the code field, Escape closes the dialog and cancels.
func TestBoiteElevationLisible(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, _ := FS.ReadFile("static/js/elevation.js")
	f := filepath.Join(t.TempDir(), "elevation.js")
	if err := os.WriteFile(f, js, 0o600); err != nil {
		t.Fatal(err)
	}
	sortie, err := exec.Command(node, "-e", bancBoite, "--", f).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	var r struct {
		Focus, Ferme, Rejete, Modal bool
		Classe, StyleFond           string
	}
	if err := json.Unmarshal(sortie, &r); err != nil {
		t.Fatalf("%v : %s", err, sortie)
	}
	if !r.Modal || r.StyleFond != "" || !strings.Contains(r.Classe+" ", "elevation ") {
		t.Fatalf("dialog : %+v", r)
	}
	if !r.Focus {
		t.Fatal("champ du code sans focus")
	}
	if !r.Ferme || !r.Rejete {
		t.Fatalf("Échap : %+v", r)
	}
	css, _ := FS.ReadFile("static/relais.css")
	for _, regle := range []string{"dialog.elevation::backdrop{", "dialog.elevation .box{"} {
		i := strings.Index(string(css), regle)
		if i < 0 {
			t.Fatalf("règle %q absente", regle)
		}
		if corps := string(css[i:]); !strings.Contains(corps[:strings.Index(corps, "}")], "background:") {
			t.Fatalf("règle %q sans fond", regle)
		}
	}
	if i := strings.Index(string(css), "dialog.elevation .box{"); !strings.Contains(string(css[i:i+200]), "var(--paper)") {
		t.Fatal("boîte sans fond du thème")
	}
}

// bancStricte: confirmation switched off (state libre, token without a
// code), an account security action refuses that token with
// {"elevation":"requise","stricte":true}: RelaisElevation.fetch opens the
// revalidation dialog (GET /auth/elevate) instead of drawing another
// code-less token.
const bancStricte = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const requetes = [], stockage = {};
function reponse(code, corps) {
  return { ok: code < 400, status: code, json: () => Promise.resolve(corps), text: () => Promise.resolve(''), clone() { return this; } };
}
const ctx = vm.createContext({
  window: { fetch(u, o) {
    const m = (o && o.method) || 'GET';
    requetes.push(m + ' ' + u);
    if (u === '/auth/elevate/state') return Promise.resolve(reponse(200, { libre: true }));
    if (u === '/auth/elevate' && m === 'POST') return Promise.resolve(reponse(200, { jeton: 'libre', expire: Date.now() / 1000 + 900 }));
    if (u === '/securite') return Promise.resolve(reponse(403, { elevation: 'requise', stricte: true }));
    return Promise.resolve(reponse(200, {}));
  } },
  document: { addEventListener() {} },
  sessionStorage: { getItem: k => stockage[k] || null, setItem(k, v) { stockage[k] = v; }, removeItem(k) { delete stockage[k]; } },
  DOMParser: class { parseFromString() { return { querySelector: () => null }; } },
  Promise, JSON, Date, Object, Headers: class { set() {} }, URLSearchParams
});
vm.runInContext(src, ctx);
const E = ctx.window.RelaisElevation;
(async () => {
  await E.obtenir();
  let boite = false;
  try { await E.fetch('/securite', { method: 'POST' }); } catch (e) { boite = true; }
  console.log(JSON.stringify({ requetes, boite }));
})();
`

func TestElevationStricteOuvreLaBoite(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, _ := FS.ReadFile("static/js/elevation.js")
	f := filepath.Join(t.TempDir(), "elevation.js")
	if err := os.WriteFile(f, js, 0o600); err != nil {
		t.Fatal(err)
	}
	sortie, err := exec.Command(node, "-e", bancStricte, "--", f).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	var r struct {
		Requetes []string `json:"requetes"`
		Boite    bool     `json:"boite"`
	}
	if err := json.Unmarshal(sortie, &r); err != nil {
		t.Fatalf("%v : %s", err, sortie)
	}
	apres := strings.Join(r.Requetes, " | ")
	apres = apres[strings.Index(apres, "POST /securite"):]
	if !r.Boite || !strings.Contains(apres, "GET /auth/elevate") || strings.Contains(apres, "POST /auth/elevate") {
		t.Fatalf("boîte %v : %v", r.Boite, r.Requetes)
	}
}
