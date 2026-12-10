// Scripts launched from the hub.
// Form: a [data-visible-si="champ|op|valeur"] field is only shown if the
// condition holds (the hub rechecks at launch).
// Execution: for each pre[data-flux], follows the SSE stream: step
// lights, output lines, state; each finished step is also written in the
// output, in its turn (a script that only writes at the end thus shows
// its progress); reloads the page at the end to display what is kept;
// data-erreur is added if the stream is cut.
// A [data-lecture] form (lists read on the device) reloads with
// ?connexion= when the connection changes.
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

  function ecrire(pre, texte, classe) {
    var bas = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
    if (classe) {
      var s = document.createElement('span');
      s.className = classe;
      s.textContent = texte;
      pre.appendChild(s);
      pre.appendChild(document.createTextNode('\n'));
    } else {
      pre.appendChild(document.createTextNode(texte + '\n'));
    }
    if (bas) pre.scrollTop = pre.scrollHeight;
  }

  function suivre(pre) {
    var source = new EventSource(pre.dataset.flux);
    var etapes = document.getElementById('etapes');
    var ecrites = {};
    source.onopen = function () { pre.textContent = ''; ecrites = {}; };
    source.addEventListener('etape', function (ev) {
      var e = JSON.parse(ev.data);
      var li = etapes && etapes.querySelector('[data-etape="' + e.etape + '"]');
      if (!li) return;
      li.querySelector('.dot').className = 'dot ' + voyant(e.statut);
      var r = li.querySelector('.r');
      if (r) r.textContent = e.message || '';
      if ((e.statut === 'ok' || e.statut === 'ko') && !ecrites[e.etape]) {
        ecrites[e.etape] = true;
        var l = (e.statut === 'ok' ? '✓ ' : '✗ ') + (li.dataset.libelle || e.etape);
        ecrire(pre, e.message ? l + ' · ' + e.message : l, 'p');
      }
    });
    source.addEventListener('etat', function (ev) {
      var b = document.getElementById('etat-direct');
      if (b && ev.data === 'encours') b.textContent = pre.dataset.encours;
    });
    source.addEventListener('ligne', function (ev) { ecrire(pre, ev.data); });
    source.addEventListener('fin', function () {
      source.close();
      window.location.reload();
    });
    source.onerror = function () {
      if (source.readyState === EventSource.CLOSED) {
        pre.appendChild(document.createTextNode('\n' + (pre.dataset.erreur || '')));
      }
    };
  }

  document.addEventListener('DOMContentLoaded', function () {
    var form = document.getElementById('lancement');
    if (form) {
      appliquer(form);
      form.addEventListener('change', function (ev) {
        // Lists read on the device: they follow the connection.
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
