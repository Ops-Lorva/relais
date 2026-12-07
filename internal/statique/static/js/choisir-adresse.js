// choisir-adresse.js : dans le plan d'adressage, choisir une adresse la pose
// dans le formulaire de réservation sans recharger la page ni la faire
// défiler. Sans script, le lien recharge la page avec l'adresse.
document.addEventListener('click', function (e) {
  var lien = e.target.closest && e.target.closest('a[href*="#reserver"]');
  var form = document.getElementById('reserver');
  if (!lien || !form || e.metaKey || e.ctrlKey || e.shiftKey || e.button) return;
  var adresse = new URL(lien.href, location.href).searchParams.get('a');
  if (!adresse) return;
  e.preventDefault();
  form.elements.adresse.value = adresse;
  var suivant = form.querySelector('input[type=text]:not([name=adresse])') || form.elements.adresse;
  suivant.focus({ preventScroll: true });
  var r = form.getBoundingClientRect();
  if (r.top < 0 || r.bottom > window.innerHeight) form.scrollIntoView({ block: 'nearest' });
});
