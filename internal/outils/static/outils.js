// Live output of a tool launched from the hub: for each pre[data-flux],
// follows the SSE stream, appends each line received, then reloads the
// page at the end to display the kept result; data-erreur is added if the
// stream is cut.
(function () {
  function suivre(pre) {
    var source = new EventSource(pre.dataset.flux);
    // Each connection takes the output up again from the start.
    source.onopen = function () { pre.textContent = ''; };
    source.addEventListener('ligne', function (ev) {
      var bas = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 4;
      pre.textContent += ev.data + '\n';
      if (bas) pre.scrollTop = pre.scrollHeight;
    });
    source.addEventListener('fin', function () {
      source.close();
      window.location.reload();
    });
    source.onerror = function () {
      if (source.readyState === EventSource.CLOSED) {
        pre.textContent += '\n' + (pre.dataset.erreur || '');
      }
    };
  }

  document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('pre[data-flux]').forEach(suivre);
  });
})();
