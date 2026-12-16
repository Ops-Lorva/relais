package statique

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRowOpensItsWindow: a click anywhere on a list row whose link opens a
// window ([data-ouvre], fenetre.js) opens that window as a modal, without
// leaving the page; closed by Cancel or by Escape, the same row opens it
// again. The window is never shown other than as a modal. A row whose
// link is a plain one still leads there.
func TestRowOpensItsWindow(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	const scenario = `
const vm = require('vm'), fs = require('fs');
const out = [];
const listeners = {};
const el = (tag, attrs, parent) => ({ tag, attrs: attrs || {}, parent, classes: new Set((attrs && attrs.class || '').split(' ').filter(Boolean)),
  getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; },
  hasAttribute(n) { return n in this.attrs; },
  get href() { return this.attrs.href; },
  get dataset() { return {}; },
});
// matches: the selectors these scripts use.
const matches = (e, sel) => {
  sel = sel.trim();
  if (sel === 'table.t tbody tr') return e.tag === 'tr' && e.inTable;
  if (sel === '.ligne-res') return false;
  if (sel === '[data-ouvre]') return e.hasAttribute('data-ouvre');
  if (sel === 'dialog[data-fenetre] [data-fermer]') return e.hasAttribute('data-fermer') && !!closest(e.parent, 'dialog');
  if (sel === 'dialog' || sel === 'dialog[data-fenetre]') return e.tag === 'dialog';
  return e.tag === sel;
};
const closest = (e, sels) => {
  for (; e; e = e.parent) if (sels.split(',').some((s) => matches(e, s))) return e;
  return null;
};
const deco = (e) => { e.closest = (s) => closest(e, s); return e; };
const dispatch = (type, target) => {
  const ev = { type, target, button: 0, defaultPrevented: false, metaKey: false, ctrlKey: false, preventDefault() { this.defaultPrevented = true; } };
  (listeners[type] || []).forEach((f) => f(ev));
  return ev;
};
const dialog = deco(el('dialog', { id: 'nat-5', 'data-fenetre': '' }));
dialog.open = false;
dialog.modal = false;
dialog.showModal = () => { if (dialog.open) throw new Error('InvalidStateError'); dialog.open = dialog.modal = true; };
dialog.close = () => { dialog.open = dialog.modal = false; };
const fermer = deco(el('a', { href: '/e?vue=rules#rules', 'data-fermer': '' }, dialog));
const row = (link) => {
  const tr = deco(el('tr', {}));
  tr.inTable = true;
  const td1 = deco(el('td', {}, tr));
  const a = deco(el('a', link, td1));
  a.click = () => { if (!dispatch('click', a).defaultPrevented) location.href = a.href; };
  const td2 = deco(el('td', {}, tr));
  tr.querySelector = (s) => (s.startsWith('a[href]') ? a : null);
  return { a, td2 };
};
const rule = row({ class: 'rl', href: '/e?vue=rules&rule=5#rules', 'data-ouvre': 'nat-5' });
const plain = row({ href: '/e/7' });
const location = { href: '/e?vue=rules#rules' };
const ctx = vm.createContext({
  document: { addEventListener: (t, f) => { (listeners[t] = listeners[t] || []).push(f); }, getElementById: (id) => (id === 'nat-5' ? dialog : null), querySelectorAll: () => [] },
  window: { location, getSelection: () => '', open() {} }, location, setTimeout,
});
// As base.html loads them.
for (const f of process.argv.slice(1)) vm.runInContext(fs.readFileSync(f, 'utf8'), ctx);
const state = (what) => out.push(what + ' open:' + dialog.open + ' modal:' + dialog.modal + ' at:' + location.href);
dispatch('click', rule.td2); state('row');
dispatch('click', fermer); state('cancel');
dispatch('click', rule.td2); state('row again');
dialog.close(); state('escape');
dispatch('click', rule.td2); state('row after escape');
dialog.close();
dispatch('click', rule.a); state('link');
dialog.close();
dispatch('click', plain.td2); state('plain row');
console.log(out.join('\n'));
`
	sortie, err := exec.Command(node, "-e", scenario, "--", filepath.Join("static", "js", "fenetre.js"), filepath.Join("static", "js", "lignes.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, sortie)
	}
	want := strings.Join([]string{
		"row open:true modal:true at:/e?vue=rules#rules",
		"cancel open:false modal:false at:/e?vue=rules#rules",
		"row again open:true modal:true at:/e?vue=rules#rules",
		"escape open:false modal:false at:/e?vue=rules#rules",
		"row after escape open:true modal:true at:/e?vue=rules#rules",
		"link open:true modal:true at:/e?vue=rules#rules",
		"plain row open:false modal:false at:/e/7",
	}, "\n") + "\n"
	if string(sortie) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", sortie, want)
	}
}
