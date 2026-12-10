// profil.js: network profile editor. According to the addressing chosen in a
// [data-adressage] block, the style sheet hides the addresses ("Sans
// adresse") or all the settings of an interface outside the profile; they
// are also disabled here, hence neither validated nor sent. Without a script,
// everything stays displayed and sent.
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
