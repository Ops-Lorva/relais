package statique

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestReveler : « Voir » poste sous élévation, met les valeurs à la place
// des ●●●● avec un bouton Copier chacune ; 30 s plus tard (ou « Masquer »),
// plus aucune valeur ni bouton dans la page.
func TestReveler(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	const scenario = `
const vm = require('vm'), fs = require('fs');
let ecoute = null, appels = [], minuteurs = [], copies = [];
function el(tag, attrs) {
  const e = { tagName: tag, attrs: Object.assign({}, attrs || {}), enfants: [], parentNode: null, textContent: '', ecoutes: {}, classList: { add() {}, remove() {} },
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }, setAttribute(n, v) { this.attrs[n] = v; },
    hasAttribute(n) { return n in this.attrs; }, removeAttribute(n) { delete this.attrs[n]; },
    appendChild(c) { c.parentNode = this; this.enfants.push(c); return c; },
    remove() { const l = this.parentNode.enfants; l.splice(l.indexOf(this), 1); },
    addEventListener(t, f) { this.ecoutes[t] = f; },
    tous() { return this.enfants.flatMap(c => [c, ...c.tous()]); },
    querySelectorAll(s) { const a = s.slice(1, -1); return this.tous().filter(c => c.hasAttribute(a)); },
    querySelector(s) { return this.querySelectorAll(s)[0] || null; },
    closest(s) { const a = s.slice(1, -1); for (let n = this; n; n = n.parentNode) if (n.hasAttribute && n.hasAttribute(a)) return n; return null; } };
  return e;
}
const bloc = el('DIV', { 'data-reveler': '/sites/1/credentials/7/reveal', 'data-libelle-voir': 'Voir', 'data-libelle-masquer': 'Masquer', 'data-copier-libelle': 'Copier' });
const ligne = bloc.appendChild(el('DIV'));
const mdp = ligne.appendChild(el('SPAN', { 'data-valeur': 'mdp' })); mdp.textContent = '●●●●';
const autre = bloc.appendChild(el('DIV')).appendChild(el('SPAN', { 'data-valeur': 'snmp' })); autre.textContent = '●●●●';
const voir = bloc.appendChild(el('DIV')).appendChild(el('BUTTON', { 'data-voir': '' })); voir.textContent = 'Voir';
const ctx = vm.createContext({
  document: { addEventListener: (t, f) => { ecoute = f; }, createElement: tag => el(tag.toUpperCase()) },
  window: { RelaisElevation: { fetch: (u, o) => { appels.push(u + ' ' + o.method); return Promise.resolve({ ok: true, json: () => Promise.resolve({ valeurs: { mdp: 'S3cret' } }) }); } },
            relaisCopier: v => { copies.push(v); return Promise.resolve(); } },
  setTimeout: (f, d) => { minuteurs.push([f, d]); return minuteurs.length; }, clearTimeout() {}, Promise,
});
vm.runInContext(fs.readFileSync(process.argv[1], 'utf8'), ctx);
ecoute({ target: voir, preventDefault() {} });
setImmediate(() => {
  const copier = bloc.querySelectorAll('[data-copie-valeur]');
  const montre = { appels, mdp: mdp.textContent, snmp: autre.textContent, boutons: copier.length, voir: voir.textContent, delai: minuteurs.map(m => m[1]) };
  copier[0].ecoutes.click();
  minuteurs.find(m => m[1] === 30000)[0]();
  const valeurs = bloc.tous().map(n => n.textContent + ' ' + JSON.stringify(n.attrs)).join('|');
  console.log(JSON.stringify({ montre, copies, apres: { mdp: mdp.textContent, boutons: bloc.querySelectorAll('[data-copie-valeur]').length, voir: voir.textContent, fuite: valeurs.includes('S3cret') } }));
});
`
	sortie, err := exec.Command(node, "-e", scenario, "--", filepath.Join("static", "js", "reveler.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	attendu := `{"montre":{"appels":["/sites/1/credentials/7/reveal POST"],"mdp":"S3cret","snmp":"●●●●","boutons":1,"voir":"Masquer","delai":[30000]},` +
		`"copies":["S3cret"],"apres":{"mdp":"●●●●","boutons":0,"voir":"Voir","fuite":false}}` + "\n"
	if string(sortie) != attendu {
		t.Fatalf("sortie :\n%s\nattendu :\n%s", sortie, attendu)
	}
}
