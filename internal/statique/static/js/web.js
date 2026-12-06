// Onglet Web d'un boîtier : écran d'un navigateur du boîtier ouvert sur la
// page d'un équipement, affiché par noVNC. [data-web] (attributs
// data-boitier et libellés traduits data-opening, data-closed,
// data-failed) reçoit l'écran ; le formulaire [data-web-barre] porte
// l'adresse (champ url), l'état ([data-etat]) et les boutons
// [data-action="retour|recharger|fermer"]. L'ouverture demande d'abord un
// jeton d'élévation à elevation.js, passé en sous-protocole de /ws/web.
// Une fin signalée par le hub arrive en code de fermeture 4000, sa raison
// déjà traduite.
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
    try { r.disconnect(); } catch (e) { /* déjà fermé */ }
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
      // Le jeton d'élévation part en sous-protocole, jamais dans l'adresse.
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
        // Fermé d'ici (bouton, nouvelle ouverture) : rien à dire de plus.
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
  // Alt+Gauche puis F5 : les raccourcis du navigateur du boîtier.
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
