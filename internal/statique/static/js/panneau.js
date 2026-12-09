// Listes et panneau latéral. Une ligne tr[data-href] ouvre son panneau
// (adresse ?sel=… ; tiroir .drawer ou colonne [data-panneau]) au clic ou
// par Entrée ; Échap ferme le panneau ouvert par son lien
// [data-panneau-fermer] ; à l'ouverture le focus va au
// panneau, à la fermeture il revient sur la ligne. Un select[data-soumettre]
// envoie son formulaire dès qu'il change. Sans JS : le nom de chaque ligne
// est un lien vers la fiche, et les filtres sont un formulaire GET.
(function () {
  var CLE = 'relais.panneau';

  // Seules les adresses du hub (« /… », jamais « //… ») sont suivies.
  function sure(h) {
    return typeof h === 'string' && h.charAt(0) === '/' && h.charAt(1) !== '/' && h.charAt(1) !== '\\';
  }
  function aller(h) {
    if (sure(h)) window.location.assign(h);
  }
  function retenir(tr) {
    try { sessionStorage.setItem(CLE, tr.getAttribute('data-sel') || ''); } catch (err) {}
  }
  function ouvrir(tr) {
    retenir(tr);
    aller(tr.getAttribute('data-href'));
  }

  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var tr = e.target.closest && e.target.closest('tr[data-href]');
    if (!tr || e.target.closest('a,button,input,select,textarea,label,summary,form,.valeurs')) return;
    ouvrir(tr);
  });

  document.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' && e.target.matches && e.target.matches('tr[data-href]')) {
      e.preventDefault();
      ouvrir(e.target);
      return;
    }
    if (e.key !== 'Escape' || document.querySelector('dialog[open]')) return;
    var x = document.querySelector('.drawer.open [data-panneau-fermer], [data-panneau] [data-panneau-fermer]');
    if (x) {
      e.preventDefault();
      aller(x.getAttribute('href'));
    }
  });

  document.addEventListener('change', function (e) {
    var s = e.target;
    if (s.matches && s.matches('select[data-soumettre]') && s.form) {
      if (s.form.requestSubmit) s.form.requestSubmit(); else s.form.submit();
    }
  });

  var d = document.querySelector('.drawer.open, [data-panneau]');
  if (d) {
    d.setAttribute('tabindex', '-1');
    d.focus({ preventScroll: true });
    return;
  }
  var sel = null;
  try {
    sel = sessionStorage.getItem(CLE);
    sessionStorage.removeItem(CLE);
  } catch (err) {}
  if (!sel) return;
  var lignes = document.querySelectorAll('tr[data-sel]');
  for (var i = 0; i < lignes.length; i++) {
    if (lignes[i].getAttribute('data-sel') === sel) {
      lignes[i].focus();
      break;
    }
  }
})();
