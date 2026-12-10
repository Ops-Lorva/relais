// Serial console, the box's shell or SSH address in the browser. For
// each [data-terminal] (attributes data-boitier, data-port, data-type="shell"
// without a port, or data-ssh="<adresse>", and the translated labels
// data-connect, data-reconnect and data-closed), opens /ws/terminal on
// arrival and attaches an xterm to it. Revalidation cancelled before any
// session: "Se connecter", without "Session fermée".
// In the neighbouring .termbar: [data-etat] receives the keyboard state or the
// end reason, texts translated by the hub, the buttons
// [data-action="main|rendre|break"] drive the room; they arrive in
// the room's expected state (hidden attribute set by the hub) and are only
// changed by the received state. An SSH address only
// opens on a click on [data-action="ouvrir"], with the credential chosen
// in [data-identifiant] (empty: typed by hand in the terminal); this
// button is also used to reconnect. Requires xterm.js and addon-fit.js
// loaded before this file. Opening first requests an elevation
// token from elevation.js (the tab's revalidation).
(function () {
  var encodeur = new TextEncoder();

  function couleurs(el) {
    var s = getComputedStyle(el);
    var fond = s.getPropertyValue('--term').trim() || '#0F1418';
    var encre = s.getPropertyValue('--term-ink').trim() || '#C9D6DF';
    return { background: fond, foreground: encre, cursor: encre, cursorAccent: fond };
  }

  // controle returns the control byte of a Ctrl+key keydown, or '' to
  // leave the key to xterm. Drawn from key (failing that code), never from
  // keyCode: Safari gives keyCode 13 for Ctrl+C (0x03 there is the keypad
  // Enter) and 0 for Ctrl+O or Ctrl+X, which xterm turned into Enter or nothing.
  function controle(e) {
    if (e.type !== 'keydown' || !e.ctrlKey || e.altKey || e.metaKey) return '';
    var k = e.key || '';
    if (k.length === 1 && /[a-z]/i.test(k)) {
      if (e.shiftKey) return '';
    } else if (/^Key[A-Z]$/.test(e.code || '') && k.length === 1 && !/[\x00-\x7f]/.test(k)) {
      // Non-Latin layout: the letter of the physical key.
      if (e.shiftKey) return '';
      k = e.code.charAt(3);
    } else if (k.length !== 1 || '@[\\]^_ '.indexOf(k) < 0) {
      return '';
    }
    return String.fromCharCode(k.toUpperCase().charCodeAt(0) & 31);
  }

  function montrer(b, oui) {
    if (b) b.hidden = !oui;
  }

  function barreDe(el) {
    var n = el.previousElementSibling;
    while (n && !n.classList.contains('termbar')) n = n.previousElementSibling;
    if (!n) {
      n = el.nextElementSibling;
      while (n && !n.classList.contains('termbar')) n = n.nextElementSibling;
    }
    return n || document.createElement('div');
  }

  function demarrer(el) {
    var barre = barreDe(el);
    var etat = barre.querySelector('[data-etat]') || document.createElement('span');
    var boutons = {};
    ['main', 'rendre', 'break'].forEach(function (a) {
      boutons[a] = barre.querySelector('[data-action="' + a + '"]');
    });
    var ssh = el.dataset.ssh || '';
    var identifiant = ssh ? barre.querySelector('[data-identifiant]') : null;
    var reconnecter = ssh ? barre.querySelector('[data-action="ouvrir"]') : null;
    var cree = !reconnecter;
    if (cree) {
      reconnecter = document.createElement('button');
      reconnecter.type = 'button';
      reconnecter.className = 'btn';
      reconnecter.textContent = el.dataset.connect || el.dataset.reconnect || 'Connect';
      montrer(reconnecter, false);
      (barre.querySelector('.hold') || barre).appendChild(reconnecter);
    }
    // ouverte: a session has been opened on this page; the button goes
    // from "Se connecter" to "Reconnecter".
    var ouverte = false;
    function choisir(oui) {
      montrer(reconnecter, oui);
      if (identifiant) identifiant.disabled = !oui;
    }

    // xterm lives in a host set by the style sheet on the content area
    // of .term, which takes the free height down to the bottom of the
    // window from the first render (relais.css): nothing to size here,
    // and the host does not weigh on the size of .term (fit without a loop).
    el.textContent = '';
    var hote = document.createElement('div');
    hote.style.overflow = 'hidden';
    el.appendChild(hote);
    var term = new Terminal({
      fontFamily: '"JetBrains Mono", monospace',
      fontSize: 13,
      cursorBlink: true,
      disableStdin: true,
      theme: couleurs(el)
    });
    var fit = new FitAddon.FitAddon();
    term.loadAddon(fit);

    var ws = null, moi = false;

    function envoyer(o) {
      if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(o));
    }
    function envoyerTaille() {
      if (moi) envoyer({ t: 'taille', cols: term.cols, lignes: term.rows });
    }
    function afficher(m) {
      moi = !!m.moi;
      term.options.disableStdin = !moi;
      etat.textContent = m.texte || '';
      montrer(boutons.main, !moi);
      montrer(boutons.rendre, moi);
      montrer(boutons['break'], moi);
    }
    function terminer(raison) {
      if (!ws) return;
      ws = null;
      moi = false;
      term.options.disableStdin = true;
      etat.textContent = raison || el.dataset.closed || '';
      Object.keys(boutons).forEach(function (a) { montrer(boutons[a], false); });
      if (cree && el.dataset.reconnect) reconnecter.textContent = el.dataset.reconnect;
      choisir(true);
    }

    // The bar arrives from the hub in the room's expected state: the first
    // opening does not touch it, the received state confirms it.
    function connecter() {
      choisir(false);
      if (ouverte) etat.textContent = '';
      term.reset();
      var elevation = window.RelaisElevation ? window.RelaisElevation.obtenir() : Promise.resolve('');
      elevation.then(ouvrir, function () {
        etat.textContent = ouverte ? (el.dataset.closed || '') : '';
        Object.keys(boutons).forEach(function (a) { montrer(boutons[a], false); });
        choisir(true);
      });
    }

    function ouvrir(jeton) {
      var cible;
      if (ssh) {
        cible = '&type=ssh&address=' + encodeURIComponent(ssh);
        if (identifiant && identifiant.value) cible += '&credential=' + encodeURIComponent(identifiant.value);
      } else if (el.dataset.type === 'shell') {
        cible = '&type=shell';
      } else {
        cible = '&port=' + encodeURIComponent(el.dataset.port);
      }
      var url = (location.protocol === 'https:' ? 'wss:' : 'ws:') + '//' + location.host +
        '/ws/terminal?device=' + encodeURIComponent(el.dataset.boitier) + cible +
        '&cols=' + term.cols + '&rows=' + term.rows;
      // The elevation token goes as a subprotocol, never in the address.
      var s = jeton ? new WebSocket(url, ['relais', 'relais.elevation.' + jeton]) : new WebSocket(url);
      ouverte = true;
      s.binaryType = 'arraybuffer';
      ws = s;
      // The revalidation dialog, closed, gives the focus back to the hidden button:
      // without this, typing goes into the page and the terminal stays silent.
      term.focus();
      s.onmessage = function (ev) {
        if (s !== ws) return;
        if (typeof ev.data !== 'string') {
          term.write(new Uint8Array(ev.data));
          return;
        }
        var m;
        try { m = JSON.parse(ev.data); } catch (e) { return; }
        if (m.t === 'etat') {
          var avant = moi;
          afficher(m);
          if (moi && !avant) envoyerTaille();
        } else if (m.t === 'fin') {
          terminer(m.raison);
        }
      };
      s.onclose = function () { if (s === ws) terminer(); };
    }

    term.attachCustomKeyEventHandler(function (e) {
      var c = controle(e);
      if (!c) return true;
      e.preventDefault();
      e.stopPropagation();
      term.input(c, true);
      return false;
    });
    term.onData(function (d) {
      if (moi && ws && ws.readyState === WebSocket.OPEN) ws.send(encodeur.encode(d));
    });
    term.onBinary(function (d) {
      if (!moi || !ws || ws.readyState !== WebSocket.OPEN) return;
      var b = new Uint8Array(d.length);
      for (var i = 0; i < d.length; i++) b[i] = d.charCodeAt(i) & 255;
      ws.send(b);
    });
    term.onResize(envoyerTaille);

    function ajuster() {
      try { fit.fit(); } catch (e) {}
    }
    // .term follows the window and what precedes it (the bar's buttons):
    // new fit, which gives the size to the pty.
    window.addEventListener('resize', ajuster);
    if (window.ResizeObserver) {
      var ro = new ResizeObserver(ajuster);
      ro.observe(el);
      ro.observe(el.parentNode);
    }
    function rafraichirTheme() { term.options.theme = couleurs(el); }
    new MutationObserver(rafraichirTheme).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    if (window.matchMedia) {
      var mq = window.matchMedia('(prefers-color-scheme: dark)');
      if (mq.addEventListener) mq.addEventListener('change', rafraichirTheme);
    }

    Object.keys(boutons).forEach(function (a) {
      if (!boutons[a]) return;
      boutons[a].addEventListener('click', function () {
        envoyer({ t: a });
        term.focus();
      });
    });
    reconnecter.addEventListener('click', connecter);

    // Opened once the font is loaded: measured on the fallback
    // font, the cells would skew fit (rows cut at the bottom) and the
    // size given to the pty.
    var police = document.fonts && document.fonts.load ?
      document.fonts.load('13px "JetBrains Mono"').catch(function () {}) : Promise.resolve();
    police.then(function () {
      term.open(hote);
      ajuster();
      // An SSH address waits for the credential to be chosen.
      if (ssh) {
        choisir(true);
      } else {
        connecter();
      }
    });
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('[data-terminal]').forEach(demarrer);
  });
})();
