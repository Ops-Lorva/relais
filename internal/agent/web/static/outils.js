// Live output of a box tool: for each pre[data-flux], reads the URL as
// it comes and appends the text received; data-erreur is added if the
// stream is cut.
(function () {
  function suivre(pre) {
    var decodeur = new TextDecoder();
    function ajouter(texte) {
      pre.textContent += texte;
      pre.scrollTop = pre.scrollHeight;
    }
    fetch(pre.dataset.flux, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (!r.ok || !r.body) throw new Error(String(r.status));
      var lecteur = r.body.getReader();
      function lire() {
        return lecteur.read().then(function (x) {
          if (x.done) {
            ajouter(decodeur.decode());
            pre.dataset.fini = '1';
            return;
          }
          ajouter(decodeur.decode(x.value, { stream: true }));
          return lire();
        });
      }
      return lire();
    }).catch(function () {
      ajouter('\n' + (pre.dataset.erreur || ''));
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('pre[data-flux]').forEach(suivre);
  });
})();
