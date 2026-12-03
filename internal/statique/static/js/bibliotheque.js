// Bibliothèque : le bouton « Ajouter un fichier » ouvre le choix de
// fichiers et envoie dès qu'ils sont choisis ; on peut aussi les déposer
// sur la liste du dossier [data-depot]. Le menu [data-menu] se ferme sur
// Échap ou par un clic ailleurs. Sans JS, le formulaire reste utilisable.
document.addEventListener('DOMContentLoaded', function () {
  var form = document.querySelector('form[data-envoi]');
  if (form) {
    var champ = form.querySelector('input[type=file]');
    var bouton = form.querySelector('button[type=submit]');
    var envoyer = function () {
      if (!champ.files.length) return;
      bouton.disabled = true;
      form.setAttribute('aria-busy', 'true');
      form.submit();
    };
    form.querySelector('[data-choix]').hidden = true;
    bouton.type = 'button';
    bouton.addEventListener('click', function () { champ.click(); });
    champ.addEventListener('change', envoyer);

    var depot = document.querySelector('[data-depot]');
    if (depot) {
      var marquer = function (actif) {
        depot.style.outline = actif ? '2px dashed var(--cable)' : '';
        depot.style.outlineOffset = actif ? '4px' : '';
        depot.title = actif ? depot.getAttribute('data-depot-texte') : '';
      };
      depot.addEventListener('dragover', function (e) {
        if (!e.dataTransfer || e.dataTransfer.types.indexOf('Files') < 0) return;
        e.preventDefault();
        marquer(true);
      });
      depot.addEventListener('dragleave', function (e) {
        if (!depot.contains(e.relatedTarget)) marquer(false);
      });
      depot.addEventListener('drop', function (e) {
        if (!e.dataTransfer || !e.dataTransfer.files.length) return;
        e.preventDefault();
        marquer(false);
        champ.files = e.dataTransfer.files;
        envoyer();
      });
    }
  }

  var menu = document.querySelector('details[data-menu]');
  if (menu) {
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape' && menu.open) {
        menu.open = false;
        menu.querySelector('summary').focus();
      }
    });
    document.addEventListener('click', function (e) {
      if (menu.open && !menu.contains(e.target)) menu.open = false;
    });
  }
});
