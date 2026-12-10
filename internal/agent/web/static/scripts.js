// Live execution of a script: for pre[data-flux], reads the NDJSON
// stream (one step, one output line or the end per line), lights up the
// lights of #etapes, appends the output, then reloads the page at the
// end for the final state. A [data-lecture] form reloads with
// ?connexion= when the connection changes.
(function () {
  var voyants = { ok: 'ok', ko: 'ko', encours: 'warn' };

  function etape(e) {
    var li = document.querySelector('#etapes li[data-etape="' + e.etape + '"]');
    if (!li) return;
    var dot = li.querySelector('.dot');
    if (dot) dot.className = 'dot ' + (voyants[e.statut] || 'off');
    var r = li.querySelector('.r');
    if (r) r.textContent = e.message || '';
  }

  function suivre(pre) {
    var decodeur = new TextDecoder();
    var reste = '';
    function ajouter(texte) {
      pre.textContent += texte;
      pre.scrollTop = pre.scrollHeight;
    }
    function trame(ligne) {
      if (!ligne) return;
      var t;
      try { t = JSON.parse(ligne); } catch (e) { return; }
      if (t.e) etape(t.e);
      if (typeof t.l === 'string') ajouter(t.l + '\n');
      if (t.fin) {
        ajouter(pre.dataset.fin || '');
        setTimeout(function () { location.reload(); }, 800);
      }
    }
    fetch(pre.dataset.flux, { credentials: 'same-origin', cache: 'no-store' }).then(function (r) {
      if (!r.ok || !r.body) throw new Error(String(r.status));
      var lecteur = r.body.getReader();
      function lire() {
        return lecteur.read().then(function (x) {
          reste += x.done ? decodeur.decode() : decodeur.decode(x.value, { stream: true });
          var lignes = reste.split('\n');
          reste = lignes.pop();
          lignes.forEach(trame);
          if (x.done) { trame(reste); return; }
          return lire();
        });
      }
      return lire();
    }).catch(function () {
      ajouter('\n' + (pre.dataset.erreur || ''));
    });
  }

  // [data-lecture] form: the lists read from the device follow the
  // connection, the page reloads with ?connexion=.
  function lecture(form) {
    form.addEventListener('change', function (ev) {
      var nom = ev.target && ev.target.name;
      if (nom !== '_connexion' && nom !== '_connexion__libre') return;
      var libre = form.querySelector('[name="_connexion__libre"]');
      var choix = form.querySelector('[name="_connexion"]');
      var cx = (libre && libre.value.trim()) || (choix && choix.value) || '';
      if (!cx) return;
      var q = new URLSearchParams(location.search);
      q.set('connexion', cx);
      q.delete('relecture');
      location.search = '?' + q.toString();
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('pre[data-flux]').forEach(suivre);
    document.querySelectorAll('form[data-lecture]').forEach(lecture);
  });
})();
