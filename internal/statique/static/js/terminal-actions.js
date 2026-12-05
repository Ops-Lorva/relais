// Ligne de résultat d'une action du terminal (.result[data-suivi]) : suit
// le flux de son exécution (/executions/{id}/events) et, à « fin », la
// remplace par celle de la page relue à la même adresse. La page n'est
// pas rechargée : la session du terminal reste ouverte.
(function () {
  function sure(h) {
    return typeof h === 'string' && h.charAt(0) === '/' && h.charAt(1) !== '/' && h.charAt(1) !== '\\';
  }

  function relire(ligne) {
    fetch(location.href, { credentials: 'same-origin', headers: { Accept: 'text/html' } }).then(function (r) {
      return r.ok ? r.text() : null;
    }).then(function (t) {
      if (!t) return;
      var neuve = new DOMParser().parseFromString(t, 'text/html').querySelector('.result');
      if (neuve) {
        ligne.replaceWith(neuve);
        if (neuve.getAttribute('data-suivi')) suivre(neuve);
      }
    }).catch(function () {});
  }

  function suivre(ligne) {
    var flux = ligne.getAttribute('data-suivi');
    if (!sure(flux) || !window.EventSource && typeof EventSource === 'undefined') return;
    var s = new EventSource(flux);
    s.addEventListener('fin', function () {
      s.close();
      relire(ligne);
    });
  }

  document.querySelectorAll('.result[data-suivi]').forEach(suivre);
})();
