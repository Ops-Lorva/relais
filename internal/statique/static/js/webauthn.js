// Passkeys (WebAuthn) without dependencies. window.RelaisWebAuthn:
// creer(options) and obtenir(options) call navigator.credentials with
// the hub's JSON options and return the response ready to post;
// poster(url, corps, entetes) posts JSON and returns the read response.
// Also wires the [data-passkey] elements (attributes data-options,
// data-url, data-erreur):
//   - "connexion" and "verification": button that verifies a passkey
//     then follows {"redirection"};
//   - "inscription": form (nom field) that enrols a passkey;
//     {"codes": true} posts the [data-passkey-codes] form.
// On the login page, if the browser can offer them, the
// passkeys also appear in the suggestions of the e-mail field
// (autocomplete "webauthn", mediation "conditional").
// The options are requested through RelaisElevation.fetch if it exists (elevation
// token required to add a factor). Errors are displayed in
// [data-passkey-erreur].
(function () {
  function versOctets(b64url) {
    var b64 = b64url.replace(/-/g, '+').replace(/_/g, '/');
    while (b64.length % 4) b64 += '=';
    var s = atob(b64), o = new Uint8Array(s.length);
    for (var i = 0; i < s.length; i++) o[i] = s.charCodeAt(i);
    return o.buffer;
  }
  function versTexte(buf) {
    if (!buf) return null;
    var o = new Uint8Array(buf), s = '';
    for (var i = 0; i < o.length; i++) s += String.fromCharCode(o[i]);
    return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function listeIds(l) {
    return (l || []).map(function (c) {
      var d = Object.assign({}, c);
      d.id = versOctets(c.id);
      return d;
    });
  }

  function creer(options) {
    var pk = Object.assign({}, options.publicKey);
    pk.challenge = versOctets(pk.challenge);
    pk.user = Object.assign({}, pk.user, { id: versOctets(pk.user.id) });
    pk.excludeCredentials = listeIds(pk.excludeCredentials);
    return navigator.credentials.create({ publicKey: pk }).then(function (c) {
      return {
        id: c.id, rawId: versTexte(c.rawId), type: c.type,
        response: {
          clientDataJSON: versTexte(c.response.clientDataJSON),
          attestationObject: versTexte(c.response.attestationObject),
          transports: c.response.getTransports ? c.response.getTransports() : []
        },
        clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {}
      };
    });
  }

  // obtenir requests a passkey; plus (optional) is added to the request
  // (mediation, signal).
  function obtenir(options, plus) {
    var pk = Object.assign({}, options.publicKey);
    pk.challenge = versOctets(pk.challenge);
    pk.allowCredentials = listeIds(pk.allowCredentials);
    return navigator.credentials.get(Object.assign({ publicKey: pk }, plus)).then(function (c) {
      return {
        id: c.id, rawId: versTexte(c.rawId), type: c.type,
        response: {
          clientDataJSON: versTexte(c.response.clientDataJSON),
          authenticatorData: versTexte(c.response.authenticatorData),
          signature: versTexte(c.response.signature),
          userHandle: versTexte(c.response.userHandle)
        },
        clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {}
      };
    });
  }

  function poster(url, corps) {
    var o = {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
      body: corps === undefined ? '' : JSON.stringify(corps)
    };
    var f = window.RelaisElevation ? window.RelaisElevation.fetch : window.fetch.bind(window);
    return f(url, o).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (j) {
        if (!r.ok) throw new Error(j.erreur || String(r.status));
        return j;
      });
    });
  }

  function erreur(el, oui) {
    var e = document.querySelector('[data-passkey-erreur]');
    if (!e) return;
    e.textContent = el.dataset.erreur || '';
    e.hidden = !oui;
  }

  function suivre(j) {
    if (j.codes) {
      var f = document.querySelector('form[data-passkey-codes]');
      if (f) { f.submit(); return; }
    }
    location.assign(j.redirection || location.pathname);
  }

  // proposition: the pending request for the e-mail field's
  // suggestions, { abandon: AbortController, depuis: ms }. The challenge lives 5 min
  // on the hub: it is renewed on returning to the field after 4 min.
  var proposition = null;
  var DUREE_PROPOSITION = 4 * 60 * 1000;

  function abandonnerProposition() {
    if (proposition) proposition.abandon.abort();
    proposition = null;
  }

  // proposer requests a challenge and hands it to the browser, which offers the
  // passkey among its suggestions; an abort or nothing chosen is
  // silent, only a refusal by the hub is displayed.
  function proposer(el) {
    abandonnerProposition();
    var p = { abandon: new AbortController(), depuis: Date.now() };
    proposition = p;
    poster(el.dataset.options).then(function (o) {
      if (p.abandon.signal.aborted) return;
      return obtenir(o.options, { mediation: 'conditional', signal: p.abandon.signal }).then(function (rep) {
        if (proposition === p) proposition = null;
        return poster(el.dataset.url, { defi: o.defi, reponse: rep }).then(suivre, function () { erreur(el, true); });
      }, function () {});
    }, function () {});
  }

  function proposerSiPossible(el) {
    var champ = document.querySelector('input[autocomplete~="webauthn"]');
    var pkc = window.PublicKeyCredential;
    if (!champ || !window.AbortController || !pkc || !pkc.isConditionalMediationAvailable) return;
    pkc.isConditionalMediationAvailable().then(function (oui) {
      if (!oui) return;
      proposer(el);
      champ.addEventListener('focus', function () {
        if (!proposition || Date.now() - proposition.depuis > DUREE_PROPOSITION) proposer(el);
      });
    }, function () {});
  }

  function verifier(el) {
    // A single WebAuthn request at a time: the button goes before the
    // offer.
    abandonnerProposition();
    erreur(el, false);
    poster(el.dataset.options).then(function (o) {
      return obtenir(o.options).then(function (rep) {
        return poster(el.dataset.url, { defi: o.defi, reponse: rep });
      });
    }).then(suivre, function () { erreur(el, true); });
  }

  function inscrire(form) {
    erreur(form, false);
    var nom = form.elements.nom ? form.elements.nom.value : '';
    poster(form.dataset.options).then(function (o) {
      return creer(o.options).then(function (rep) {
        return poster(form.dataset.url, { defi: o.defi, nom: nom, reponse: rep });
      });
    }).then(suivre, function () { erreur(form, true); });
  }

  window.RelaisWebAuthn = { creer: creer, obtenir: obtenir, poster: poster };

  document.addEventListener('DOMContentLoaded', function () {
    var possible = !!(window.PublicKeyCredential && navigator.credentials);
    // Login page without WebAuthn: the separator goes with the button,
    // the form's button becomes primary again.
    var suite = document.querySelector('[data-passkey-suite]');
    if (suite && !possible) {
      suite.hidden = true;
      var envoi = document.querySelector('form [type="submit"]');
      if (envoi) envoi.classList.add('pri');
    }
    document.querySelectorAll('[data-passkey]').forEach(function (el) {
      if (!possible) { el.hidden = true; return; }
      if (el.tagName === 'FORM') {
        el.addEventListener('submit', function (ev) { ev.preventDefault(); inscrire(el); });
      } else {
        el.addEventListener('click', function () { verifier(el); });
        if (el.dataset.passkey === 'connexion') proposerSiPossible(el);
      }
    });
  });
})();
