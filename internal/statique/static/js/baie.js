// Front view of a rack ([data-baie]): dragging an element (.eq) onto
// another unit moves it, through the #deplacer form; the grabbed unit
// stays under the pointer. Add window (dialog#ajout): a click on a free
// unit or on [data-ajout] opens it as a modal, the unit prefilled.
// Without JS, these links reload the page, which displays it open.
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
      // Displayed by the server (unit in the address, refused input): taken
      // over as a modal.
      if (dlg.hasAttribute('open')) ouvrir(null);
      document.addEventListener('click', function (e) {
        var t = e.target.closest ? e.target.closest('a.vide[data-u],[data-ajout],[data-fermer]') : null;
        if (t) {
          e.preventDefault();
          if (t.hasAttribute('data-fermer')) dlg.close();
          else ouvrir(t.hasAttribute('data-u') ? t.dataset.u : null);
        } else if (e.target === dlg) {
          dlg.close(); // click on the backdrop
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
    var saisi = null; // { el, quoi, id, h, decale }: decale, units below the top of the block

    // uniteSous returns the unit whose row passes under ordinate y.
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
      // The targeted unit receives the block's grabbed unit; the bottom follows.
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
