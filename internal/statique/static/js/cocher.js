// Case [data-tout] : coche ou décoche toutes les cases nommées de son
// formulaire.
(function () {
  document.addEventListener('change', function (e) {
    var t = e.target;
    if (!t.matches || !t.matches('input[type=checkbox][data-tout]') || !t.form) return;
    t.form.querySelectorAll('input[type=checkbox][name]').forEach(function (c) { c.checked = t.checked; });
  });
})();
