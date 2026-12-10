// Choice windows. A click on [data-ouvre="id"] opens as a modal the
// dialog[data-fenetre] window of this id (without a script, the link keeps its
// target); [data-fermer] closes it again; so does submitting its form.
(function () {
  document.addEventListener('click', function (e) {
    var t = e.target.closest ? e.target.closest('[data-ouvre],dialog[data-fenetre] [data-fermer]') : null;
    if (!t) return;
    if (t.hasAttribute('data-ouvre')) {
      var dlg = document.getElementById(t.getAttribute('data-ouvre'));
      if (!dlg || !dlg.showModal) return;
      e.preventDefault();
      dlg.showModal();
      return;
    }
    // A closing link keeps its target for the window rendered without a script.
    e.preventDefault();
    t.closest('dialog').close();
  });
  // Rendered open by the server (refused input, link followed without a script):
  // taken over as a modal.
  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('dialog[data-fenetre][open]').forEach(function (dlg) {
      if (!dlg.showModal) return;
      dlg.close();
      dlg.showModal();
    });
  });
  document.addEventListener('submit', function (e) {
    var dlg = e.target.closest ? e.target.closest('dialog[data-fenetre]') : null;
    if (dlg) setTimeout(function () { dlg.close(); }, 0);
  });
})();
