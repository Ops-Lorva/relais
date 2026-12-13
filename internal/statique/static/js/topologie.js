// topologie.js: a click on a cable, or on the port line of a box, marks
// that link and its two ends; a second click unmarks it. Several links
// can be marked at once, and a click on a shared trunk marks every link
// that runs through it.
(function () {
  var plan = document.querySelector('.topo-plan');
  if (!plan) return;
  var fils = plan.querySelector('.topo-fils');
  function noeud(n) { return plan.querySelector('.noeud[data-n="' + n + '"]'); }
  function rafraichir() {
    var on = {};
    fils.querySelectorAll('g.on').forEach(function (g) {
      on[g.getAttribute('data-a')] = on[g.getAttribute('data-b')] = true;
    });
    plan.querySelectorAll('.noeud[data-n]').forEach(function (b) {
      b.classList.toggle('on', !!on[b.getAttribute('data-n')]);
    });
  }
  // basculer marks the links of l, or unmarks them when all were marked.
  function basculer(l) {
    var tous = l.every(function (g) { return g.classList.contains('on'); });
    l.forEach(function (g) {
      g.classList.toggle('on', !tous);
      if (!tous) fils.appendChild(g); // drawn over the others
    });
    rafraichir();
  }
  plan.addEventListener('click', function (e) {
    var g = e.target.closest('.topo-fils g');
    if (g) {
      // A trunk is shared: every link that runs under the pointer.
      var l = [g];
      document.elementsFromPoint(e.clientX, e.clientY).forEach(function (x) {
        var h = x.closest && x.closest('.topo-fils g');
        if (h && l.indexOf(h) < 0) l.push(h);
      });
      basculer(l);
      return;
    }
    var l = e.target.closest('.liaison');
    var b = l && l.closest('.noeud[data-n]');
    if (!b) return;
    g = fils.querySelector('g[data-port="' + b.getAttribute('data-n') + '"]');
    if (!g) return;
    e.preventDefault();
    basculer([g]);
  });
})();
