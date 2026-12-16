// lignes.js: a list row (table.t, .ligne-res) can be clicked anywhere:
// it leads where its first link leads. Not the input rows
// (field, list), nor a click on a button, a checkbox or another link, nor
// a text selection. Cmd/Ctrl + click: new tab. A link that opens a window
// ([data-ouvre], fenetre.js) is clicked: the window opens as a modal,
// the page stays (its address would reopen it only through the server).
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
    if (a.hasAttribute('data-ouvre') && !e.metaKey && !e.ctrlKey) {
      a.click();
      return;
    }
    if (e.metaKey || e.ctrlKey) window.open(a.href, '_blank');
    else window.location.href = a.href;
  });
})();
