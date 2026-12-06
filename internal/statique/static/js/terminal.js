// Console série, shell du boîtier ou adresse SSH dans le navigateur. Pour
// chaque [data-terminal] (attributs data-boitier, data-port, data-type="shell"
// sans port, ou data-ssh="<adresse>", et les libellés traduits
// data-connect, data-reconnect et data-closed), ouvre /ws/terminal dès
// l'arrivée et y attache un xterm. Revalidation annulée avant toute
// session : « Se connecter », sans « Session fermée ».
// Dans le .termbar voisin : [data-etat] reçoit l'état du clavier ou la
// raison de fin, textes traduits par le hub, les boutons
// [data-action="main|rendre|break"] pilotent la salle ; ils arrivent dans
// l'état attendu de la salle (attribut hidden posé par le hub) et ne sont
// changés que par l'état reçu. Une adresse SSH ne
// s'ouvre qu'au clic sur [data-action="ouvrir"], avec l'identifiant choisi
// dans [data-identifiant] (vide : saisie à la main dans le terminal) ; ce
// bouton sert aussi à se reconnecter. Requiert xterm.js et addon-fit.js
// chargés avant ce fichier. L'ouverture demande d'abord un jeton
// d'élévation à elevation.js (revalidation de l'onglet).
(function () {
  var encodeur = new TextEncoder();

  function couleurs(el) {
    var s = getComputedStyle(el);
    var fond = s.getPropertyValue('--term').trim() || '#0F1418';
    var encre = s.getPropertyValue('--term-ink').trim() || '#C9D6DF';
    return { background: fond, foreground: encre, cursor: encre, cursorAccent: fond };
  }

  // controle rend l'octet de contrôle d'un keydown Ctrl+touche, ou '' pour
  // laisser la touche à xterm. Tiré de key (à défaut de code), jamais de
  // keyCode : Safari donne keyCode 13 pour Ctrl+C (0x03 y est l'Entrée du
  // pavé) et 0 pour Ctrl+O ou Ctrl+X, dont xterm faisait Entrée ou rien.
  function controle(e) {
    if (e.type !== 'keydown' || !e.ctrlKey || e.altKey || e.metaKey) return '';
    var k = e.key || '';
    if (k.length === 1 && /[a-z]/i.test(k)) {
      if (e.shiftKey) return '';
    } else if (/^Key[A-Z]$/.test(e.code || '') && k.length === 1 && !/[\x00-\x7f]/.test(k)) {
      // Disposition non latine : la lettre de la touche physique.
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
    // ouverte : une session a été ouverte sur cette page ; le bouton passe
    // de « Se connecter » à « Reconnecter ».
    var ouverte = false;
    function choisir(oui) {
      montrer(reconnecter, oui);
      if (identifiant) identifiant.disabled = !oui;
    }

    // xterm vit dans un hôte posé par la feuille de style sur la zone de
    // contenu de .term, qui prend la hauteur libre jusqu'au bas de la
    // fenêtre dès le premier rendu (relais.css) : rien à dimensionner ici,
    // et l'hôte ne pèse pas sur la taille de .term (fit sans boucle).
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

    // La barre arrive du hub dans l'état attendu de la salle : la première
    // ouverture n'y touche pas, l'état reçu la confirme.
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
      // Le jeton d'élévation part en sous-protocole, jamais dans l'adresse.
      var s = jeton ? new WebSocket(url, ['relais', 'relais.elevation.' + jeton]) : new WebSocket(url);
      ouverte = true;
      s.binaryType = 'arraybuffer';
      ws = s;
      // La boîte de revalidation, fermée, rend le focus au bouton caché :
      // sans cela la frappe part dans la page et le terminal reste muet.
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
    // .term suit la fenêtre et ce qui le précède (boutons de la barre) :
    // nouveau fit, qui donne la taille au pty.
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

    // Ouvert une fois la police chargée : mesurées sur la police de
    // secours, les cellules fausseraient fit (lignes coupées en bas) et la
    // taille donnée au pty.
    var police = document.fonts && document.fonts.load ?
      document.fonts.load('13px "JetBrains Mono"').catch(function () {}) : Promise.resolve();
    police.then(function () {
      term.open(hote);
      ajuster();
      // Une adresse SSH attend le choix de l'identifiant.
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
