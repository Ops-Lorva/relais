// Tri des tableaux .t par colonne : un clic sur un en-tête trie en
// croissant, un second en décroissant. Sont laissés tels quels les
// tableaux de saisie (champs dans les lignes), ceux à cellules fusionnées
// et les colonnes sans titre. Valeur triée : data-tri de la cellule,
// sinon la date d'un <time>, sinon le texte.
(function () {
  var ordre = new Intl.Collator(document.documentElement.lang || undefined, { numeric: true, sensitivity: 'base' });
  function valeur(tr, i) {
    var c = tr.children[i];
    if (!c) return '';
    if (c.hasAttribute('data-tri')) return c.getAttribute('data-tri');
    var t = c.querySelector('time[datetime]');
    return t ? t.getAttribute('datetime') : c.textContent.trim();
  }
  document.querySelectorAll('table.t').forEach(function (table) {
    var tete = table.tHead && table.tHead.rows.length === 1 ? table.tHead.rows[0] : null;
    var corps = table.tBodies.length === 1 ? table.tBodies[0] : null;
    if (!tete || !corps || corps.rows.length < 2 || table.hasAttribute('data-sans-tri')) return;
    if (table.querySelector('[colspan],[rowspan],tbody input:not([type=checkbox]):not([type=hidden]),tbody select,tbody textarea')) return;
    Array.prototype.forEach.call(tete.cells, function (th, i) {
      var titre = th.textContent.trim();
      if (!titre || th.querySelector('input,button,a')) return;
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'tri';
      while (th.firstChild) b.appendChild(th.firstChild);
      th.appendChild(b);
      b.addEventListener('click', function () {
        var sens = th.getAttribute('aria-sort') === 'ascending' ? -1 : 1;
        Array.prototype.forEach.call(tete.cells, function (x) { x.removeAttribute('aria-sort'); });
        th.setAttribute('aria-sort', sens === 1 ? 'ascending' : 'descending');
        var lignes = Array.prototype.slice.call(corps.rows);
        lignes.map(function (tr, k) { return { tr: tr, k: k, v: valeur(tr, i) }; })
          .sort(function (a, z) {
            // Les cellules vides restent en bas dans les deux sens.
            var va = a.v === '' || a.v === '—', vz = z.v === '' || z.v === '—';
            if (va !== vz) return va ? 1 : -1;
            return sens * ordre.compare(a.v, z.v) || a.k - z.k;
          })
          .forEach(function (x) { corps.appendChild(x.tr); });
      });
    });
  });
})();
