// Scripts lancés depuis le hub.
// Formulaire : un champ [data-visible-si="champ|op|valeur"] n'est montré
// que si la condition tient (le hub revérifie au lancement).
// Exécution : pour chaque pre[data-flux], suit le flux SSE : voyants des
// étapes, lignes de sortie, état ; recharge la page à la fin pour afficher
// ce qui est gardé ; data-erreur est ajouté si le flux se coupe.
// Un formulaire [data-lecture] (listes lues sur l'équipement) se recharge
// avec ?connexion= quand la connexion change.
(function () {
  function valeurs(form, nom) {
    var l = [];
    form.querySelectorAll('[name="' + nom + '"]').forEach(function (e) {
      if (e.type === 'checkbox') { if (e.checked) l.push(e.value); return; }
      if (e.tagName === 'SELECT') {
        Array.prototype.forEach.call(e.selectedOptions, function (o) { l.push(o.value); });
        return;
      }
      if (e.value !== '') l.push(e.value);
    });
    var libre = form.querySelector('[name="' + nom + '__libre"]');
    if (libre && libre.value.trim() !== '') l = [libre.value.trim()];
    return l;
  }

  function appliquer(form) {
    form.querySelectorAll('[data-visible-si]').forEach(function (bloc) {
      var c = bloc.dataset.visibleSi.split('|');
      var v = valeurs(form, c[0]);
      var vu;
      if (c[1] === '==' && c[2] === '') vu = v.indexOf('true') >= 0;
      else if (c[1] === '==') vu = v.indexOf(c[2]) >= 0;
      else vu = v.indexOf(c[2]) < 0;
      var parent = form.querySelector('[data-champ="' + c[0] + '"]');
      if (parent && parent.hidden) vu = false;
      bloc.hidden = !vu;
      bloc.querySelectorAll('input,select').forEach(function (e) { e.disabled = !vu; });
    });
  }

  function voyant(statut) {
    return { ok: 'ok', ko: 'ko', encours: 'warn' }[statut] || 'off';
  }

  function suivre(pre) {
    var source = new EventSource(pre.dataset.flux);
    var etapes = document.getElementById('etapes');
    source.onopen = function () { pre.textContent = ''; };
    source.addEventListener('etape', function (ev) {
      var e = JSON.parse(ev.data);
      var li = etapes && etapes.querySelector('[data-etape="' + e.etape + '"]');
      if (!li) return;
      li.querySelector('.dot').className = 'dot ' + voyant(e.statut);
      var r = li.querySelector('.r');
      if (r) r.textContent = e.message || '';
    });
    source.addEventListener('etat', function (ev) {
      var b = document.getElementById('etat-direct');
      if (b && ev.data === 'encours') b.textContent = pre.dataset.encours;
    });
    source.addEventListener('ligne', function (ev) {
      var bas = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
      pre.textContent += ev.data + '\n';
      if (bas) pre.scrollTop = pre.scrollHeight;
    });
    source.addEventListener('fin', function () {
      source.close();
      window.location.reload();
    });
    source.onerror = function () {
      if (source.readyState === EventSource.CLOSED) {
        pre.textContent += '\n' + (pre.dataset.erreur || '');
      }
    };
  }

  document.addEventListener('DOMContentLoaded', function () {
    var form = document.getElementById('lancement');
    if (form) {
      appliquer(form);
      form.addEventListener('change', function (ev) {
        // Listes lues sur l'équipement : elles suivent la connexion.
        var nom = ev.target && ev.target.name;
        if (form.hasAttribute('data-lecture') && (nom === '_connexion' || nom === '_connexion__libre')) {
          var cx = valeurs(form, '_connexion')[0];
          if (cx) { window.location.search = '?connexion=' + encodeURIComponent(cx); return; }
        }
        appliquer(form);
      });
      form.addEventListener('input', function () { appliquer(form); });
    }
    document.querySelectorAll('pre[data-flux]').forEach(suivre);
  });
})();
