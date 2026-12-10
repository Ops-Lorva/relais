// A box's Web tab: screen of a browser of the box opened on the
// page of a device, displayed by noVNC. [data-web] (attributes
// data-boitier and translated labels data-opening, data-closed,
// data-failed) receives the screen; the [data-web-barre] form carries
// the address (url field), the state ([data-etat]) and the buttons
// [data-action="retour|recharger|fermer"]. Opening first requests an
// elevation token from elevation.js, passed as a subprotocol of /ws/web.
// An end signalled by the hub arrives as close code 4000, its reason
// already translated.
import RFB from '../vendor/novnc/core/rfb.js';

const el = document.querySelector('[data-web]');
const barre = document.querySelector('[data-web-barre]');
if (el && barre) {
  const champ = barre.elements.url;
  const etat = barre.querySelector('[data-etat]');
  const boutons = {};
  ['retour', 'recharger', 'fermer'].forEach((a) => { boutons[a] = barre.querySelector('[data-action="' + a + '"]'); });
  let rfb = null;
  let connecte = false;

  const montrer = (oui) => { Object.values(boutons).forEach((b) => { b.hidden = !oui; }); };

  function fermer() {
    if (!rfb) return;
    const r = rfb;
    rfb = null;
    try { r.disconnect(); } catch (e) { /* already closed */ }
  }

  function fin(texte) {
    rfb = null;
    connecte = false;
    montrer(false);
    etat.textContent = texte;
    el.replaceChildren();
  }

  function ouvrir(adresse) {
    fermer();
    el.replaceChildren();
    etat.textContent = el.dataset.opening;
    const elevation = window.RelaisElevation ? window.RelaisElevation.obtenir() : Promise.resolve('');
    elevation.then((jeton) => {
      const r = el.getBoundingClientRect();
      const url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host + '/ws/web?device=' +
        encodeURIComponent(el.dataset.boitier) + '&url=' + encodeURIComponent(adresse) +
        '&w=' + Math.round(r.width) + '&h=' + Math.round(r.height);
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
        etat.textContent = '';
        montrer(true);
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
    }, () => { etat.textContent = ''; });
  }

  barre.addEventListener('submit', (e) => {
    e.preventDefault();
    const a = champ.value.trim();
    if (a) ouvrir(a);
  });
  boutons.fermer.addEventListener('click', () => { fermer(); fin(el.dataset.closed); });
  // Alt+Left then F5: the shortcuts of the box's browser.
  boutons.retour.addEventListener('click', () => {
    if (!rfb) return;
    rfb.sendKey(0xFFE9, 'AltLeft', true);
    rfb.sendKey(0xFF51, 'ArrowLeft');
    rfb.sendKey(0xFFE9, 'AltLeft', false);
    rfb.focus();
  });
  boutons.recharger.addEventListener('click', () => {
    if (!rfb) return;
    rfb.sendKey(0xFFC2, 'F5');
    rfb.focus();
  });
  window.addEventListener('pagehide', fermer);
  if (champ.value.trim()) ouvrir(champ.value.trim());
}
