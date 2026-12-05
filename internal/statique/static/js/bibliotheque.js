// Bibliothèque : le bouton « Ajouter un fichier » ouvre le choix de
// fichiers et envoie dès qu'ils sont choisis ; on peut aussi les déposer
// sur la liste du dossier [data-depot]. Chaque fichier part seul, par le
// même envoi en flux que le formulaire, avec sa barre d'avancement
// [data-avancement]. Un fichier ou un dossier [data-glisse] se glisse sur
// un dossier de l'arbre [data-cible] : le formulaire [data-glisser] le
// déplace. Le menu [data-menu] se ferme sur Échap ou par un clic ailleurs.
// Sans JS, les formulaires restent utilisables.
document.addEventListener('DOMContentLoaded', function () {
  var form = document.querySelector('form[data-envoi]');
  if (form) {
    var champ = form.querySelector('input[type=file]');
    var bouton = form.querySelector('button[type=submit]');
    var suivi = document.querySelector('[data-avancement]');

    // envoyerUn envoie un fichier et rend la main à suite(ok).
    var envoyerUn = function (fichier, suite) {
      var li = document.createElement('div');
      var nom = document.createElement('span');
      nom.textContent = suivi.getAttribute('data-texte').replace('{0}', fichier.name);
      nom.style.flex = '1';
      var barre = document.createElement('progress');
      barre.max = 1;
      barre.value = 0;
      barre.style.width = '160px';
      var etat = document.createElement('span');
      etat.className = 'r';
      etat.style.minWidth = '140px';
      li.appendChild(nom);
      li.appendChild(barre);
      li.appendChild(etat);
      suivi.appendChild(li);

      var donnees = new FormData();
      donnees.append('dossier', form.querySelector('[name=dossier]').value);
      donnees.append('type', form.querySelector('[name=type]').value);
      donnees.append('fichier', fichier);
      var xhr = new XMLHttpRequest();
      xhr.open('POST', form.action);
      if (jeton) xhr.setRequestHeader('X-Relais-Elevation', jeton);
      xhr.upload.addEventListener('progress', function (e) {
        if (e.lengthComputable) barre.value = e.loaded / e.total;
      });
      xhr.addEventListener('load', function () {
        var ok = xhr.status < 400;
        if (ok) {
          barre.value = 1;
          etat.textContent = suivi.getAttribute('data-fini');
        } else {
          var page = new DOMParser().parseFromString(xhr.responseText, 'text/html');
          var alerte = page.querySelector('[role=alert]');
          etat.textContent = alerte ? alerte.textContent : suivi.getAttribute('data-echec');
          etat.style.color = 'var(--ko)';
        }
        suite(ok);
      });
      xhr.addEventListener('error', function () {
        etat.textContent = suivi.getAttribute('data-echec');
        etat.style.color = 'var(--ko)';
        suite(false);
      });
      xhr.send(donnees);
    };

    // rafraichir remplace la liste des fichiers par celle du hub, sans
    // effacer les erreurs affichées.
    var rafraichir = function () {
      var xhr = new XMLHttpRequest();
      xhr.open('GET', location.href);
      xhr.addEventListener('load', function () {
        var neuve = new DOMParser().parseFromString(xhr.responseText, 'text/html').querySelector('[data-depot]');
        var liste = document.querySelector('[data-depot]');
        if (xhr.status === 200 && neuve && liste) liste.innerHTML = neuve.innerHTML;
      });
      xhr.send();
    };

    // envoyer envoie les fichiers l'un après l'autre, puis recharge la
    // page si tous sont passés ; sinon les erreurs restent affichées et
    // seule la liste des fichiers est mise à jour.
    // Un dossier sensible (data-elevation-envoi) : le jeton d'élévation
    // part en en-tête de chaque envoi.
    var jeton = null;
    var envoyer = function (fichiers) {
      if (!fichiers.length) return;
      if (form.hasAttribute('data-elevation-envoi') && !jeton && window.RelaisElevation) {
        window.RelaisElevation.obtenir().then(function (j) { jeton = j; envoyer(fichiers); }, function () { champ.value = ''; });
        return;
      }
      if (!suivi || !window.FormData) {
        bouton.disabled = true;
        form.setAttribute('aria-busy', 'true');
        form.submit();
        return;
      }
      var liste = Array.prototype.slice.call(fichiers);
      var tous = true;
      bouton.disabled = true;
      suivi.textContent = '';
      suivi.hidden = false;
      var suivant = function (ok) {
        tous = tous && ok;
        var f = liste.shift();
        if (f) return envoyerUn(f, suivant);
        bouton.disabled = false;
        champ.value = '';
        if (tous) location.reload();
        else rafraichir();
      };
      suivant(true);
    };
    form.querySelector('[data-choix]').hidden = true;
    bouton.type = 'button';
    bouton.addEventListener('click', function () { champ.click(); });
    champ.addEventListener('change', function () { envoyer(champ.files); });

    var depot = document.querySelector('[data-depot]');
    if (depot) {
      var marquer = function (actif) {
        depot.style.outline = actif ? '2px dashed var(--cable)' : '';
        depot.style.outlineOffset = actif ? '4px' : '';
        depot.title = actif ? depot.getAttribute('data-depot-texte') : '';
      };
      depot.addEventListener('dragover', function (e) {
        if (!e.dataTransfer || Array.prototype.indexOf.call(e.dataTransfer.types, 'Files') < 0) return;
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
        envoyer(e.dataTransfer.files);
      });
    }
  }

  var deplacement = document.querySelector('form[data-glisser]');
  if (deplacement) {
    var glisse = null; // ["fichier"|"dossier", id] en cours de glissement
    var survole = null;
    var survoler = function (li) {
      if (survole) survole.style.outline = '';
      survole = li;
      if (li) li.style.outline = '2px dashed var(--cable)';
    };
    // accepte dit si le dossier cible peut recevoir ce qui est glissé ; le
    // hub refuse de toute façon un dossier dans lui-même ou un descendant.
    var accepte = function (cible) {
      if (!glisse) return false;
      var id = cible.getAttribute('data-cible');
      if (glisse[0] === 'fichier') return id !== '';
      return id !== glisse[1];
    };
    document.addEventListener('dragstart', function (e) {
      var el = e.target.closest && e.target.closest('[data-glisse]');
      if (!el) return;
      glisse = el.getAttribute('data-glisse').split(':');
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('application/x-relais-bibliotheque', glisse.join(':'));
    });
    document.addEventListener('dragend', function () {
      glisse = null;
      survoler(null);
    });
    document.querySelectorAll('[data-cible]').forEach(function (cible) {
      cible.addEventListener('dragover', function (e) {
        if (!accepte(cible)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = 'move';
        survoler(cible);
      });
      cible.addEventListener('dragleave', function (e) {
        if (!cible.contains(e.relatedTarget) && survole === cible) survoler(null);
      });
      cible.addEventListener('drop', function (e) {
        if (!accepte(cible)) return;
        e.preventDefault();
        deplacement.querySelector('[name=fichier]').value = glisse[0] === 'fichier' ? glisse[1] : '';
        deplacement.querySelector('[name=dossier]').value = glisse[0] === 'dossier' ? glisse[1] : '';
        deplacement.querySelector('[name=vers]').value = cible.getAttribute('data-cible');
        survoler(null);
        deplacement.submit();
      });
    });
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
