// Per-tab revalidation. window.RelaisElevation:
//   jeton()   : the tab's valid elevation token, or null;
//   obtenir() : promise of a token: the tab's, otherwise a token
//               requested without a code if GET /auth/elevate/state allows it
//               (session opened by passkey), otherwise after the
//               revalidation dialog (code or passkey). Never a POST without a code
//               that would be refused: it would use up the input quota;
//   fetch(url, options) : fetch that carries the token in X-Relais-Elevation
//               and, on 403 {"elevation":"requise"}, revalidates and retries;
//               with "stricte" (the account's security), always through the
//               dialog: a code-less token does not count there.
// The token is kept in sessionStorage, hence specific to the tab. The
// [data-elevation] forms receive the token in an "elevation" field
// before being submitted. A [data-elevation-requise] page
// (token refused by the server) opens the revalidation then replays
// the submission that led to it, otherwise goes back.
(function () {
  var CLE = 'relais.elevation';

  function jeton() {
    try {
      var e = JSON.parse(sessionStorage.getItem(CLE) || 'null');
      if (e && e.jeton && e.expire * 1000 > Date.now() + 5000) return e.jeton;
    } catch (err) {}
    return null;
  }
  function garder(j) {
    try { sessionStorage.setItem(CLE, JSON.stringify(j)); } catch (err) {}
    return j.jeton;
  }

  function demander(corps) {
    return window.fetch('/auth/elevate', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
      body: corps || ''
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok || !j.jeton) throw new Error(j.elevation || String(r.status));
        return garder(j);
      });
    });
  }

  function chargerWebAuthn() {
    if (window.RelaisWebAuthn) return Promise.resolve(window.RelaisWebAuthn);
    return new Promise(function (ok, ko) {
      var s = document.createElement('script');
      s.src = '/static/js/webauthn.js';
      s.onload = function () { ok(window.RelaisWebAuthn); };
      s.onerror = ko;
      document.head.appendChild(s);
    });
  }

  function poster(url, corps) {
    return window.fetch(url, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
      body: corps ? JSON.stringify(corps) : ''
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok) throw new Error(String(r.status));
        return j;
      });
    });
  }

  // brancher drives a revalidation dialog: returns a promise of the token,
  // rejected by "Annuler".
  function brancher(boite) {
    return new Promise(function (ok, ko) {
      var erreur = boite.querySelector('[data-elevation-erreur]');
      function echec() { if (erreur) erreur.hidden = false; }
      var form = boite.querySelector('form[data-elevation-code]');
      if (form) {
        form.addEventListener('submit', function (ev) {
          ev.preventDefault();
          if (erreur) erreur.hidden = true;
          demander(new URLSearchParams(new FormData(form)).toString()).then(ok, function () {
            form.reset();
            echec();
          });
        });
      }
      var pk = boite.querySelector('[data-elevation-passkey]');
      if (pk) {
        if (!window.PublicKeyCredential) pk.hidden = true;
        pk.addEventListener('click', function () {
          if (erreur) erreur.hidden = true;
          chargerWebAuthn().then(function (w) {
            return poster('/auth/elevate/passkey/options').then(function (o) {
              return w.obtenir(o.options).then(function (rep) {
                return poster('/auth/elevate/passkey', { defi: o.defi, reponse: rep });
              });
            });
          }).then(garder).then(ok, echec);
        });
      }
      var annuler = boite.querySelector('[data-elevation-annuler]');
      if (annuler) annuler.addEventListener('click', function () { ko(new Error('annule')); });
      // Escape on the modal window: like "Annuler".
      boite.addEventListener('cancel', function (ev) { ev.preventDefault(); ko(new Error('annule')); });
    });
  }

  // boite loads the translated revalidation dialog (GET /auth/elevate) and
  // opens it in a modal window (dialog.elevation: theme background,
  // veil behind), the focus in the code field.
  function boite() {
    return window.fetch('/auth/elevate', { credentials: 'same-origin', headers: { 'Accept': 'text/html' } })
      .then(function (r) { return r.text(); })
      .then(function (html) {
        var b = new DOMParser().parseFromString(html, 'text/html').querySelector('[data-elevation-boite]');
        if (!b) throw new Error('boite');
        var d = document.createElement('dialog');
        d.classList.add('elevation');
        d.appendChild(document.importNode(b, true));
        document.body.appendChild(d);
        d.showModal();
        var champ = d.querySelector('input[name="code"]');
        if (champ) champ.focus();
        var p = brancher(d);
        function fermer() { d.close(); d.remove(); }
        p.then(fermer, fermer);
        return p;
      });
  }

  // libre says (promise) whether the session obtains a token without a code.
  function libre() {
    return window.fetch('/auth/elevate/state', { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.ok ? r.json() : {}; })
      .then(function (j) { return !!j.libre; }, function () { return false; });
  }

  var enCours = null;
  // obtenir(stricte): stricte skips the code-less token.
  function obtenir(stricte) {
    var j = jeton();
    if (j && !stricte) return Promise.resolve(j);
    if (!enCours) {
      enCours = stricte ? boite() : libre().then(function (oui) { return oui ? demander('').catch(boite) : boite(); });
      enCours.then(function () { enCours = null; }, function () { enCours = null; });
    }
    return enCours;
  }

  function avecJeton(options, j) {
    var o = Object.assign({}, options || {});
    var h = new Headers(o.headers || {});
    if (j) h.set('X-Relais-Elevation', j);
    o.headers = h;
    return o;
  }

  // requise returns (promise) null if r does not ask for elevation,
  // otherwise {stricte: bool}.
  function requise(r) {
    if (r.status !== 403) return Promise.resolve(null);
    return r.clone().json().then(function (j) { return j.elevation === 'requise' ? { stricte: !!j.stricte } : null; }, function () { return null; });
  }

  function fetchEleve(url, options) {
    return window.fetch(url, avecJeton(options, jeton())).then(function (r) {
      return requise(r).then(function (e) {
        if (!e) return r;
        try { sessionStorage.removeItem(CLE); } catch (err) {}
        return obtenir(e.stricte).then(function (j) { return window.fetch(url, avecJeton(options, j)); });
      });
    });
  }

  function remplir(form, j) {
    // Never in the address (logs, history, Referer): a field of the
    // body, at the head of the form so that a multipart submission delivers it
    // before its files.
    var c = form.querySelector('input[name="elevation"]');
    if (!c) {
      c = document.createElement('input');
      c.type = 'hidden';
      c.name = 'elevation';
      form.insertBefore(c, form.firstChild);
    }
    c.value = j;
  }

  // The submission of a form under elevation is kept (address, method,
  // fields) for the time of a revalidation, to be replayed if the server
  // refuses the token. Never a form that carries a password or a
  // file: that one is to be resubmitted by hand.
  var REJEU = 'relais.elevation.envoi';
  function garderEnvoi(form, bouton) {
    try {
      sessionStorage.removeItem(REJEU);
      if (form.querySelector('input[type="password"],input[type="file"]')) return;
      var champs = [];
      new FormData(form, bouton || undefined).forEach(function (v, k) {
        if (k !== 'elevation' && typeof v === 'string') champs.push([k, v]);
      });
      var methode = (form.getAttribute('method') || 'get').toLowerCase() === 'post' ? 'post' : 'get';
      sessionStorage.setItem(REJEU, JSON.stringify({
        adresse: new URL(form.action, location.href).pathname, methode: methode, champs: champs, quand: Date.now()
      }));
    } catch (err) {}
  }
  // rejouer resubmits the kept submission if it targeted the current page,
  // less than two minutes ago; returns false otherwise.
  function rejouer(j) {
    var e = null;
    try {
      e = JSON.parse(sessionStorage.getItem(REJEU) || 'null');
      sessionStorage.removeItem(REJEU);
    } catch (err) {}
    if (!e || e.adresse !== location.pathname || Date.now() - e.quand > 120000 || !Array.isArray(e.champs)) return false;
    var f = document.createElement('form');
    f.method = e.methode === 'post' ? 'post' : 'get';
    f.action = e.adresse;
    f.hidden = true;
    e.champs.forEach(function (c) {
      var i = document.createElement('input');
      i.type = 'hidden';
      i.name = String(c[0]);
      i.value = String(c[1]);
      f.appendChild(i);
    });
    remplir(f, j);
    document.body.appendChild(f);
    f.submit();
    return true;
  }

  window.RelaisElevation = { jeton: jeton, obtenir: function () { return obtenir(false); }, fetch: fetchEleve };

  document.addEventListener('submit', function (ev) {
    var form = ev.target;
    if (!form.matches || !form.matches('form[data-elevation],form[data-elevation-si],form[data-elevation-change]')) return;
    // data-elevation-change="champ": elevation only when this select no
    // longer shows its value in the database (data-initial), or failing
    // that the choice the page was served with: a sheet redisplayed after
    // an input error shows the choice typed, not the stored one.
    var ch = form.getAttribute('data-elevation-change');
    if (ch && !form.hasAttribute('data-elevation')) {
      var s = form.elements[ch], o = s && s.options && s.options[s.selectedIndex];
      var initial = s && s.getAttribute && s.getAttribute('data-initial');
      if (initial !== null && initial !== undefined) {
        if (s.value === initial) return;
      } else if (!o || o.defaultSelected) return;
    }
    // data-elevation-si="champ=valeur": elevation only for this choice.
    var si = form.getAttribute('data-elevation-si');
    if (si && !form.hasAttribute('data-elevation')) {
      var p = si.split('='), c = form.elements[p[0]];
      if (!c || c.value !== p[1] || (c.type === 'checkbox' && !c.checked)) return;
    }
    var bouton = ev.submitter || null;
    var j = jeton();
    if (j) { remplir(form, j); garderEnvoi(form, bouton); return; }
    ev.preventDefault();
    // requestSubmit keeps the button that submitted (its name and value:
    // a picker's search is not a save); the token is there by then.
    obtenir().then(function (j) {
      remplir(form, j);
      garderEnvoi(form, bouton);
      if (bouton && form.requestSubmit) form.requestSubmit(bouton); else form.submit();
    }, function () {});
  }, true);

  document.addEventListener('DOMContentLoaded', function () {
    var b = document.querySelector('[data-elevation-requise]');
    if (!b) return;
    brancher(b).then(function (j) { if (!rejouer(j)) history.back(); }, function () {
      try { sessionStorage.removeItem(REJEU); } catch (err) {}
      history.back();
    });
  });
})();
