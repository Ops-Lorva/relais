// Sélecteur de sites et de groupes (gabarit selecteur) : la recherche et
// les ajouts ou retraits passent par GET /sites/search au lieu de
// soumettre le formulaire de la page. Le serveur rend des fragments HTML
// échappés ; seuls eux entrent par innerHTML. Sans JS, ou si la requête
// échoue, les boutons soumettent le formulaire et le serveur réaffiche la
// page.
(function () {
  "use strict";
  var URL_RECHERCHE = "/sites/search";

  function deja(box) {
    var nom = box.dataset.pick, l = [];
    box.querySelectorAll("input[type=hidden]").forEach(function (i) {
      if (i.name === nom + ".g") l.push("g" + i.value);
      if (i.name === nom + ".s") l.push("s" + i.value);
    });
    return l.join(",");
  }

  function adresse(box, params) {
    var q = "nom=" + encodeURIComponent(box.dataset.pick) +
      "&types=" + encodeURIComponent(box.dataset.types || "gs") +
      "&deja=" + encodeURIComponent(deja(box));
    Object.keys(params).forEach(function (k) {
      q += "&" + k + "=" + encodeURIComponent(params[k]);
    });
    return URL_RECHERCHE + "?" + q;
  }

  function charger(url) {
    return fetch(url, {credentials: "same-origin", headers: {"Accept": "text/html"}}).then(function (r) {
      var type = r.headers.get("Content-Type") || "";
      if (!r.ok || type.indexOf("text/html") !== 0 || r.redirected) throw new Error("recherche");
      return r.text();
    });
  }

  var attente = new WeakMap(), numero = new WeakMap(), silence = null;

  function ouvrir(champ) {
    var box = champ.closest("[data-pick]"), res = box && box.querySelector(".pk-res");
    if (!res) return;
    var n = (numero.get(box) || 0) + 1;
    numero.set(box, n);
    charger(adresse(box, {q: champ.value})).then(function (html) {
      if (numero.get(box) !== n) return;
      res.innerHTML = html;
      res.classList.remove("pk-statique");
      res.hidden = false;
      champ.setAttribute("aria-expanded", "true");
    }).catch(function () {});
  }

  function fermer(box) {
    var res = box.querySelector(".pk-res"), champ = box.querySelector("[data-pick-q]");
    if (res) res.hidden = true;
    if (champ) champ.setAttribute("aria-expanded", "false");
  }

  document.addEventListener("input", function (e) {
    var champ = e.target.closest && e.target.closest("[data-pick-q]");
    if (!champ) return;
    clearTimeout(attente.get(champ));
    attente.set(champ, setTimeout(function () { ouvrir(champ); }, 150));
  });

  document.addEventListener("focusin", function (e) {
    if (e.target.matches && e.target.matches("[data-pick-q]") && e.target !== silence) ouvrir(e.target);
  });

  document.addEventListener("keydown", function (e) {
    var champ = e.target.closest && e.target.closest("[data-pick-q]");
    if (!champ) {
      if (e.key === "Escape" && e.target.closest && e.target.closest(".pk-res")) {
        var b = e.target.closest("[data-pick]");
        fermer(b);
        b.querySelector("[data-pick-q]").focus();
      }
      return;
    }
    var box = champ.closest("[data-pick]");
    if (e.key === "Enter") {
      e.preventDefault();
      ouvrir(champ);
    } else if (e.key === "Escape") {
      fermer(box);
    } else if (e.key === "ArrowDown") {
      var premier = box.querySelector(".pk-res:not([hidden]) button");
      if (premier) { e.preventDefault(); premier.focus(); }
    }
  });

  document.addEventListener("mousedown", function (e) {
    document.querySelectorAll("[data-pick] .pk-res:not([hidden])").forEach(function (res) {
      var box = res.closest("[data-pick]");
      if (!box.contains(e.target)) fermer(box);
    });
  });

  document.addEventListener("click", function (e) {
    var bouton = e.target.closest && e.target.closest("[data-pick-act]");
    if (!bouton) return;
    var box = bouton.closest("[data-pick]");
    if (!box) return;
    e.preventDefault();
    var action = bouton.value.slice(box.dataset.pick.length + 1);
    charger(adresse(box, {vue: "corps", a: action})).then(function (html) {
      box.innerHTML = html;
      var champ = box.querySelector("[data-pick-q]");
      if (!champ) return;
      // Après un retrait, le focus revient à la recherche sans l'ouvrir.
      if (action.charAt(0) !== "+") silence = champ;
      champ.focus();
      silence = null;
    }).catch(function () {
      if (bouton.form && bouton.form.requestSubmit) bouton.form.requestSubmit(bouton);
    });
  });
})();
