// copier.js: a click on [data-copier] copies its value (fingerprint
// truncated on screen, whole here). Brief feedback through the "copie" class.
(function () {
  function secours(v) {
    var t = document.createElement('textarea');
    t.value = v;
    t.setAttribute('readonly', '');
    t.style.position = 'fixed';
    t.style.opacity = '0';
    document.body.appendChild(t);
    t.select();
    try { document.execCommand('copy'); } catch (e) {}
    document.body.removeChild(t);
  }
  function copier(v) {
    if (navigator.clipboard && window.isSecureContext) {
      return navigator.clipboard.writeText(v).catch(function () { secours(v); });
    }
    secours(v);
    return Promise.resolve();
  }
  document.addEventListener('click', function (e) {
    var b = e.target.closest && e.target.closest('[data-copier]');
    if (!b) return;
    e.preventDefault();
    copier(b.getAttribute('data-copier')).then(function () {
      b.classList.add('copie');
      setTimeout(function () { b.classList.remove('copie'); }, 1200);
    });
  });
  window.relaisCopier = copier;
})();
