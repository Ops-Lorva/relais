// A box's Web tab: screen of a browser of the box, or of relais-screen
// next to the hub, opened on the page of a device, displayed by noVNC.
// [data-web] (attributes data-boitier and translated labels data-opening,
// data-closed, data-failed, data-refused) receives the screen; the
// [data-web-barre] form carries the address (url field), the state
// ([data-etat]) and the buttons [data-action="arriere|avant|actualiser|
// arreter|fermer"]. The bar keeps every button whether a screen is open
// or not: those that need one are disabled meanwhile.
// Opening first requests an elevation token from elevation.js, passed as
// a subprotocol of /ws/web. An end signalled by the hub arrives as close
// code 4000, its reason already translated.
//
// Each opening names its screen with a random id (?screen=); when the hub
// serves its navigation channel (/ws/web/nav, relais-screen's control),
// the bar becomes the screen's: the address of the page in front, scheme
// included, follows every navigation; [data-nav] (back, forward, reload,
// stop) follows the page and [data-identifiants] (the site's credentials,
// typed by the hub after a confirmation that names the target host) is
// enabled: it shows those attached to the page's host, all of them on
// [data-credentials-all] or when none is. A page that asks for an HTTP
// authentication (Basic, Digest) puts it forward, the authentication's
// origin and realm as its title: the credential chosen answers it
// (/web/auth) instead of being typed into the page. Without it (screen of the box, older relais-screen), back and
// reload send the box browser's shortcuts. [data-favoris] opens the site's
// bookmarks and the addresses of its devices, and adds the page in front.
import RFB from '../vendor/novnc/core/rfb.js';

