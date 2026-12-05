// Relecture d'une session enregistrée. Pour chaque [data-cast] (URL de
// l'asciicast v2), charge l'enregistrement et le rejoue dans un xterm. À
// côté : .timeline[data-timeline] (progression, clic = aller à), boutons
// [data-action="lire|vitesse"], et dans .meta un [data-marque] qui reçoit le
// dernier marqueur "m". Les silences sont plafonnés à 2 s. Requiert xterm.js.
(function () {
  var SILENCE_MAX = 2;

  function couleurs(el) {
    var s = getComputedStyle(el);
    var fond = s.getPropertyValue('--term').trim() || '#0F1418';
    var encre = s.getPropertyValue('--term-ink').trim() || '#C9D6DF';
    return { background: fond, foreground: encre, cursor: fond, cursorAccent: fond };
  }

  // lire découpe l'asciicast : en-tête, puis évènements [t, code, données]
  // dont le temps t est recalculé avec les silences plafonnés.
  function lire(texte) {
    var lignes = texte.split('\n'), entete = null, evts = [], prec = 0, t = 0;
    for (var i = 0; i < lignes.length; i++) {
      if (!lignes[i]) continue;
      var v;
      try { v = JSON.parse(lignes[i]); } catch (e) { continue; }
      if (!entete) { entete = v; continue; }
      if (!Array.isArray(v) || v.length < 3) continue;
      t += Math.min(Math.max(v[0] - prec, 0), SILENCE_MAX);
      prec = v[0];
      evts.push({ t: t, code: v[1], d: v[2] });
    }
    return { entete: entete || {}, evts: evts, duree: t };
  }

  // hauteurLibre : même calcul que terminal.js, la hauteur qui mène el
  // jusqu'au bas de la fenêtre moins ce qui le suit (frise, boutons).
  function hauteurLibre(el) {
    var s = getComputedStyle(el.parentNode);
    var ecart = parseFloat(s.rowGap) || 0;
    var apres = parseFloat(s.paddingBottom) || 0;
    for (var n = el.nextElementSibling; n; n = n.nextElementSibling) {
      if (n.offsetHeight) apres += n.offsetHeight + ecart;
    }
    // Marges basses des ancêtres (main.page autour de la pile).
    for (var a = el.parentNode.parentNode; a && a.nodeType !== 9; a = a.parentNode) {
      apres += parseFloat(getComputedStyle(a).paddingBottom) || 0;
    }
    var haut = el.getBoundingClientRect().top + (window.scrollY || 0);
    return Math.max(Math.floor(window.innerHeight - haut - apres), 0);
  }

  function demarrer(el) {
    var page = el.parentNode;
    var timeline = page.querySelector('[data-timeline]');
    var lireBtn = page.querySelector('[data-action="lire"]');
    var vitesseBtn = page.querySelector('[data-action="vitesse"]');
    var marque = page.querySelector('[data-marque]');

    el.textContent = '';
    // Le terminal garde la taille enregistrée ; .term défile s'il dépasse.
    function dimensionner() { el.style.height = hauteurLibre(el) + 'px'; }
    dimensionner();
    window.addEventListener('resize', dimensionner);
    var term = new Terminal({
      fontFamily: '"JetBrains Mono", monospace',
      fontSize: 13,
      disableStdin: true,
      cursorBlink: false,
      theme: couleurs(el)
    });
    term.open(el);

    var cast = { entete: {}, evts: [], duree: 0 };
    var i = 0, pos = 0, vitesse = 1, enCours = false, minuteur = null, depart = 0, base = 0;

    function taille(e) {
      if (e.width && e.height) term.resize(e.width, e.height);
    }
    function appliquer(ev) {
      if (ev.code === 'o') term.write(ev.d);
      else if (ev.code === 'r') {
        var m = /^(\d+)x(\d+)$/.exec(ev.d);
        if (m) term.resize(+m[1], +m[2]);
      } else if (ev.code === 'm' && marque) marque.textContent = ev.d;
    }
    function dessiner() {
      if (!timeline) return;
      var p = cast.duree > 0 ? Math.min(pos / cast.duree, 1) * 100 : 0;
      timeline.querySelector('i').style.width = p + '%';
      timeline.querySelector('b').style.left = 'calc(' + p + '% - 1.5px)';
    }
    function bouton() {
      if (lireBtn) lireBtn.textContent = enCours ? 'Pause' : '▶ Lire';
    }
    function arreter() {
      enCours = false;
      clearTimeout(minuteur);
      bouton();
    }
    // suivant applique les évènements échus et programme le prochain.
    function suivant() {
      pos = base + (performance.now() - depart) / 1000 * vitesse;
      while (i < cast.evts.length && cast.evts[i].t <= pos) appliquer(cast.evts[i++]);
      if (i >= cast.evts.length) {
        pos = cast.duree;
        dessiner();
        arreter();
        return;
      }
      dessiner();
      minuteur = setTimeout(suivant, Math.min((cast.evts[i].t - pos) / vitesse * 1000, 100));
    }
    function jouer() {
      if (i >= cast.evts.length) aller(0);
      enCours = true;
      depart = performance.now();
      base = pos;
      bouton();
      suivant();
    }
    // aller rejoue d'un trait jusqu'à t.
    function aller(t) {
      var reprendre = enCours;
      arreter();
      term.reset();
      taille(cast.entete);
      if (marque) marque.textContent = '';
      i = 0;
      pos = t;
      while (i < cast.evts.length && cast.evts[i].t <= t) appliquer(cast.evts[i++]);
      dessiner();
      if (reprendre) jouer();
    }

    if (lireBtn) lireBtn.addEventListener('click', function () {
      if (enCours) {
        pos = base + (performance.now() - depart) / 1000 * vitesse;
        arreter();
      } else jouer();
    });
    if (vitesseBtn) vitesseBtn.addEventListener('click', function () {
      if (enCours) {
        base = base + (performance.now() - depart) / 1000 * vitesse;
        depart = performance.now();
      }
      vitesse = vitesse === 1 ? 4 : 1;
      vitesseBtn.textContent = '×' + vitesse;
    });
    if (timeline) {
      timeline.style.cursor = 'pointer';
      timeline.addEventListener('click', function (e) {
        var r = timeline.getBoundingClientRect();
        aller(Math.max(0, Math.min((e.clientX - r.left) / r.width, 1)) * cast.duree);
      });
    }

    fetch(el.getAttribute('data-cast'), { credentials: 'same-origin' })
      .then(function (r) { return r.ok ? r.text() : ''; })
      .then(function (texte) {
        cast = lire(texte);
        aller(0);
      });
  }

  document.querySelectorAll('[data-cast]').forEach(demarrer);
})();
