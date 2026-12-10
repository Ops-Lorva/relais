package statique

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// bancWebAuthn loads webauthn.js into node with the login page reduced to
// its passkey button and, according to arg.champ, to the e-mail field
// autocomplete "webauthn". arg.dispo: what
// isConditionalMediationAvailable returns (null: absent). navigator.credentials.get
// stays pending, except arg.reponse which makes it complete. The scenario
// (arg.scenario) then plays clicks, focus and time; the result gives the
// calls to credentials.get (mediation, aborted), the posted URLs and the
// redirect.
const bancWebAuthn = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const arg = JSON.parse(process.argv[2]);
let horloge = 1000000, pret = null, redirection = '';
const gets = [], postes = [];
function ecouteur() {
  const l = {};
  return { ecouteurs: l, addEventListener(t, f) { (l[t] = l[t] || []).push(f); },
    declencher(t) { (l[t] || []).forEach(f => f({ preventDefault() {} })); } };
}
const bouton = Object.assign(ecouteur(), { tagName: 'BUTTON', hidden: false,
  dataset: { passkey: 'connexion', options: '/login/passkey/options', url: '/login/passkey', erreur: 'refusée' } });
const champ = ecouteur();
const erreurEl = { hidden: true, textContent: '' };
const suite = { hidden: false };
const envoi = { classes: ['btn'], classList: { add(c) { envoi.classes.push(c); } } };
const document = {
  addEventListener(t, f) { if (t === 'DOMContentLoaded') pret = f; },
  querySelectorAll(s) { return s === '[data-passkey]' ? [bouton] : []; },
  querySelector(s) {
    if (s === '[data-passkey-erreur]') return erreurEl;
    if (s === '[data-passkey-suite]') return suite;
    if (s.indexOf('submit') >= 0) return envoi;
    if (s.indexOf('webauthn') >= 0) return arg.champ ? champ : null;
    return null;
  }
};
const reponseCle = { id: 'k', rawId: new ArrayBuffer(1), type: 'public-key',
  response: { clientDataJSON: new ArrayBuffer(1), authenticatorData: new ArrayBuffer(1), signature: new ArrayBuffer(1), userHandle: null } };
const navigator = arg.sansWebAuthn ? {} : { credentials: { get(o) {
  const g = { mediation: o.mediation || '', abandonne: false };
  gets.push(g);
  if (o.signal) o.signal.addEventListener('abort', () => { g.abandonne = true; });
  if (arg.reponse && o.mediation === 'conditional') return Promise.resolve(reponseCle);
  return new Promise((ok, ko) => { if (o.signal) o.signal.addEventListener('abort', () => ko(new Error('AbortError'))); });
} } };
const fenetre = { AbortController,
  fetch(url, o) {
    postes.push(url);
    const corps = url.endsWith('/options') ? { defi: 'd' + postes.length, options: { publicKey: { challenge: 'AAAA' } } } : { redirection: '/devices' };
    return Promise.resolve({ ok: true, json: () => Promise.resolve(corps) });
  }
};
if (arg.dispo !== null) fenetre.PublicKeyCredential = { isConditionalMediationAvailable: () => Promise.resolve(arg.dispo) };
else fenetre.PublicKeyCredential = {};
class DateBanc extends Date { static now() { return horloge; } }
const ctx = vm.createContext({ window: fenetre, document, navigator, AbortController, atob, btoa, Uint8Array, ArrayBuffer,
  Promise, JSON, Object, String, Date: DateBanc, location: { pathname: '/login', assign(u) { redirection = u; } } });
