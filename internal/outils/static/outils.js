// Sortie en direct d'un outil lancé depuis le hub : pour chaque
// pre[data-flux], suit le flux SSE, ajoute chaque ligne reçue, puis
// recharge la page à la fin pour afficher le résultat gardé ; data-erreur
// est ajouté si le flux se coupe.
(function () {
  function suivre(pre) {
    var source = new EventSource(pre.dataset.flux);
    // Chaque connexion reprend la sortie depuis le début.
    source.onopen = function () { pre.textContent = ''; };
    source.addEventListener('ligne', function (ev) {
      var bas = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
      pre.textContent += ev.data + '\n';
      if (bas) pre.scrollTop = pre.scrollHeight;
    });
    source.addEventListener('fin', function () {
      source.close();
      window.location.reload();
    });
    source.onerror = function () {
      if (source.readyState === EventSource.CLOSED) {
        pre.textContent += '\n' + (pre.dataset.erreur || '');
      }
    };
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('pre[data-flux]').forEach(suivre);
  });
})();
