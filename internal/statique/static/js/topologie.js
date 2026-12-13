// topologie.js: a click on a cable, or on the port line of a box, marks
// that link and its two ends; a second click unmarks it. Several links
// can be marked at once.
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
  function basculer(g) {
    g.classList.toggle('on');
    if (g.classList.contains('on')) fils.appendChild(g); // drawn over the others
    rafraichir();
  }
  plan.addEventListener('click', function (e) {
    var g = e.target.closest('.topo-fils g');
    if (g) { basculer(g); return; }
    var l = e.target.closest('.liaison');
    var b = l && l.closest('.noeud[data-n]');
    if (!b) return;
    g = fils.querySelector('g[data-port="' + b.getAttribute('data-n') + '"]');
    if (!g) return;
    e.preventDefault();
    basculer(g);
  });
})();
