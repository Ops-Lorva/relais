package executions

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

// bancExecution charge static/execution.js dans node avec un DOM réduit à
// la page d'une exécution en cours (pre[data-flux], carte Étapes) et un
// EventSource joué par le scénario ; rend le texte du pre, ligne par
// ligne, et la classe de chaque ligne.
const bancExecution = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const evenements = JSON.parse(process.argv[2]);
function texte(t) { return { nodeType: 3, textContent: t }; }
function element(tag) {
  return { tagName: tag, className: '', enfants: [], dataset: {}, scrollTop: 0, clientHeight: 0, scrollHeight: 0,
    appendChild(n) { this.enfants.push(n); return n; },
    get textContent() { return this.enfants.map(n => n.textContent).join(''); },
    set textContent(v) { this.enfants = v === '' ? [] : [texte(v)]; } };
}
const pre = element('PRE');
pre.dataset = { flux: '/executions/x/events', encours: 'En cours', erreur: 'coupé' };
const etapes = {};
['Interfaces checked', 'Box surveyed'].forEach((l, i) => {
  const dot = { className: 'dot off' }, r = { textContent: '' };
  etapes[i + 1] = { dataset: { libelle: l }, querySelector(s) { return s === '.dot' ? dot : s === '.r' ? r : null; } };
});
const carte = { querySelector(s) { const m = /data-etape="(\d+)"/.exec(s); return m ? etapes[m[1]] || null : null; } };
let pret = null, source = null;
class EventSource {
  constructor(u) { source = this; this.ecoute = {}; }
  addEventListener(t, f) { this.ecoute[t] = f; }
  close() {}
}
const document = {
  addEventListener(t, f) { if (t === 'DOMContentLoaded') pret = f; },
  getElementById(id) { return id === 'etapes' ? carte : null; },
  querySelectorAll(s) { return s === 'pre[data-flux]' ? [pre] : []; },
  createElement: element, createTextNode: texte
};
vm.runInContext(src, vm.createContext({ document, window: { location: {} }, EventSource, JSON }));
pret();
if (source.onopen) source.onopen();
for (const [t, d] of evenements) source.ecoute[t]({ data: typeof d === 'string' ? d : JSON.stringify(d) });
const lignes = [];
let cour = { texte: '', classe: '' };
for (const n of pre.enfants) {
  for (const morceau of n.textContent.split(/(\n)/)) {
    if (morceau === '\n') { lignes.push(cour); cour = { texte: '', classe: '' }; continue; }
    cour.texte += morceau;
    if (morceau && n.className) cour.classe = n.className;
  }
}
console.log(JSON.stringify(lignes));
`

type ligneJS struct {
	Texte  string `json:"texte"`
	Classe string `json:"classe"`
}

func jouerExecution(t *testing.T, evenements []any) []ligneJS {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	fichier, err := filepath.Abs(filepath.Join("static", "execution.js"))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(evenements)
	sortie, err := exec.Command(node, "-e", bancExecution, "--", fichier, string(a)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	var l []ligneJS
	if err := json.Unmarshal(sortie, &l); err != nil {
		t.Fatalf("sortie %q : %v", sortie, err)
	}
	return l
}

// TestSortieMontreLesEtapes : pendant l'exécution, chaque étape finie
// s'écrit dans la sortie à son tour, entre les lignes du script, une seule
// fois ; une étape en cours n'y écrit rien.
func TestSortieMontreLesEtapes(t *testing.T) {
	l := jouerExecution(t, []any{
		[]any{"etape", map[string]any{"etape": 1, "statut": "encours"}},
		[]any{"ligne", "scan de eth0"},
		[]any{"etape", map[string]any{"etape": 1, "statut": "ok", "message": "2 networks"}},
		[]any{"etape", map[string]any{"etape": 1, "statut": "ok", "message": "2 networks"}},
		[]any{"etape", map[string]any{"etape": 2, "statut": "ko", "message": "no route"}},
	})
	attendu := []ligneJS{{"scan de eth0", ""}, {"✓ Interfaces checked · 2 networks", "p"}, {"✗ Box surveyed · no route", "p"}}
	if len(l) != len(attendu) {
		t.Fatalf("lignes %+v", l)
	}
	for i := range attendu {
		if l[i] != attendu[i] {
			t.Errorf("ligne %d : %+v, %+v attendu", i, l[i], attendu[i])
		}
	}
}
