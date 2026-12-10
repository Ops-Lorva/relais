package statique

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// banc loads a script of static/js into node, with xterm, the DOM and the
// window reduced to the bare minimum, then plays the given scenario. A
// .term (el) follows its bar in a .main parent (padding-bottom 40px, gap
// 15px); el starts 107px from the top of a 900px window. The scenario
// reads the JSON argument in arg and writes its result as JSON.
const banc = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const arg = JSON.parse(process.argv[2]);
let gestionnaire = null, entrees = [], pret = null, ajustements = 0, ouvert = false, policeChargee = null;
const ecouteurs = {}, observes = [], sockets = [], elements = {}, crees = [], fenetreSockets = [];
let haut = 107;
class Terminal {
  constructor(o) { this.options = o; this.cols = 80; this.rows = 24; }
  loadAddon() {} open() { ouvert = true; } reset() {} focus() {} write() {} resize() {}
  onData() {} onBinary() {} onResize() {}
  attachCustomKeyEventHandler(f) { gestionnaire = f; }
  input(d, user) { entrees.push(d); }
}
function noeud(apres) {
  return { dataset: Object.assign({ type: 'shell', boitier: '1' }, arg.dataset || {}), style: {}, hidden: false, offsetHeight: 0,
    get clientHeight() { return parseFloat(this.style.height) || 230; },
    classList: { contains: () => false }, appendChild() {}, querySelector(s) { return elements[s] || null; },
    getAttribute() { return '/cast'; }, addEventListener(t, f) { (this.ecoute = this.ecoute || {})[t] = f; }, nextElementSibling: apres || null,
    getBoundingClientRect() { return { top: haut }; } };
}
(arg.elements || []).forEach(s => { elements[s] = Object.assign(noeud(), { value: arg.valeur || '' }); });
const suivants = (arg.suivants || []).reduceRight((n, h) => Object.assign(noeud(n), { offsetHeight: h }), null);
const el = noeud(suivants);
el.parentNode = Object.assign(noeud(), { querySelector() { return null; }, padding: true });
if (arg.ancetres) {
  // .term dans .termmain (sans marge) dans .termwrap, dans main.page qui
  // porte la marge basse : la mise en page réelle.
  const page = Object.assign(noeud(), { padding: true, rowGap0: true });
  const wrap = Object.assign(noeud(), { zero: true, parentNode: page });
  el.parentNode = Object.assign(noeud(), { querySelector() { return null; }, zero: true, parentNode: wrap });
}
const document = {
  addEventListener(t, f) { if (t === 'DOMContentLoaded') pret = f; },
  querySelectorAll() { return [el]; }, createElement: () => { const n = noeud(); crees.push(n); return n; }, documentElement: {}
};
if (arg.police) document.fonts = { load(f) { return new Promise(ok => { policeChargee = () => ok([f]); }); } };
const fenetre = { innerHeight: 900, scrollY: 0, addEventListener(t, f) { (ecouteurs[t] = ecouteurs[t] || []).push(f); } };
const ctx = vm.createContext({ document, window: fenetre, Terminal, FitAddon: { FitAddon: class { fit() { ajustements++; } } },
  TextEncoder, Promise, location: { protocol: 'https:', host: 'h' },
  getComputedStyle: n => n && n.zero ? { getPropertyValue: () => '', paddingTop: '0px', paddingBottom: '0px', rowGap: 'normal' }
    : n && n.padding ? { getPropertyValue: () => '', paddingTop: '20px', paddingBottom: '40px', rowGap: '15px' }
    : { getPropertyValue: () => '', paddingTop: '12px', paddingBottom: '12px', rowGap: 'normal' },
  MutationObserver: class { observe() {} }, ResizeObserver: class { constructor(f) { this.f = f; } observe(n) { observes.push([n, this.f]); } },
  fetch: () => new Promise(() => {}), performance: { now: () => 0 },
  WebSocket: class { constructor(u, p) { this.readyState = 0; sockets.push([u, p || null]); fenetreSockets.push(this); } send() {} close() {} } });