const el = document.querySelector('[data-web]');
const barre = document.querySelector('[data-web-barre]');
if (el && barre) {
  const champ = barre.elements.url;
  const etat = barre.querySelector('[data-etat]');
  const boutons = {};
  ['fermer', 'arriere', 'avant', 'actualiser', 'arreter'].forEach((a) => {
    boutons[a] = barre.querySelector('[data-action="' + a + '"]');
  });
  const nonVerifie = barre.querySelector('[data-unverified]');
  const favoris = barre.querySelector('[data-favoris]');
  const identifiants = barre.querySelector('[data-identifiants]');
  const dialogue = document.querySelector('[data-fill-dialog]');
  const resume = identifiants ? identifiants.querySelector('summary') : null;
  const moiMeme = identifiants ? identifiants.querySelector('[data-auth-myself]') : null;
  let rfb = null;
  let connecte = false;
  // nav: the navigation channel of the current screen; page: its state.
  let nav = null;
  let page = null;
  // onglet: the id of the screen being opened or open, '' when none; an
  // opening whose id is no longer onglet was replaced or cancelled.
  let onglet = '';
  // mode: how the open screen is driven, known once its navigation channel
  // opened ('nav') or failed ('touches'); '' until then.
  let mode = '';

  // actif enables or disables a control of the bar; a disabled menu
  // closes and goes inert: no focus, no click, no key.
  const actif = (b, oui) => {
    if (!b) return;
    if (b.tagName === 'DETAILS') {
      const s = b.querySelector('summary');
      b.inert = !oui;
      if (oui) {
        s.removeAttribute('aria-disabled');
      } else {
        s.setAttribute('aria-disabled', 'true');
        b.open = false;
      }
      return;
    }
    b.disabled = !oui;
    if (oui) b.removeAttribute('aria-disabled');
    else b.setAttribute('aria-disabled', 'true');
  };

  // dire shows a state message, in full on its own line under the bar.
  const dire = (texte) => {
    etat.textContent = texte;
    etat.title = texte;
  };

  // montrer sets the bar for a screen open (oui) or not. Close also
  // cancels an opening; the other buttons wait for the screen and its
  // mode. Without the navigation channel, back stays usable, forward
  // unknown.
  const montrer = (oui) => {
    actif(boutons.fermer, oui || onglet !== '');
    oui = oui && mode !== '';
    actif(boutons.arriere, oui && (nav ? !!(page && page.back) : true));
    actif(boutons.avant, oui && !!nav && !!(page && page.forward));
    actif(boutons.actualiser, oui);
    if (!(oui && nav && page && page.loading)) {
      boutons.arreter.hidden = true;
      boutons.actualiser.hidden = false;
    }
    actif(identifiants, oui && !!nav);
    if (!(oui && nav)) {
      nonVerifie.hidden = true;
      demande(null);
    }
  };

  // demande puts the credentials forward while the page asks for an HTTP
  // authentication (s.auth), its origin and realm as their title, with
  // the entry that leaves it to the browser's own box.
  function demande(s) {
    if (!resume) return;
    const a = s && s.auth ? s.auth + (s.realm ? ' · ' + s.realm : '') : '';
    resume.classList.toggle('pri', !!a);
    resume.title = a;
    if (moiMeme) moiMeme.hidden = !a;
  }

  // A disabled menu does not open, even from a script.
  [favoris, identifiants].forEach((d) => {
    if (d) d.addEventListener('toggle', () => { if (d.inert && d.open) d.open = false; });
  });

  const nouvelId = () => {
    const b = new Uint8Array(16);
    crypto.getRandomValues(b);
    return Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  };

  function fermerNav() {
    if (!nav) return;
    const n = nav;
    nav = null;
    page = null;
    try { n.close(); } catch (e) { /* already closed */ }
  }

  function fermer() {
    onglet = '';
    mode = '';
    fermerNav();
    if (!rfb) return;
    const r = rfb;
    rfb = null;
    try { r.disconnect(); } catch (e) { /* already closed */ }
  }

  function fin(texte) {
    fermerNav();
    onglet = '';
    mode = '';
    rfb = null;
    connecte = false;
    montrer(false);
    dire(texte);
    el.replaceChildren();
  }

  // afficher shows the state of the page in front.
  function afficher(s) {
    page = s;
    // Not while the technician types an address.
    if (document.activeElement !== champ) champ.value = s.url || '';
    actif(boutons.arriere, !!s.back);
    actif(boutons.avant, !!s.forward);
    boutons.arreter.hidden = !s.loading;
    boutons.actualiser.hidden = !!s.loading;
    nonVerifie.hidden = !s.unverified;
    demande(s);
  }

  function envoyer(m) {
    if (nav && nav.readyState === WebSocket.OPEN) nav.send(JSON.stringify(m));
  }

  // brancher opens the navigation channel of the screen of id.
  function brancher(id) {
    const url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + '/ws/web/nav?device=' +
      encodeURIComponent(el.dataset.boitier) + '&screen=' + encodeURIComponent(id);
    const ws = new WebSocket(url);
    ws.addEventListener('open', () => {
      if (onglet !== id || !rfb) { ws.close(); return; }
      nav = ws;
      mode = 'nav';
      montrer(true);
    });
    ws.addEventListener('message', (e) => {
      if (nav !== ws) return;
      let m;
      try { m = JSON.parse(e.data); } catch (err) { return; }
      if (m.state) afficher(m.state);
      if (m.refused) dire(el.dataset.refused);
    });
    ws.addEventListener('close', () => {
      // Never opened: the screen has no channel, its buttons send keys.
      if (nav !== ws) {
        if (onglet === id && rfb && mode === '') {
          mode = 'touches';
          montrer(true);
        }
        return;
      }
      nav = null;
      page = null;
      mode = 'touches';
      if (rfb) montrer(true);
    });
  }

  // ouvrir opens a screen on adresse, replacing the current one or the
  // opening in progress.
  function ouvrir(adresse) {
    fermer();
    connecte = false;
    el.replaceChildren();
    dire(el.dataset.opening);
    onglet = nouvelId();
    const id = onglet;
    montrer(false);
    const elevation = window.RelaisElevation ? window.RelaisElevation.obtenir() : Promise.resolve('');
    elevation.then((jeton) => {
      // Replaced or cancelled meanwhile.
      if (onglet !== id) return;
      const r = el.getBoundingClientRect();
      const url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + '/ws/web?device=' +
        encodeURIComponent(el.dataset.boitier) + '&url=' + encodeURIComponent(adresse) +
        '&w=' + Math.round(r.width) + '&h=' + Math.round(r.height) + '&screen=' + id;
      // The elevation token goes as a subprotocol, never in the address.
      const ws = jeton ? new WebSocket(url, ['relais', 'relais.elevation.' + jeton]) : new WebSocket(url);
      const moi = new RFB(el, ws, {});
      rfb = moi;
      moi.scaleViewport = true;
      moi.resizeSession = false;
      moi.focusOnClick = true;
      moi.background = getComputedStyle(el).backgroundColor;
      moi.addEventListener('connect', () => {
        if (rfb !== moi) return;
        connecte = true;
        dire('');
        montrer(true);
        brancher(id);
        moi.focus();
      });
      ws.addEventListener('close', (e) => {
        // Closed from here (button, new opening): nothing more to say.
        if (rfb !== moi) return;
        const etait = connecte;
        fin(e.code === 4000 && e.reason ? e.reason : (etait ? el.dataset.closed : el.dataset.failed));
      });
      const q = new URLSearchParams(location.search);
      q.set('url', adresse);
      history.replaceState(null, '', location.pathname + '?' + q.toString());
    }, () => {
      if (onglet !== id) return;
      onglet = '';
      montrer(false);
      dire('');
    });
  }

  // aller goes to an address: in the screen when it has its channel,
  // otherwise in a new screen.
  function aller(a) {
    if (nav && rfb) {
      dire('');
      envoyer({ op: 'navigate', url: a });
      if (rfb) rfb.focus();
    } else {
      ouvrir(a);
    }
  }

  barre.addEventListener('submit', (e) => {
    e.preventDefault();
    const a = champ.value.trim();
    if (a) aller(a);
    champ.blur();
  });
  champ.addEventListener('blur', () => { if (page && nav) champ.value = page.url || ''; });
  champ.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && page) { champ.value = page.url || ''; champ.blur(); }
  });
  boutons.fermer.addEventListener('click', () => {
    fermer();
    fin(el.dataset.closed);
    champ.focus();
  });
  // Without the navigation channel, Alt+Left and F5: the shortcuts of the
  // box's browser.
  const touches = {
    back: () => {
      rfb.sendKey(0xFFE9, 'AltLeft', true);
      rfb.sendKey(0xFF51, 'ArrowLeft');
      rfb.sendKey(0xFFE9, 'AltLeft', false);
    },
    reload: () => rfb.sendKey(0xFFC2, 'F5'),
  };
  [['arriere', 'back'], ['avant', 'forward'], ['actualiser', 'reload'], ['arreter', 'stop']].forEach(([b, op]) => {
    boutons[b].addEventListener('click', () => {
      if (!rfb) return;
      if (nav) envoyer({ op });
      else if (touches[op]) touches[op]();
      rfb.focus();
    });
  });

  // Bookmarks.
  if (favoris) {
    const liste = favoris.querySelector('[data-bookmarks]');
    const aucun = favoris.querySelector('[data-bookmarks-none]');
    const ajout = favoris.querySelector('[data-bookmark-add]');
    const base = '/sites/' + encodeURIComponent(favoris.dataset.site) + '/web-bookmarks';
    const poster = (url, corps) => fetch(url, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' },
      body: new URLSearchParams(corps || {}).toString(),
    });
    const ligne = (b) => {
      const l = document.createElement('span');
      l.className = 'prow';
      const o = document.createElement('button');
      o.type = 'button';
      o.className = 'btn sm webfav';
      o.dataset.open = b.url;
      o.title = b.url;
      o.textContent = b.name;
      l.append(o);
      if (ajout) {
        const x = document.createElement('button');
        x.type = 'button';
        x.className = 'btn sm';
        x.dataset.bookmarkRemove = b.id;
        x.textContent = '×';
        x.title = ajout.dataset.removeLabel;
        x.setAttribute('aria-label', ajout.dataset.removeLabel);
        l.append(x);
      }
      return l;
    };
    favoris.addEventListener('click', (e) => {
      const o = e.target.closest('[data-open]');
      if (o) {
        favoris.open = false;
        champ.value = o.dataset.open;
        aller(o.dataset.open);
        return;
      }
      const x = e.target.closest('[data-bookmark-remove]');
      if (x) {
        poster(base + '/' + encodeURIComponent(x.dataset.bookmarkRemove) + '/retire').then((r) => {
          if (!r.ok) return;
          x.closest('.prow').remove();
          aucun.hidden = !!liste.querySelector('.prow');
        });
        return;
      }
      if (e.target.closest('[data-action="marquer"]')) marquer();
    });
    const marquer = () => {
      const adresse = page && page.url ? page.url : champ.value.trim();
      if (!adresse) return;
      const nom = ajout.querySelector('input');
      poster(base, { name: nom.value.trim(), url: adresse }).then((r) => r.json().catch(() => ({})).then((j) => {
        if (!r.ok || !j.id) { dire(j.error || el.dataset.refused); return; }
        liste.append(ligne(j));
        aucun.hidden = true;
        nom.value = '';
      })).catch(() => {});
    };
    if (ajout) {
      ajout.querySelector('input').addEventListener('keydown', (e) => {
        if (e.key === 'Enter') { e.preventDefault(); marquer(); }
      });
    }
  }

  // Credentials: those attached to the host of the page, or of the HTTP
  // authentication it asks for.
  if (identifiants && dialogue) {
    const liste = identifiants.querySelector('[data-credentials]');
    const tout = identifiants.querySelector('[data-credentials-all]');
    // destination: the origin a credential goes to, '' for none.
    const destination = () => {
      if (!page) return '';
      if (page.auth) return page.auth;
      try {
        const u = new URL(page.url);
        if (u.protocol === 'http:' || u.protocol === 'https:') return u.origin;
      } catch (err) { /* not an address */ }
      return '';
    };
    // canonique: host as the address parser writes it (case, IPv6), '' if
    // it is none.
    const canonique = (h) => {
      try {
        return new URL('http://' + (h.includes(':') ? '[' + h + ']' : h) + '/').hostname.replace(/^\[|\]$/g, '');
      } catch (err) {
        return '';
      }
    };
    // couvre: an entry of data-hosts (host, host:port, [host]:port) names
    // the host of u, and its port when it has one.
    const couvre = (entree, u) => {
      let h = entree;
      let p = '';
      const m = /^\[(.*)\](?::(\d+))?$/.exec(entree);
      if (m) {
        h = m[1];
        p = m[2] || '';
      } else if (entree.split(':').length === 2) {
        [h, p] = entree.split(':');
      }
      const port = u.port || (u.protocol === 'https:' ? '443' : '80');
      h = canonique(h);
      return h !== '' && h === canonique(u.hostname.replace(/^\[|\]$/g, '')) && (!p || p === port);
    };
    const filtrer = (tous) => {
      let u = null;
      try { u = new URL(destination()); } catch (err) { /* not an address */ }
      const l = Array.from(liste.querySelectorAll('[data-credential]'));
      const lies = u ? l.filter((b) => (b.dataset.hosts || '').split(' ').some((h) => h && couvre(h, u))) : [];
      const garder = !tous && lies.length > 0;
      l.forEach((b) => { b.hidden = garder && !lies.includes(b); });
      if (tout) tout.hidden = !garder || lies.length === l.length;
    };
    identifiants.addEventListener('toggle', () => {
      if (identifiants.open && page) filtrer(false);
    });
    if (tout) tout.addEventListener('click', () => filtrer(true));
    if (moiMeme) {
      moiMeme.addEventListener('click', () => {
        identifiants.open = false;
        envoyer({ op: 'auth-release' });
      });
    }
    liste.addEventListener('click', (e) => {
      const b = e.target.closest('[data-credential]');
      if (!b || !page || !nav) return;
      identifiants.open = false;
      const origine = destination();
      const auth = !!page.auth;
      if (!origine) { dire(identifiants.dataset.nofield); return; }
      const morceaux = identifiants.dataset.confirm.split('%s');
      // The target in full; an http page's scheme stands out.
      const question = dialogue.querySelector('[data-fill-question]');
      question.textContent = morceaux[0] + b.dataset.name + (morceaux[1] || '');
      const cible = document.createElement('span');
      cible.className = 'mono';
      if (origine.startsWith('http://')) {
        const schema = document.createElement('b');
        schema.className = 'ko';
        schema.textContent = 'http://';
        cible.append(schema, origine.slice('http://'.length));
      } else {
        cible.textContent = origine;
      }
      question.append(cible, morceaux[2] || '');
      const id = onglet;
      dialogue.returnValue = '';
      dialogue.addEventListener('close', () => {
        if (dialogue.returnValue !== 'oui' || id !== onglet) { if (rfb) rfb.focus(); return; }
        const corps = new URLSearchParams({ screen: id, credential: b.dataset.credential, origin: origine });
        const options = {
          method: 'POST', credentials: 'same-origin', body: corps.toString(),
          headers: { 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' },
        };
        const f = window.RelaisElevation ? window.RelaisElevation.fetch : fetch;
        f('/devices/' + encodeURIComponent(el.dataset.boitier) + (auth ? '/web/auth' : '/web/fill'), options)
          .then((r) => r.json().catch(() => ({})))
          .then((j) => {
            const d = identifiants.dataset;
            const textes = { done: auth ? d.authDone : d.done, origin: auth ? d.authOrigin : d.origin, nofield: d.nofield, limit: d.limit };
            dire(textes[j.fill] || identifiants.dataset.failed);
            if (rfb) rfb.focus();
          }, () => { dire(identifiants.dataset.failed); });
      }, { once: true });
      dialogue.showModal();
    });
  }

  window.addEventListener('pagehide', fermer);
  if (champ.value.trim()) ouvrir(champ.value.trim());
}
