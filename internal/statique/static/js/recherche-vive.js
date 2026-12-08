// Recherche à la frappe : un formulaire [data-vive="#cible"] recharge, à
// chaque saisie, le bloc #cible de sa page de résultats. Sans JS, le
// formulaire s'envoie comme d'habitude.
(function () {
  document.querySelectorAll('form[data-vive]').forEach(function (form) {
    var champ = form.querySelector('input[type=search], input[type=text]');
    var cible = document.querySelector(form.dataset.vive);
    if (!champ || !cible) return;
    var attente = 0, tour = 0;
    champ.addEventListener('input', function () {
      clearTimeout(attente);
      attente = setTimeout(function () {
        var moi = ++tour;
        var adresse = form.getAttribute('action') + '?' + encodeURIComponent(champ.name) + '=' + encodeURIComponent(champ.value);
        fetch(adresse, { credentials: 'same-origin' }).then(function (r) { return r.text(); }).then(function (html) {
          if (moi !== tour) return;
          var neuf = new DOMParser().parseFromString(html, 'text/html').querySelector(form.dataset.vive);
          if (neuf) cible.innerHTML = neuf.innerHTML;
        }).catch(function () {});
      }, 180);
    });
  });
})();