fenetre.ResizeObserver = ctx.ResizeObserver;
vm.runInContext(src, ctx);
if (pret) pret();
`

// lancerBanc plays scenario after banc on script nom of static/js and
// decodes its output into res. Without node, the test is skipped.
func lancerBanc(t *testing.T, nom, scenario string, arg, res any) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/" + nom)
	if err != nil {
		t.Fatal(err)
	}
	fichier := filepath.Join(t.TempDir(), nom)
	if err := os.WriteFile(fichier, js, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(arg)
	sortie, err := exec.Command(node, "-e", banc+scenario, "--", fichier, string(a)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if err := json.Unmarshal(sortie, res); err != nil {
		t.Fatalf("sortie de node illisible (%v) : %s", err, sortie)
	}
}

type touche struct {
	Type    string `json:"type,omitempty"`
	Key     string `json:"key"`
	Code    string `json:"code"`
	KeyCode int    `json:"keyCode"`
	Ctrl    bool   `json:"ctrlKey"`
	Alt     bool   `json:"altKey,omitempty"`
	Shift   bool   `json:"shiftKey,omitempty"`
	Meta    bool   `json:"metaKey,omitempty"`
}

// TestTerminalTouchesCtrl: Ctrl+letter sends the control byte drawn from
// the key (key, failing that code), not from keyCode: Safari gives keyCode
// 13 for Ctrl+C (0x03 there is the keypad Enter key) and 0 for Ctrl+O or
// Ctrl+X, which xterm.js turned into Enter or nothing. The rest of the
// keyboard stays with xterm.
func TestTerminalTouchesCtrl(t *testing.T) {
	cas := []struct {
		nom    string
		touche touche
		xterm  bool
		tape   string
	}{
		{"Ctrl+C Safari (keyCode 13)", touche{Key: "c", Code: "KeyC", KeyCode: 13, Ctrl: true}, false, "\x03"},
		{"Ctrl+O Safari (keyCode 0)", touche{Key: "o", Code: "KeyO", Ctrl: true}, false, "\x0f"},
		{"Ctrl+X Safari (keyCode 0)", touche{Key: "x", Code: "KeyX", Ctrl: true}, false, "\x18"},
		{"Ctrl+C ordinaire", touche{Key: "c", Code: "KeyC", KeyCode: 67, Ctrl: true}, false, "\x03"},
		{"Ctrl+C verrou maj", touche{Key: "C", Code: "KeyC", KeyCode: 67, Ctrl: true}, false, "\x03"},
		{"Ctrl+A AZERTY (touche Q)", touche{Key: "a", Code: "KeyQ", KeyCode: 65, Ctrl: true}, false, "\x01"},
		{"Ctrl+C sans lettre latine", touche{Key: "с", Code: "KeyC", KeyCode: 67, Ctrl: true}, false, "\x03"},
		{"Ctrl+[", touche{Key: "[", Code: "BracketLeft", KeyCode: 219, Ctrl: true}, false, "\x1b"},
		{"Ctrl+]", touche{Key: "]", Code: "BracketRight", Ctrl: true}, false, "\x1d"},
		{"Ctrl+Espace", touche{Key: " ", Code: "Space", KeyCode: 32, Ctrl: true}, false, "\x00"},
		{"lettre seule", touche{Key: "c", Code: "KeyC", KeyCode: 67}, true, ""},
		{"Ctrl+Maj+C", touche{Key: "C", Code: "KeyC", KeyCode: 67, Ctrl: true, Shift: true}, true, ""},
		{"Ctrl+Alt+C", touche{Key: "c", Code: "KeyC", KeyCode: 67, Ctrl: true, Alt: true}, true, ""},
		{"Cmd+C (copie)", touche{Key: "c", Code: "KeyC", KeyCode: 67, Ctrl: false, Meta: true}, true, ""},
		{"Ctrl+flèche", touche{Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38, Ctrl: true}, true, ""},
		{"Ctrl+C keyup", touche{Type: "keyup", Key: "c", Code: "KeyC", KeyCode: 67, Ctrl: true}, true, ""},
	}
	var evenements []touche
	for _, c := range cas {
		evenements = append(evenements, c.touche)
	}
	var res []struct {
		Xterm  bool   `json:"xterm"`
		Tape   string `json:"tape"`
		Annule bool   `json:"annule"`
	}
	lancerBanc(t, "terminal.js", `
