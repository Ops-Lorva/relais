// Lists and side panel. A tr[data-href] row opens its panel
// (address ?sel=…; .drawer drawer or [data-panneau] column) on click or
// with Enter; Escape closes the open panel through its link
// [data-panneau-fermer]; on opening the focus goes to the
// panel, on closing it comes back to the row. A select[data-soumettre]
// submits its form as soon as it changes. Without JS: the name of each row
// is a link to the sheet, and the filters are a GET form.
(function () {
  var CLE = 'relais.panneau';

  // Only the hub's addresses ("/…", never "//…") are followed.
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
