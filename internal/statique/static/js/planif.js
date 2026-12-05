// Réglages › Données : le rythme choisi montre ses seuls champs ; la
// prochaine exécution se recalcule côté hub (même calcul que le
// planificateur) à chaque saisie. Rien n'est inséré comme HTML.
(function () {
  "use strict";
  document.querySelectorAll("form[data-planif]").forEach(function (f) {
    var rythme = f.querySelector("[name=rythme]");
    var minuterie = 0, demande = 0;
    function montrer() {
      f.querySelectorAll("[data-r]").forEach(function (el) {
        el.hidden = el.getAttribute("data-r").split(" ").indexOf(rythme.value) < 0;
      });
    }
    function calculer() {
      var champs = ["rythme", "heure", "jour", "cron"].map(function (n) {
        var el = f.querySelector("[name=" + n + "]");
        return encodeURIComponent(n) + "=" + encodeURIComponent(el ? el.value : "");
      });
      var n = ++demande;
      fetch("/settings/data/next?" + champs.join("&"), {credentials: "same-origin"}).then(function (r) {
        var ko = r.headers.get("X-Relais-Planif") === "invalide";
        return r.text().then(function (texte) {
          if (n !== demande) return;
          f.querySelectorAll("[data-prochaine]").forEach(function (p) {
            p.textContent = texte;
            p.classList.toggle("ko", ko);
          });
        });
      }).catch(function () {});
    }
    function plusTard() {
      clearTimeout(minuterie);
      minuterie = setTimeout(calculer, 250);
    }
    rythme.addEventListener("change", function () { montrer(); calculer(); });
    f.addEventListener("input", function (e) { if (e.target !== rythme) plusTard(); });
    f.addEventListener("change", function (e) { if (e.target !== rythme) plusTard(); });
  });
})();
