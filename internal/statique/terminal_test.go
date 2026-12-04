package statique

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// banc charge terminal.js dans node, avec un xterm et un DOM réduits au
// strict nécessaire : il rend, pour chaque keydown donné, ce que le
// gestionnaire de touches de terminal.js a dit à xterm (true : xterm la
// traite lui-même) et ce qu'il a tapé par term.input.
const banc = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const evenements = JSON.parse(process.argv[2]);
let gestionnaire = null, entrees = [], pret = null;
class Terminal {
  constructor(o) { this.options = o; this.cols = 80; this.rows = 24; }
  loadAddon() {} open() {} reset() {} focus() {} write() {}
  onData() {} onBinary() {} onResize() {}
  attachCustomKeyEventHandler(f) { gestionnaire = f; }
  input(d, user) { entrees.push(d); }
}
function noeud() {
  return { dataset: { type: 'shell', boitier: '1' }, style: {}, hidden: false, clientHeight: 400,
    classList: { contains: () => false }, appendChild() {}, querySelector() { return null; },
    addEventListener() {}, getBoundingClientRect() { return { top: 0 }; } };
}
const el = noeud();
const document = {
  addEventListener(t, f) { if (t === 'DOMContentLoaded') pret = f; },
  querySelectorAll() { return [el]; }, createElement: noeud, documentElement: {}
};
const fenetre = { innerHeight: 900, addEventListener() {} };
const ctx = vm.createContext({ document, window: fenetre, Terminal, FitAddon: { FitAddon: class { fit() {} } },
  TextEncoder, Promise, location: { protocol: 'https:', host: 'h' },
  getComputedStyle: () => ({ getPropertyValue: () => '', paddingTop: '0', paddingBottom: '0' }),
  MutationObserver: class { observe() {} }, ResizeObserver: class { observe() {} },
  WebSocket: class { constructor() { this.readyState = 0; } send() {} close() {} } });
vm.runInContext(src, ctx);
pret();
const res = evenements.map(e => {
  entrees = [];
  let annule = false;
  const ev = Object.assign({ type: 'keydown', key: '', code: '', keyCode: 0, ctrlKey: false, altKey: false,
    shiftKey: false, metaKey: false }, e, { preventDefault() { annule = true; }, stopPropagation() {} });
  const r = gestionnaire ? gestionnaire(ev) : true;
  return { xterm: r !== false, tape: entrees.join(''), annule };
});
console.log(JSON.stringify(res));
`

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

type reponse struct {
	Xterm  bool   `json:"xterm"`
	Tape   string `json:"tape"`
	Annule bool   `json:"annule"`
}

// TestTerminalTouchesCtrl : Ctrl+lettre envoie l'octet de contrôle tiré de
// la touche (key, à défaut code), pas de keyCode : Safari donne keyCode 13
// pour Ctrl+C (0x03 y est la touche Entrée du pavé) et 0 pour Ctrl+O ou
// Ctrl+X, qu'xterm.js transformait en Entrée ou en rien. Le reste du
// clavier reste à xterm.
func TestTerminalTouchesCtrl(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/terminal.js")
	if err != nil {
		t.Fatal(err)
	}
	fichier := filepath.Join(t.TempDir(), "terminal.js")
	if err := os.WriteFile(fichier, js, 0o600); err != nil {
		t.Fatal(err)
	}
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
	arg, _ := json.Marshal(evenements)
	sortie, err := exec.Command(node, "-e", banc, "--", fichier, string(arg)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	var res []reponse
	if err := json.Unmarshal(sortie, &res); err != nil || len(res) != len(cas) {
		t.Fatalf("sortie de node illisible (%v) : %s", err, sortie)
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
