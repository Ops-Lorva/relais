// Creating racks in series (form[data-serie]): the [data-apercu] preview
// shows the first and the last name while typing, number padded
// with zeros to the width of the last, two digits at least (like the hub).
(function () {
  function apercu(form) {
    var sortie = form.querySelector('[data-apercu]');
    if (!sortie) return;
    var prefixe = form.elements.prefixe.value.trim();
    var premier = form.elements.premier.value.trim();
    var nombre = form.elements.nombre.value.trim();
    if (!/^\d+$/.test(premier) || !/^\d+$/.test(nombre) || +nombre < 1 || +nombre > 100) {
      sortie.textContent = '';
      return;
    }
    var p = +premier, n = +nombre, largeur = Math.max(2, String(p + n - 1).length);
    var nom = function (k) { return prefixe + String(k).padStart(largeur, '0'); };
    sortie.textContent = n === 1 ? nom(p) : nom(p) + ' … ' + nom(p + n - 1);
  }
  document.addEventListener('input', function (e) {
    var form = e.target.closest ? e.target.closest('form[data-serie]') : null;
    if (form) apercu(form);
  });
})();