console.log(JSON.stringify(arg.map(e => {
  entrees = [];
  let annule = false;
  const ev = Object.assign({ type: 'keydown', key: '', code: '', keyCode: 0, ctrlKey: false, altKey: false,
    shiftKey: false, metaKey: false }, e, { preventDefault() { annule = true; }, stopPropagation() {} });
  const r = gestionnaire ? gestionnaire(ev) : true;
  return { xterm: r !== false, tape: entrees.join(''), annule };
})));`, evenements, &res)
	if len(res) != len(cas) {
		t.Fatalf("%d réponses pour %d touches", len(res), len(cas))
	}
	for i, c := range cas {
		r := res[i]
		if r.Xterm != c.xterm || r.Tape != c.tape {
			t.Errorf("%s : xterm=%v tapé %q, attendu xterm=%v tapé %q", c.nom, r.Xterm, r.Tape, c.xterm, c.tape)
		}
		if !c.xterm && !r.Annule {
			t.Errorf("%s : keydown non annulé, le navigateur l'interpréterait aussi", c.nom)
		}
	}
}

// hauteurs: height of .term at opening, then after a window resized to
// 600px, and number of fits at that resize.
type hauteurs struct {
	Ouverture string `json:"ouverture"`
	Reduite   string `json:"reduite"`
	Fits      int    `json:"fits"`
}

const scenarioHauteur = `
const h0 = el.style.height, f0 = ajustements;
fenetre.innerHeight = 600;
(ecouteurs.resize || []).forEach(f => f());
console.log(JSON.stringify({ ouverture: h0, reduite: el.style.height, fits: ajustements - f0 }));`

// TestTerminalTailleParLaFeuille: the terminal's height comes from the
// style sheet from the first render (relais.css), never from terminal.js,
// which would change it afterwards; a resize of the window or of .term
// gives a new fit (size sent to the pty).
func TestTerminalTailleParLaFeuille(t *testing.T) {
	var r struct {
		Hauteur        string `json:"hauteur"`
		Fenetre, Cadre int
	}
	lancerBanc(t, "terminal.js", `
const f0 = ajustements;
fenetre.innerHeight = 600;
(ecouteurs.resize || []).forEach(f => f());
const f1 = ajustements;
observes.filter(o => o[0] === el).forEach(o => o[1]());
console.log(JSON.stringify({ hauteur: el.style.height || '', Fenetre: f1 - f0, Cadre: ajustements - f1 }));`, map[string]any{}, &r)
	if r.Hauteur != "" || r.Fenetre < 1 || r.Cadre < 1 {
		t.Errorf("%+v : attendu aucune hauteur posée, un fit par redimensionnement", r)
	}
}

// TestRelectureTailleParLaFeuille: like the terminal, the replay's height
// comes from the style sheet from the first render, never from
// relecture.js (the frame no longer grows afterwards).
func TestRelectureTailleParLaFeuille(t *testing.T) {
	var r hauteurs
	lancerBanc(t, "relecture.js", scenarioHauteur, map[string]any{"suivants": []int{28, 38}}, &r)
	if r.Ouverture != "" || r.Reduite != "" {
		t.Errorf("hauteurs %+v, aucune attendue", r)
	}
}

// TestTerminalAttendLaPolice: xterm opens, measures its cells and gives
// its size once JetBrains Mono is loaded, not on the fallback font.
func TestTerminalAttendLaPolice(t *testing.T) {
	var r struct {
		Avant bool `json:"avant"`
		Apres bool `json:"apres"`
		Fits  int  `json:"fits"`
	}
	lancerBanc(t, "terminal.js", `
