// reveler.js: values of a credential (.valeurs[data-reveler]). "Voir"
// requests them by POST under elevation (RelaisElevation.fetch), puts them in
// place of the ●●●● with a Copier button each; "Masquer", or 30 s
// later, puts back the ●●●● and removes values and buttons from the page.
(function () {
  var DELAI = 30000;
  var MASQUE = '●●●●';

  function masquer(b) {
    clearTimeout(b.minuteur);
    b.minuteur = null;
    b.querySelectorAll('[data-valeur]').forEach(function (s) { s.textContent = MASQUE; });
    b.querySelectorAll('[data-copie-valeur]').forEach(function (x) { x.remove(); });
    b.removeAttribute('data-ouvert');
    b.querySelector('[data-voir]').textContent = b.getAttribute('data-libelle-voir');
  }

  function montrer(b, valeurs) {
    b.querySelectorAll('[data-valeur]').forEach(function (s) {
      var v = valeurs[s.getAttribute('data-valeur')];
      if (typeof v !== 'string') return;
      s.textContent = v;
      var c = document.createElement('button');
      c.type = 'button';
      c.className = 'btn sm';
      c.setAttribute('data-copie-valeur', '');
      c.textContent = b.getAttribute('data-copier-libelle');
      // The value is reread from the screen on click: nothing of it stays elsewhere.
      c.addEventListener('click', function () {
        window.relaisCopier(s.textContent).then(function () {
          c.classList.add('copie');
          setTimeout(function () { c.classList.remove('copie'); }, 1200);
        });
      });
      s.parentNode.appendChild(c);
    });
    b.setAttribute('data-ouvert', '');
    b.querySelector('[data-voir]').textContent = b.getAttribute('data-libelle-masquer');
    b.minuteur = setTimeout(function () { masquer(b); }, DELAI);
  }

  document.addEventListener('click', function (e) {
    var bouton = e.target.closest && e.target.closest('[data-voir]');
    var b = bouton && bouton.closest('[data-reveler]');
    if (!b) return;
    e.preventDefault();
    if (b.hasAttribute('data-ouvert')) { masquer(b); return; }
    window.RelaisElevation.fetch(b.getAttribute('data-reveler'), {
      method: 'POST', credentials: 'same-origin', headers: { 'Accept': 'application/json' }
    }).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      return r.json();
    }).then(function (j) { montrer(b, (j && j.valeurs) || {}); }, function () {});
  });
})();
