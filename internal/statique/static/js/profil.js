// profil.js : éditeur de profil réseau. Selon l'adressage choisi dans un
// bloc [data-adressage], la feuille de style cache les adresses (« Sans
// adresse ») ou tous les réglages d'une interface hors du profil ; ils
// sont aussi désactivés ici, donc ni validés ni envoyés. Sans script,
// tout reste affiché et envoyé.
(function () {
  function sansObjet(mode, si) { return mode === '' || (mode === 'aucun' && si === 'adresse'); }
  function maj(bloc) {
    var mode = bloc.querySelector('[data-mode]').value;
    bloc.querySelectorAll('[data-si]').forEach(function (g) {
      var off = sansObjet(mode, g.getAttribute('data-si'));
      g.querySelectorAll('input,select').forEach(function (c) { c.disabled = off; });
    });
  }
  document.querySelectorAll('[data-adressage]').forEach(function (bloc) {
    maj(bloc);
    bloc.addEventListener('change', function (e) { if (e.target.hasAttribute('data-mode')) maj(bloc); });
  });

})();
