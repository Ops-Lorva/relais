// repeter.js: the repeated elements [data-rep] of a form (addresses,
// VLAN, routes, DNS) left empty are collapsed; a "+" button, named
// by [data-rep-lib], opens the next one. [data-rep-garde]: the first one
// stays displayed even empty. [data-rep-tete]: the button goes in the header
// of the panel (.pan > header) rather than after the last element. Without
// a script, everything stays displayed.
(function () {
  function vide(el) {
    return Array.prototype.every.call(el.querySelectorAll('input[type=text],input[type=number]'), function (c) { return c.value === ''; });
  }
  var groupes = [];
  document.querySelectorAll('[data-rep]').forEach(function (el) {
    var g = groupes.filter(function (x) { return x.parent === el.parentNode && x.nom === el.dataset.rep; })[0];
    if (!g) { g = { parent: el.parentNode, nom: el.dataset.rep, lib: el.dataset.repLib, garde: el.hasAttribute('data-rep-garde'), tete: el.hasAttribute('data-rep-tete'), items: [] }; groupes.push(g); }
    g.items.push(el);
  });
  groupes.forEach(function (g) {
    g.items.forEach(function (el, k) { if (vide(el) && !(g.garde && k === 0)) el.hidden = true; });
    var bouton = document.createElement('button');
    bouton.type = 'button';
    bouton.className = 'btn sm plus';
    bouton.textContent = '+ ' + g.lib;
    function suivant() { return g.items.filter(function (el) { return el.hidden; })[0]; }
    bouton.hidden = !suivant();
    bouton.addEventListener('click', function () {
      var el = suivant();
      if (!el) return;
      el.hidden = false;
      var c = el.querySelector('input');
      if (c) c.focus();
      bouton.hidden = !suivant();
    });
    var entete = g.tete && g.parent.closest('.pan') && g.parent.closest('.pan').querySelector(':scope > header');
    if (entete) {
      var r = entete.querySelector(':scope > .r');
      if (!r) { r = document.createElement('div'); r.className = 'r'; entete.appendChild(r); }
      r.appendChild(bouton);
    } else {
      g.items[g.items.length - 1].after(bouton);
    }
  });
})();
