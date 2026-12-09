// repeter.js : les éléments répétés [data-rep] d'un formulaire (adresses,
// VLAN, routes, DNS) laissés vides sont repliés ; un bouton « + », nommé
// par [data-rep-lib], ouvre le suivant. [data-rep-garde] : le premier
// reste affiché même vide. [data-rep-tete] : le bouton va dans l'en-tête
// du panneau (.pan > header) plutôt qu'après le dernier élément. Sans
// script, tout reste affiché.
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
