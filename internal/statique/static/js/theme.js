// Thème de l'interface : localStorage.relaisTheme = system | light | dark,
// appliqué sur <html data-theme> ; sans choix enregistré, l'attribut posé
// par le serveur est gardé. Chargé dans <head> pour éviter un éclair du
// mauvais thème ; les boutons [data-t] le changent. Pose aussi la classe
// js sur <html> avant le premier rendu : la feuille de style y cache ce
// que les scripts de la page remplacent (pas de saut à leur arrivée).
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
