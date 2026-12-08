// Revalidation par onglet. window.RelaisElevation :
//   jeton()   : jeton d'élévation valable de l'onglet, ou null ;
//   obtenir() : promesse d'un jeton : celui de l'onglet, sinon un jeton
//               demandé sans code si GET /auth/elevate/state le permet
//               (session ouverte par passkey), sinon après la boîte de
//               revalidation (code ou passkey). Jamais de POST sans code
//               qui serait refusé : il entamerait le quota de saisie ;
//   fetch(url, options) : fetch qui porte le jeton en X-Relais-Elevation
//               et, sur 403 {"elevation":"requise"}, revalide et réessaie.
// Le jeton est gardé en sessionStorage, donc propre à l'onglet. Les
// formulaires [data-elevation] reçoivent le jeton dans un champ
// « elevation » avant d'être envoyés. Une page [data-elevation-requise]
// (jeton refusé par le serveur) ouvre la revalidation puis rejoue
// l'envoi qui l'a amenée, sinon revient en arrière.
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

  // brancher anime une boîte de revalidation : rend une promesse du jeton,
  // rejetée par « Annuler ».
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
      // Échap sur la fenêtre modale : comme « Annuler ».
      boite.addEventListener('cancel', function (ev) { ev.preventDefault(); ko(new Error('annule')); });
    });
  }

  // boite charge la boîte de revalidation traduite (GET /auth/elevate) et
  // l'ouvre dans une fenêtre modale (dialog.elevation : fond du thème,
  // voile derrière), le focus dans le champ du code.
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

  // libre dit (promesse) si la session obtient un jeton sans code.
  function libre() {
    return window.fetch('/auth/elevate/state', { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
      .then(function (r) { return r.ok ? r.json() : {}; })
      .then(function (j) { return !!j.libre; }, function () { return false; });
  }

  var enCours = null;
  function obtenir() {
    var j = jeton();
    if (j) return Promise.resolve(j);
    if (!enCours) {
      enCours = libre().then(function (oui) { return oui ? demander('').catch(boite) : boite(); });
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

  function requise(r) {
    if (r.status !== 403) return Promise.resolve(false);
    return r.clone().json().then(function (j) { return j.elevation === 'requise'; }, function () { return false; });
  }

  function fetchEleve(url, options) {
    return window.fetch(url, avecJeton(options, jeton())).then(function (r) {
      return requise(r).then(function (oui) {
        if (!oui) return r;
        try { sessionStorage.removeItem(CLE); } catch (err) {}
        return obtenir().then(function (j) { return window.fetch(url, avecJeton(options, j)); });
      });
    });
  }

  function remplir(form, j) {
    // Jamais dans l'adresse (journaux, historique, Referer) : un champ du
    // corps, en tête du formulaire pour qu'un envoi multipart le livre
    // avant ses fichiers.
    var c = form.querySelector('input[name="elevation"]');
    if (!c) {
      c = document.createElement('input');
      c.type = 'hidden';
      c.name = 'elevation';
      form.insertBefore(c, form.firstChild);
    }
    c.value = j;
  }

  // L'envoi d'un formulaire sous élévation est gardé (adresse, méthode,
  // champs) le temps d'une revalidation, pour être rejoué si le serveur
  // refuse le jeton. Jamais un formulaire qui porte un mot de passe ou un
  // fichier : celui-là est à renvoyer à la main.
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
  // rejouer renvoie l'envoi gardé s'il visait la page courante, depuis
  // moins de deux minutes ; rend faux sinon.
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

  window.RelaisElevation = { jeton: jeton, obtenir: obtenir, fetch: fetchEleve };

  document.addEventListener('submit', function (ev) {
    var form = ev.target;
    if (!form.matches || !form.matches('form[data-elevation],form[data-elevation-si]')) return;
    // data-elevation-si="champ=valeur" : élévation seulement pour ce choix.
    var si = form.getAttribute('data-elevation-si');
    if (si && !form.hasAttribute('data-elevation')) {
      var p = si.split('='), c = form.elements[p[0]];
      if (!c || c.value !== p[1] || (c.type === 'checkbox' && !c.checked)) return;
    }
    var bouton = ev.submitter || null;
    var j = jeton();
    if (j) { remplir(form, j); garderEnvoi(form, bouton); return; }
    ev.preventDefault();
    obtenir().then(function (j) { remplir(form, j); garderEnvoi(form, bouton); form.submit(); }, function () {});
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
