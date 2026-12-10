// Instant filter of a list: a [data-filtre] form with a
// search field (q), [data-cle] lists and groups of [data-cle] radio
// buttons (chips); the tr[data-t] rows carry their text and,
// per key, their values separated by bars.
document.addEventListener('DOMContentLoaded', function () {
  var form = document.querySelector('form[data-filtre]');
  if (!form) return;
  var champ = form.elements.q;
  var listes = form.querySelectorAll('select[data-cle],input[type=radio][data-cle]');
  var lignes = document.querySelectorAll('tr[data-t]');
  var vide = document.querySelector('[data-vide]');
  var compte = form.querySelector('[data-compte]');

  function replier(s) {
    return s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/œ/g, 'oe').replace(/æ/g, 'ae');
  }
  function filtrer() {
    var mots = replier(champ ? champ.value : '').split(/\s+/).filter(Boolean);
    var n = 0;
    lignes.forEach(function (tr) {
      var texte = replier(tr.dataset.t);
      var vu = mots.every(function (m) { return texte.indexOf(m) >= 0; });
      listes.forEach(function (l) {
        if (l.type === 'radio' && !l.checked) return;
        if (vu && l.value !== '') vu = (tr.dataset[l.dataset.cle] || '').split('|').indexOf(l.value) >= 0;
      });
      tr.hidden = !vu;
      if (vu) n++;
    });
    if (vide) vide.hidden = n > 0;
    if (compte) compte.textContent = n + ' / ' + lignes.length;
  }
  form.addEventListener('submit', function (e) { e.preventDefault(); });
  form.addEventListener('input', filtrer);
  form.addEventListener('change', filtrer);
  filtrer();
});
