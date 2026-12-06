package statique

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestProfil : dans l'éditeur de profil réseau, les champs que l'adressage
// rend sans objet sont désactivés (ni validés ni envoyés) au chargement
// puis à chaque changement d'adressage : adresses en « Sans adresse »,
// adresses et réglages d'une interface hors du profil.
func TestProfil(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	const scenario = `
const vm = require('vm'), fs = require('fs');
function champ() { return { disabled: false }; }
function groupe(si) { const c = champ(); return { si, c, getAttribute: () => si, querySelectorAll: () => [c] }; }
function bloc(mode) {
  const sel = { value: mode, hasAttribute: a => a === 'data-mode' };
  const g = [groupe('adresse'), groupe('adresse'), groupe('reglage')];
  let ecoute = null;
  return { sel, g, querySelector: () => sel, querySelectorAll: () => g,
    addEventListener: (t, f) => { if (t === 'change') ecoute = f; }, changer(m) { sel.value = m; ecoute({ target: sel }); } };
}
const blocs = [bloc(''), bloc('aucun'), bloc('fixe')];
const ctx = vm.createContext({ document: { querySelectorAll: () => blocs } });
vm.runInContext(fs.readFileSync(process.argv[1], 'utf8'), ctx);
const etat = () => blocs.map(b => b.g.map(x => x.c.disabled ? 1 : 0).join('')).join(' ');
const r = [etat()];
blocs[0].changer('dhcp'); blocs[1].changer('fixe'); blocs[2].changer('aucun');
r.push(etat());
console.log(r.join(' | '));
`
	sortie, err := exec.Command(node, "-e", scenario, "--", filepath.Join("static", "js", "profil.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if string(sortie) != "111 110 000 | 000 000 110\n" {
		t.Fatalf("sortie : %s", sortie)
	}
}
