// [data-tout] checkbox: checks or unchecks all the named checkboxes of its
// form.
(function () {
  document.addEventListener('change', function (e) {
    var t = e.target;
    if (!t.matches || !t.matches('input[type=checkbox][data-tout]') || !t.form) return;
    t.form.querySelectorAll('input[type=checkbox][name]').forEach(function (c) { c.checked = t.checked; });
  });
})();
