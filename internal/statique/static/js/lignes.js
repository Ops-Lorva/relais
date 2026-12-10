// lignes.js : une ligne de liste (table.t, .ligne-res) se clique où l'on
// veut : elle mène là où mène son premier lien. Pas les lignes de saisie
// (champ, liste), ni un clic sur un bouton, une case ou un autre lien, ni
// une sélection de texte. Cmd/Ctrl + clic : nouvel onglet.
(function () {
  var LIEN = 'a[href]:not(.btn):not(.ic):not(.badge)';
  var SAISIE = 'input:not([type=checkbox]):not([type=hidden]),select,textarea';
  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || !e.target.closest) return;
    if (e.target.closest('a,button,input,select,textarea,label,summary,details')) return;
    var l = e.target.closest('table.t tbody tr, .ligne-res');
    if (!l || l.querySelector(SAISIE)) return;
    var a = l.querySelector(LIEN);
    if (!a) return;
    if (window.getSelection && String(window.getSelection())) return;
    if (e.metaKey || e.ctrlKey) window.open(a.href, '_blank');
    else window.location.href = a.href;
  });
})();
