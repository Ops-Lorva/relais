// Fenêtres de choix. Un clic sur [data-ouvre="id"] ouvre en modale la
// fenêtre dialog[data-fenetre] de cet id (sans script, le lien garde sa
// cible) ; [data-fermer] la referme ; l'envoi de son formulaire aussi.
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
    // Un lien de fermeture garde sa cible pour la fenêtre rendue sans script.
    e.preventDefault();
    t.closest('dialog').close();
  });
  // Rendue ouverte par le serveur (saisie refusée, lien suivi sans script) :
  // reprise en modale.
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
