package statique

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestCopier: a click on [data-copier] (or one of its children) copies the
// whole value to the clipboard, then marks it "copie"; a click elsewhere
// copies nothing.
func TestCopier(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	const scenario = `
const vm = require('vm'), fs = require('fs');
let ecoute = null, copies = [], classes = [];
const bouton = { getAttribute: () => 'SHA256:entiere', classList: { add: c => classes.push('+' + c), remove: c => classes.push('-' + c) } };
const enfant = { closest: s => s === '[data-copier]' ? bouton : null };
const ailleurs = { closest: () => null };
const ctx = vm.createContext({
  document: { addEventListener: (t, f) => { ecoute = f; } },
  navigator: { clipboard: { writeText: v => { copies.push(v); return Promise.resolve(); } } },
  window: { isSecureContext: true }, setTimeout: f => f(), Promise,
});
vm.runInContext(fs.readFileSync(process.argv[1], 'utf8'), ctx);
ecoute({ target: ailleurs, preventDefault() {} });
ecoute({ target: enfant, preventDefault() {} });
setImmediate(() => console.log(JSON.stringify({ copies, classes })));
`
	sortie, err := exec.Command(node, "-e", scenario, "--", filepath.Join("static", "js", "copier.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if string(sortie) != `{"copies":["SHA256:entiere"],"classes":["+copie","-copie"]}`+"\n" {
		t.Fatalf("sortie : %s", sortie)
	}
}