fenetre.fetch.bind = () => fenetre.fetch;
vm.runInContext(src, ctx);
const attendre = () => new Promise(r => setTimeout(r, 20));
(async () => {
  pret();
  await attendre();
  for (const pas of arg.scenario || []) {
    if (pas === 'clic') bouton.declencher('click');
    else if (pas === 'focus') champ.declencher('focus');
    else if (pas === '+5min') horloge += 5 * 60 * 1000;
    await attendre();
  }
  console.log(JSON.stringify({ gets, postes, redirection, erreur: !erreurEl.hidden,
    masque: bouton.hidden && suite.hidden, principal: envoi.classes.indexOf('pri') >= 0 }));
})();
`

type resultatWebAuthn struct {
	Gets []struct {
		Mediation string `json:"mediation"`
		Abandonne bool   `json:"abandonne"`
	} `json:"gets"`
	Postes      []string `json:"postes"`
	Redirection string   `json:"redirection"`
	Erreur      bool     `json:"erreur"`
	Masque      bool     `json:"masque"`
	Principal   bool     `json:"principal"`
}

func jouerWebAuthn(t *testing.T, arg map[string]any) resultatWebAuthn {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/webauthn.js")
	if err != nil {
		t.Fatal(err)
	}
	fichier := filepath.Join(t.TempDir(), "webauthn.js")
	if err := os.WriteFile(fichier, js, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(arg)
	sortie, err := exec.Command(node, "-e", bancWebAuthn, "--", fichier, string(a)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	var r resultatWebAuthn
	if err := json.Unmarshal(sortie, &r); err != nil {
		t.Fatalf("sortie de node illisible (%v) : %s", err, sortie)
	}
	return r
}

// TestPasskeyProposeeDansLeChamp: the browser that can offer passkeys in
// the e-mail field receives a challenge in advance (mediation
// "conditional"); the chosen passkey opens the session.
func TestPasskeyProposeeDansLeChamp(t *testing.T) {
	r := jouerWebAuthn(t, map[string]any{"dispo": true, "champ": true})
	if len(r.Gets) != 1 || r.Gets[0].Mediation != "conditional" || len(r.Postes) != 1 || r.Postes[0] != "/login/passkey/options" {
		t.Fatalf("proposition automatique : %+v", r)
	}
	r = jouerWebAuthn(t, map[string]any{"dispo": true, "champ": true, "reponse": true})
	if r.Redirection != "/devices" || len(r.Postes) != 2 || r.Postes[1] != "/login/passkey" || r.Erreur {
		t.Fatalf("passkey choisie dans le champ : %+v", r)
	}
}

// TestPasskeyPasProposee: without isConditionalMediationAvailable, if it
// returns false, or without a webauthn field (2FA page), nothing is
// requested in advance.
func TestPasskeyPasProposee(t *testing.T) {
	for nom, arg := range map[string]map[string]any{
		"indisponible": {"dispo": false, "champ": true},
		"sans API":     {"dispo": nil, "champ": true},
		"sans champ":   {"dispo": true, "champ": false},
	} {
		if r := jouerWebAuthn(t, arg); len(r.Gets) != 0 || len(r.Postes) != 0 {
			t.Errorf("%s : %+v", nom, r)
		}
	}
}

// TestPasskeyBoutonApresProposition: the button aborts the pending offer
// before opening the browser's window (a single WebAuthn request at a
// time), without displaying an error for this abort.
func TestPasskeyBoutonApresProposition(t *testing.T) {
	r := jouerWebAuthn(t, map[string]any{"dispo": true, "champ": true, "scenario": []string{"clic"}})
	if len(r.Gets) != 2 || !r.Gets[0].Abandonne || r.Gets[1].Mediation != "" || r.Erreur {
		t.Fatalf("clic pendant la proposition : %+v", r)
	}
}

// TestPasskeyPropositionRenouvelee: the challenge lives 5 min on the hub;
// on returning to the field after 5 min, the offer is renewed, not
// before.
func TestPasskeyPropositionRenouvelee(t *testing.T) {
	r := jouerWebAuthn(t, map[string]any{"dispo": true, "champ": true, "scenario": []string{"focus", "+5min", "focus"}})
	if len(r.Gets) != 2 || !r.Gets[0].Abandonne || r.Gets[1].Mediation != "conditional" || r.Gets[1].Abandonne {
		t.Fatalf("renouvellement : %+v", r)
	}
}

// TestPasskeyImpossible: a browser without WebAuthn sees neither the
// button nor the separator, and the form's button becomes primary again.
func TestPasskeyImpossible(t *testing.T) {
	r := jouerWebAuthn(t, map[string]any{"dispo": true, "champ": true, "sansWebAuthn": true})
	if !r.Masque || !r.Principal || len(r.Gets) != 0 {
		t.Fatalf("sans WebAuthn : %+v", r)
	}
}
