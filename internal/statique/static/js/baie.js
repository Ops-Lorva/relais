// Vue de face d'une baie ([data-baie]) : glisser un élément (.eq) sur une
// autre unité le déplace, par le formulaire #deplacer ; l'unité saisie
// reste sous le pointeur. Fenêtre d'ajout (dialog#ajout) : un clic sur une
// unité libre ou sur [data-ajout] l'ouvre en modale, l'unité préremplie.
// Sans JS, ces liens rechargent la page, qui l'affiche ouverte.
(function () {
  'use strict';

  document.addEventListener('DOMContentLoaded', function () {
    var dlg = document.getElementById('ajout');
    if (dlg && dlg.showModal) {
      var ouvrir = function (u) {
        if (dlg.open) dlg.close();
        if (u !== null) {
          dlg.querySelector('[name=u]').value = u;
          dlg.querySelector('[name=a]').value = '';
        }
        dlg.showModal();
        var mode = dlg.querySelector('[name=mode]:checked');
        var champ = dlg.querySelector('.m-' + (mode ? mode.value : 'place') + ' input');
        if (champ) champ.focus();
      };
      // Affichée par le serveur (unité dans l'adresse, saisie refusée) :
      // reprise en modale.
      if (dlg.hasAttribute('open')) ouvrir(null);
      document.addEventListener('click', function (e) {
        var t = e.target.closest ? e.target.closest('a.vide[data-u],[data-ajout],[data-fermer]') : null;
        if (t) {
          e.preventDefault();
          if (t.hasAttribute('data-fermer')) dlg.close();
          else ouvrir(t.hasAttribute('data-u') ? t.dataset.u : null);
        } else if (e.target === dlg) {
          dlg.close(); // clic sur le fond
        }
      });
      dlg.addEventListener('change', function (e) {
        if (e.target.name !== 'mode') return;
        var champ = dlg.querySelector('.m-' + e.target.value + ' input');
        if (champ) champ.focus();
      });
    }

    var baie = document.querySelector('[data-baie]');
    var form = document.getElementById('deplacer');
    if (!baie || !form) return;
    var unites = Array.prototype.slice.call(baie.querySelectorAll('.u[data-u]'));
    var saisi = null; // { el, quoi, id, h, decale } : decale, unités sous le haut du bloc

    // uniteSous rend l'unité dont la ligne passe sous l'ordonnée y.
    function uniteSous(y) {
      for (var i = 0; i < unites.length; i++) {
        var r = unites[i].getBoundingClientRect();
        if (y >= r.top - 1 && y <= r.bottom + 1) return unites[i];
      }
      return null;
    }
    function marquer(u) {
      unites.forEach(function (x) { x.classList.toggle('cible', x === u); });
    }
    function fin() {
      if (saisi) saisi.el.classList.remove('glisse');
      saisi = null;
      baie.classList.remove('depot');
      marquer(null);
    }

    baie.addEventListener('dragstart', function (e) {
      var el = e.target.closest ? e.target.closest('.eq[draggable=true]') : null;
      if (!el) return;
      var h = parseInt(el.dataset.h, 10) || 1;
      var r = el.getBoundingClientRect();
      var decale = Math.min(h - 1, Math.max(0, Math.floor((e.clientY - r.top) / (r.height / h))));
      saisi = { el: el, quoi: el.dataset.quoi, id: el.dataset.id, h: h, decale: decale };
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', el.dataset.id);
      el.classList.add('glisse');
      baie.classList.add('depot');
    });
    baie.addEventListener('dragover', function (e) {
      if (!saisi) return;
      var u = uniteSous(e.clientY);
      if (!u) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = 'move';
      marquer(u);
    });
    baie.addEventListener('drop', function (e) {
      if (!saisi) return;
      e.preventDefault();
      var u = uniteSous(e.clientY);
      var s = saisi;
      fin();
      if (!u) return;
      // L'unité visée reçoit l'unité saisie du bloc ; le bas en découle.
      var bas = parseInt(u.dataset.u, 10) + s.decale - s.h + 1;
      if (bas === parseInt(s.el.dataset.u, 10)) return;
      form.elements.quoi.value = s.quoi;
      form.elements.id.value = s.id;
      form.elements.u.value = bas;
      form.submit();
    });
    baie.addEventListener('dragend', fin);
  });
})();
