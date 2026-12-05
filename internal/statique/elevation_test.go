package statique

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// bancElevation charge elevation.js dans node avec un fetch qui note les
// requêtes : GET /auth/elevate/state rend {"libre": arg.libre}, POST
// /auth/elevate un jeton, GET /auth/elevate une page sans boîte (la
// revalidation échoue, ce qu'on compte comme « boîte ouverte »). Dix
// obtenir() de suite, comme dix ouvertures de terminal.
const bancElevation = `
const vm = require('vm'), fs = require('fs');
const src = fs.readFileSync(process.argv[1], 'utf8');
const arg = JSON.parse(process.argv[2]);
const requetes = [], stockage = {};
function reponse(code, corps) {
  return { ok: code < 400, status: code, json: () => Promise.resolve(corps), text: () => Promise.resolve(''), clone() { return this; } };
}
const ctx = vm.createContext({
  window: { fetch(u, o) {
    const m = (o && o.method) || 'GET';
    requetes.push(m + ' ' + u);
    if (u === '/auth/elevate/state') return Promise.resolve(reponse(200, { libre: !!arg.libre }));
    if (m === 'POST') return Promise.resolve(arg.libre ? reponse(200, { jeton: 'j', expire: Date.now() / 1000 + 900 }) : reponse(403, { elevation: 'code' }));
    return Promise.resolve(reponse(200, {}));
  } },
  document: { addEventListener() {} },
  sessionStorage: { getItem: k => stockage[k] || null, setItem(k, v) { stockage[k] = v; }, removeItem(k) { delete stockage[k]; } },
  DOMParser: class { parseFromString() { return { querySelector: () => null }; } },
  Promise, JSON, Date, Object, Headers: class {}, URLSearchParams
});
vm.runInContext(src, ctx);
const E = ctx.window.RelaisElevation;
let jetons = 0, boites = 0;
(async () => {
  for (let i = 0; i < 10; i++) {
    try { await E.obtenir(); jetons++; } catch (e) { boites++; }
  }
  console.log(JSON.stringify({ requetes, jetons, boites }));
})();
`

func lancerElevation(t *testing.T, libre bool) (res struct {
	Requetes []string `json:"requetes"`
	Jetons   int      `json:"jetons"`
	Boites   int      `json:"boites"`
}) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node absent")
	}
	js, err := FS.ReadFile("static/js/elevation.js")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "elevation.js")
	if err := os.WriteFile(f, js, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(map[string]bool{"libre": libre})
	sortie, err := exec.Command(node, "-e", bancElevation, "--", f, string(a)).CombinedOutput()
	if err != nil {
		t.Fatalf("node : %v\n%s", err, sortie)
	}
	if err := json.Unmarshal(sortie, &res); err != nil {
		t.Fatalf("sortie illisible (%v) : %s", err, sortie)
	}
	return res
}

// TestElevationSansSondage : dix ouvertures sans jeton d'une session TOTP
// ne postent jamais /auth/elevate sans code (403 puis 429, quota de
// saisie entamé) : la boîte s'ouvre directement.
func TestElevationSansSondage(t *testing.T) {
	r := lancerElevation(t, false)
	for _, q := range r.Requetes {
		if q == "POST /auth/elevate" {
			t.Fatalf("POST /auth/elevate sans code : %v", r.Requetes)
		}
	}
	if r.Boites != 10 {
		t.Fatalf("%d boîtes sur 10 : %v", r.Boites, r.Requetes)
	}
}

// TestElevationPasskeySansBoite : une session passkey obtient son jeton
// sans boîte, une fois, puis le garde pour l'onglet.
func TestElevationPasskeySansBoite(t *testing.T) {
	r := lancerElevation(t, true)
	if r.Jetons != 10 || r.Boites != 0 {
		t.Fatalf("jetons %d boîtes %d : %v", r.Jetons, r.Boites, r.Requetes)
	}
	n := 0
	for _, q := range r.Requetes {
		if q == "POST /auth/elevate" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d POST /auth/elevate : %v", n, r.Requetes)
	}
}
