// Fiche d'équipement : le champ Modèle ne propose que les modèles de la
// marque saisie (tous, sans marque). Sans JS, il les propose tous.
(function () {
  var liste = document.getElementById('modeles-catalogue');
  var marque = document.querySelector('input[name=marque]');
  if (!liste || !marque) return;
  var tous = Array.prototype.slice.call(liste.options).map(function (o) {
    return { v: o.value, m: o.textContent };
  });
  function filtrer() {
    var m = marque.value.trim().toLowerCase();
    var connue = tous.some(function (o) { return o.m.toLowerCase() === m; });
    liste.textContent = '';
    tous.forEach(function (o) {
      if (connue && o.m.toLowerCase() !== m) return;
      var e = document.createElement('option');
      e.value = o.v;
      e.textContent = o.m;
      liste.appendChild(e);
    });
  }
  marque.addEventListener('input', filtrer);
  marque.addEventListener('change', filtrer);
  filtrer();
})();
