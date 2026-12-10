// "Afficher / Masquer" button of a password field: the button
// [data-afficher=id] toggles field #id between password and text. It
// only shows what is typed: the hub never sends back a stored secret.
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
