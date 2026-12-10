// A credential's form ([data-voir-champs]): "Voir" requests the
// values by POST under elevation and puts them into the fields, in clear;
// "Masquer" turns them back into dots without removing them. Once the values
// are set, an emptied field is cleared on saving ("revele" field).
(function () {
  function basculer(f, bouton, clair) {
    f.querySelectorAll('input[data-secret]').forEach(function (i) { i.type = clair ? 'text' : 'password'; });
    bouton.textContent = bouton.getAttribute(clair ? 'data-libelle-masquer' : 'data-libelle-voir');
    if (clair) bouton.setAttribute('data-ouvert', ''); else bouton.removeAttribute('data-ouvert');
  }

  document.addEventListener('click', function (e) {
    var bouton = e.target.closest && e.target.closest('[data-voir-champs]');
    if (!bouton) return;
    e.preventDefault();
    var f = document.getElementById(bouton.getAttribute('data-formulaire'));
    if (!f) return;
    if (f.elements.revele) { basculer(f, bouton, !bouton.hasAttribute('data-ouvert')); return; }
    window.RelaisElevation.fetch(bouton.getAttribute('data-voir-champs'), {
      method: 'POST', credentials: 'same-origin', headers: { 'Accept': 'application/json' }
    }).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      return r.json();
    }).then(function (j) {
      var valeurs = (j && j.valeurs) || {};
      f.querySelectorAll('[data-champ]').forEach(function (c) {
        var v = valeurs[c.name];
        // An already entered value stays: it replaces the old one.
        if (typeof v === 'string' && c.value === '') c.value = v;
        c.removeAttribute('placeholder');
      });
      f.querySelectorAll('[data-effacer]').forEach(function (x) { x.remove(); });
      var m = document.createElement('input');
      m.type = 'hidden'; m.name = 'revele'; m.value = '1';
      f.appendChild(m);
      basculer(f, bouton, true);
    }, function () {});
  });
})();
