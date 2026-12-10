// Interface theme: localStorage.relaisTheme = system | light | dark,
// applied on <html data-theme>; without a recorded choice, the attribute set
// by the server is kept. Loaded in <head> to avoid a flash of the
// wrong theme; the [data-t] buttons change it. Also sets the js class
// on <html> before the first render: the style sheet hides there what
// the page's scripts replace (no jump at their arrival).
(function () {
  var cle = 'relaisTheme', racine = document.documentElement;
  racine.classList.add('js');
  function lire() {
    var t = null;
    try { t = localStorage.getItem(cle); } catch (e) {}
    return t || racine.getAttribute('data-theme') || 'system';
  }
  function appliquer(t) {
    if (t === 'light' || t === 'dark') racine.setAttribute('data-theme', t);
    else racine.removeAttribute('data-theme');
    document.querySelectorAll('[data-t]').forEach(function (b) {
      b.setAttribute('aria-pressed', b.getAttribute('data-t') === t ? 'true' : 'false');
    });
  }
  appliquer(lire());
  document.addEventListener('DOMContentLoaded', function () {
    appliquer(lire());
    document.querySelectorAll('[data-t]').forEach(function (b) {
      b.addEventListener('click', function () {
        var t = b.getAttribute('data-t');
        try { localStorage.setItem(cle, t); } catch (e) {}
        appliquer(t);
      });
    });
  });
})();