const avant = ouvert, f0 = ajustements;
policeChargee();
setTimeout(() => console.log(JSON.stringify({ avant, apres: ouvert, fits: ajustements - f0 })), 10);`, map[string]any{"police": true}, &r)
	if r.Avant || !r.Apres || r.Fits < 1 {
		t.Errorf("ouverture %+v : attendu fermé avant la police, ouvert et ajusté après", r)
	}
}

// TestTerminalSSHAuClic: an SSH address only opens on clicking
// "Se connecter", with the chosen credential, address and credential
// encoded; during the session, the choice is frozen and the button
// hidden.
func TestTerminalSSHAuClic(t *testing.T) {
	var r struct {
		Avant   int    `json:"avant"`
		Visible bool   `json:"visible"`
		URL     string `json:"url"`
		Fige    bool   `json:"fige"`
		Cache   bool   `json:"cache"`
	}
	lancerBanc(t, "terminal.js", `
const ouvrir = elements['[data-action="ouvrir"]'], choix = elements['[data-identifiant]'];
setTimeout(() => {
  const avant = sockets.length, visible = !ouvrir.hidden;
  ouvrir.ecoute.click();
  setTimeout(() => console.log(JSON.stringify({ avant, visible, url: sockets.length ? sockets[0][0] : '', fige: !!choix.disabled, cache: ouvrir.hidden })), 10);
}, 10);`, map[string]any{"dataset": map[string]string{"type": "", "ssh": "192.0.2.10"},
		"elements": []string{"[data-identifiant]", `[data-action="ouvrir"]`}, "valeur": "7&x=1"}, &r)
	if r.Avant != 0 || !r.Visible {
		t.Errorf("ouvert sans clic : %+v", r)
	}
	if r.URL != "wss://h/ws/terminal?device=1&type=ssh&address=192.0.2.10&credential=7%26x%3D1&cols=80&rows=24" || !r.Fige || !r.Cache {
		t.Errorf("au clic : %+v", r)
	}
}

// TestTerminalJamaisOuvert: revalidation cancelled before any opening: no
// "Session fermée", a "Se connecter" button; a session opened then ended
// shows "Session fermée" and "Reconnecter".
func TestTerminalJamaisOuvert(t *testing.T) {
	var r struct {
		Etat, Bouton       string
		Visible            bool
		EtatFin, BoutonFin string
	}
	lancerBanc(t, "terminal.js", `
let refuser = true;
fenetre.RelaisElevation = { obtenir: () => refuser ? Promise.reject(new Error('annule')) : Promise.resolve('j') };
const etat = elements['[data-etat]'];
setTimeout(() => {
  const b = crees.find(n => n.className === 'btn');
  const res = { Etat: etat.textContent || '', Bouton: b ? b.textContent : '', Visible: b ? !b.hidden : false };
  refuser = false;
  b.ecoute.click();
  setTimeout(() => {
    const s = sockets.length;
    const ws = fenetreSockets[fenetreSockets.length - 1];
    ws.onclose();
    res.EtatFin = etat.textContent || '';
    res.BoutonFin = b.textContent;
    console.log(JSON.stringify(res));
  }, 10);
}, 10);`, map[string]any{"elements": []string{"[data-etat]"},
		"dataset": map[string]string{"type": "shell", "reconnect": "Reconnecter", "closed": "Session fermée", "connect": "Se connecter"}}, &r)
	if r.Etat != "" || r.Bouton != "Se connecter" || !r.Visible {
		t.Errorf("jamais ouverte : %+v", r)
	}
	if r.EtatFin != "Session fermée" || r.BoutonFin != "Reconnecter" {
		t.Errorf("après une session : %+v", r)
	}
}

// TestTerminalFocusApresElevation: the "Confirmer votre identité" dialog
// keeps the focus until it closes; the session open, the terminal takes
// it back, otherwise typing goes into the page and the screen stays silent
// (SSH, shell and console).
func TestTerminalFocusApresElevation(t *testing.T) {
	for _, c := range []struct {
		nom     string
		dataset map[string]string
	}{
		{"ssh", map[string]string{"type": "", "ssh": "192.0.2.10"}},
		{"shell", map[string]string{"type": "shell"}},
		{"console", map[string]string{"type": "", "port": "ttyUSB0"}},
	} {
		t.Run(c.nom, func(t *testing.T) {
			var r struct {
				Avant, Apres, Sockets int
			}
			lancerBanc(t, "terminal.js", `
