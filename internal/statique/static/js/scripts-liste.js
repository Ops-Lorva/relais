// Filtre instantané de la liste des scripts. Le hub rend déjà toutes les
// lignes, celles hors du nœud ou de la recherche cachées ; on refait ici
// le même tri pendant la frappe : avec une recherche, l'onglet courant
// (ou partout si la case est cochée), sinon le nœud de l'arbre.
document.addEventListener('DOMContentLoaded', function () {
  var form = document.querySelector('[data-recherche-scripts]');
  if (!form) return;
  var champ = form.elements.q, partout = form.elements.all;
  var onglet = form.elements.tab.value;
  var source = form.elements.source ? form.elements.source.value : '';
  var chemin = form.elements.path ? form.elements.path.value : '';
  var retires = !!form.elements.retired;
  var lignes = document.querySelectorAll('tr[data-o]');
  var vide = document.querySelector('tr[data-vide]');

  function replier(s) {
    return s.toLowerCase().normalize('NFD').replace(/[̀-ͯ]/g, '').replace(/œ/g, 'oe').replace(/æ/g, 'ae');
  }
  function dansNoeud(tr) {
    if (tr.dataset.o !== onglet || (onglet === 'sources' && tr.dataset.s !== source)) return false;
    var d = tr.dataset.d;
    return chemin === '' || d === chemin || d.indexOf(chemin + '/') === 0;
  }
  function filtrer() {
    var mots = replier(champ.value).split(/\s+/).filter(Boolean);
    var n = 0;
    var p = new URLSearchParams();
    if (mots.length) p.set('q', champ.value.trim());
    if (partout.checked) p.set('all', '1');
    if (retires) p.set('retired', '1');
    p = p.toString();
    lignes.forEach(function (tr) {
      var texte = replier(tr.dataset.t);
      var vu = mots.length
        ? (partout.checked || tr.dataset.o === onglet) && mots.every(function (m) { return texte.indexOf(m) >= 0; })
        : dansNoeud(tr);
      tr.hidden = !vu;
      if (vu) n++;
      // Le lien de la fiche garde l'état pour son fil d'Ariane.
      var a = tr.querySelector('a');
      if (a) a.setAttribute('href', a.pathname + (p ? '?' + p : ''));
    });
    if (vide) vide.hidden = n > 0;
  }
  champ.addEventListener('input', filtrer);
  partout.addEventListener('change', filtrer);
});
