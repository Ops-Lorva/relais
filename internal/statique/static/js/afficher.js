// Bouton « Afficher / Masquer » d'un champ mot de passe : le bouton
// [data-afficher=id] bascule le champ #id entre password et text. Il ne
// montre que ce qui est tapé : le hub ne renvoie jamais un secret stocké.
document.addEventListener('DOMContentLoaded', function () {
  document.querySelectorAll('[data-afficher]').forEach(function (b) {
    var champ = document.getElementById(b.getAttribute('data-afficher'));
    if (!champ) return;
    b.addEventListener('click', function () {
      var visible = champ.type === 'password';
      champ.type = visible ? 'text' : 'password';
      b.setAttribute('aria-pressed', visible ? 'true' : 'false');
      b.textContent = visible ? 'Masquer' : 'Afficher';
    });
  });
});
