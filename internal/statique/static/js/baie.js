// Vue de face d'une baie ([data-baie]) : glisser un élément (.eq) sur une
// autre unité le déplace, par le formulaire #deplacer ; l'unité saisie
// reste sous le pointeur. Champ [data-cherche] : filtre la liste des
// équipements à placer, par nom ou adresse. Sans JS, la liste complète et
// les champs « de U à U » restent.
(function () {
  'use strict';

  function replier(s) {
    return s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '');
  }

  document.addEventListener('DOMContentLoaded', function () {
    var champ = document.querySelector('[data-cherche]');
    if (champ) {
      var liste = champ.form.elements.equipement;
      var choix = Array.prototype.slice.call(liste.options, 1);
      var tete = liste.options[0];
      champ.hidden = false;
      champ.addEventListener('input', function () {
        var mots = replier(champ.value).split(/\s+/).filter(Boolean);
        var vus = choix.filter(function (o) {
          var t = replier(o.dataset.t || o.textContent);
          return mots.every(function (m) { return t.indexOf(m) >= 0; });
        });
        while (liste.options.length > 1) liste.remove(1);
        vus.forEach(function (o) { liste.add(o); });
        tete.textContent = tete.textContent.replace(/ \(\d+\)$/, '') + (mots.length ? ' (' + vus.length + ')' : '');
        liste.value = mots.length && vus.length === 1 ? vus[0].value : '';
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
