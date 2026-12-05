// Filtre instantané du catalogue des scripts. Le hub rend les lignes du
// nœud et du public choisis, celles hors de la recherche cachées ; on
// refait ici le même tri pendant la frappe (mots repliés, tous présents).
document.addEventListener('DOMContentLoaded', function () {
  var form = document.querySelector('[data-recherche-scripts]');
  if (!form) return;
  var champ = form.elements.q;
  var lignes = document.querySelectorAll('tr[data-t]');
  var vide = document.querySelector('tr[data-vide]');

  function replier(s) {
    return s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/œ/g, 'oe').replace(/æ/g, 'ae');
  }
  function filtrer() {
    var mots = replier(champ.value).split(/\s+/).filter(Boolean);
    var n = 0;
    lignes.forEach(function (tr) {
      var texte = replier(tr.dataset.t);
      var vu = mots.every(function (m) { return texte.indexOf(m) >= 0; });
      tr.hidden = !vu;
      if (vu) n++;
    });
    if (vide) vide.hidden = n > 0;
  }
  champ.addEventListener('input', filtrer);
});
