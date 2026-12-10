// choisir-adresse.js: in the addressing plan, choosing an address puts it
// into the reservation form without reloading the page or scrolling
// it. Without a script, the link reloads the page with the address.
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