let focus = 0, valider = null;
Terminal.prototype.focus = function () { focus++; };
fenetre.RelaisElevation = { obtenir: () => new Promise(ok => { valider = ok; }) };
setTimeout(() => {
  const ouvrir = elements['[data-action="ouvrir"]'];
  if (arg.dataset.ssh) ouvrir.ecoute.click();
  setTimeout(() => {
    const avant = focus;
    valider('jeton');
    setTimeout(() => console.log(JSON.stringify({ Avant: avant, Apres: focus, Sockets: sockets.length })), 10);
  }, 10);
}, 10);`, map[string]any{"dataset": c.dataset, "elements": []string{"[data-identifiant]", `[data-action="ouvrir"]`}}, &r)
			if r.Sockets != 1 {
				t.Fatalf("session non ouverte : %+v", r)
			}
			if r.Apres <= r.Avant {
				t.Errorf("terminal sans focus après la revalidation : %+v", r)
			}
		})
	}
}

// TestTerminalBarreRendueParLeHub: the bar arrives from the hub in the
// state the connection will give (Rendre and Break, "Vous avez la main");
// terminal.js does not touch it before the room's state, which confirms it
// without moving anything. Revalidation refused: no more session buttons.
func TestTerminalBarreRendueParLeHub(t *testing.T) {
	var r struct {
		Depart, Connecte, Refus []bool
		EtatDepart, Etat        string
	}
	lancerBanc(t, "terminal.js", `
let refuser = false;
fenetre.RelaisElevation = { obtenir: () => refuser ? Promise.reject(new Error('annule')) : Promise.resolve('j') };
const b = ['[data-action="main"]', '[data-action="rendre"]', '[data-action="break"]'].map(s => elements[s]);
const etat = elements['[data-etat]'];
const vus = () => b.map(x => !x.hidden);
setTimeout(() => {
  const res = { Depart: vus(), EtatDepart: etat.textContent };
  const ws = fenetreSockets[0];
  ws.onmessage({ data: JSON.stringify({ t: 'etat', moi: true, texte: 'Vous avez la main' }) });
  res.Connecte = vus(); res.Etat = etat.textContent;
  ws.onclose();
  refuser = true;
  crees.find(n => n.className === 'btn').ecoute.click();
  setTimeout(() => { res.Refus = vus(); console.log(JSON.stringify(res)); }, 10);
}, 10);
b[0].hidden = true; etat.textContent = 'Vous avez la main';`, map[string]any{
		"elements": []string{"[data-etat]", `[data-action="main"]`, `[data-action="rendre"]`, `[data-action="break"]`},
		"dataset":  map[string]string{"type": "", "port": "console1"}}, &r)
	attendu := []bool{false, true, true}
	for _, c := range []struct {
		nom string
		v   []bool
	}{{"au départ", r.Depart}, {"connecté", r.Connecte}} {
		if len(c.v) != 3 || c.v[0] != attendu[0] || c.v[1] != attendu[1] || c.v[2] != attendu[2] {
			t.Errorf("%s : %v, %v attendu", c.nom, c.v, attendu)
		}
	}
	if r.EtatDepart != "Vous avez la main" || r.Etat != "Vous avez la main" {
		t.Errorf("état %q puis %q", r.EtatDepart, r.Etat)
	}
	if len(r.Refus) != 3 || r.Refus[0] || r.Refus[1] || r.Refus[2] {
		t.Errorf("revalidation refusée : %v", r.Refus)
	}
}
