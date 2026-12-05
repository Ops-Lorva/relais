package statique

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bancActions joue terminal-actions.js dans node : une ligne de résultat
// [data-suivi] suit le flux de l'exécution ; à « fin », la ligne est
// remplacée par celle de la page relue (même adresse), sans recharger la
// page (le terminal reste ouvert).
const bancActions = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
let sources = [], remplace = null, relue = null;
const ligne = { dataset: { suivi: process.argv[2] }, getAttribute: () => process.argv[2],
  replaceWith(n) { remplace = n; } };
const neuve = { dataset: {}, getAttribute: () => null, id: 'neuve' };
class EventSource {
  constructor(u) { this.url = u; this.ecouteurs = {}; sources.push(this); }
  addEventListener(t, f) { this.ecouteurs[t] = f; }
  close() { this.ferme = true; }
}
class DOMParser { parseFromString(t) { relue = t; return { querySelector: s => s === '.result' ? neuve : null }; } }
const document = { querySelectorAll: s => s === '.result[data-suivi]' ? [ligne] : [], readyState: 'complete', addEventListener() {} };
const ctx = vm.createContext({ document, window: {}, EventSource, DOMParser, location: { href: '/devices/1/terminal?c=console1&exec=h-1' },
  fetch: u => Promise.resolve({ ok: true, url: u, text: () => Promise.resolve('<div class="result">fini</div>') }) });
vm.runInContext(src, ctx);
const s = sources[0];
const avant = remplace;
if (s) s.ecouteurs.fin({ data: 'fin' });
setTimeout(() => console.log(JSON.stringify({ url: s ? s.url : '', ferme: !!(s && s.ferme), avant: avant !== null, remplace: remplace === neuve, relue })), 20);
`

// TestActionsSuiviDuResultat : la ligne de résultat suit son exécution et
// se met à jour à la fin ; une adresse hors du hub n'est jamais suivie.
func TestActionsSuiviDuResultat(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/terminal-actions.js")
	if err != nil {
		t.Fatal(err)
	}
	fichier := filepath.Join(t.TempDir(), "terminal-actions.js")
	if err := os.WriteFile(fichier, js, 0o600); err != nil {
		t.Fatal(err)
	}
	sortie, err := exec.Command(node, "-e", bancActions, "--", fichier, "/executions/h-1/events").CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if s := string(sortie); !strings.Contains(s, `"url":"/executions/h-1/events"`) || !strings.Contains(s, `"ferme":true`) ||
		!strings.Contains(s, `"avant":false`) || !strings.Contains(s, `"remplace":true`) {
		t.Fatalf("suivi : %s", s)
	}
	sortie, _ = exec.Command(node, "-e", bancActions, "--", fichier, "//exemple.test/x").CombinedOutput()
	if !strings.Contains(string(sortie), `"url":""`) {
		t.Fatalf("adresse hors du hub suivie : %s", sortie)
	}
	if strings.Contains(string(js), "innerHTML") {
		t.Fatal("innerHTML dans terminal-actions.js")
	}
}
