package maj

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/agent/scripts"
	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/signature"
)

// fauxDpkg records its calls (arguments and SHA-256 of the package), fails
// for the FAUX_DPKG_ECHEC versions (shell pattern) and, for version
// FAUX_DPKG_SAIN_VERSION, writes the healthy file as the newly started
// version would.
const fauxDpkg = `#!/bin/sh
paquet=$2
printf '%s %s\n' "$*" "$(sha256sum < "$paquet" | cut -c1-64)" >> "$FAUX_DPKG_JOURNAL"
if [ -n "$FAUX_DPKG_ECHEC" ]; then
	case "$paquet" in *_${FAUX_DPKG_ECHEC}_*) exit 1 ;; esac
fi
if [ -n "$FAUX_DPKG_SAIN_VERSION" ]; then
	case "$paquet" in *"_${FAUX_DPKG_SAIN_VERSION}_"*)
		printf '{"version":"%s","heure":%s}\n' "$FAUX_DPKG_SAIN_VERSION" "$(date +%s)" > "$FAUX_DPKG_SAIN" ;;
	esac
fi
exit 0
`

// banc: state of an agent (confiance.json with a key), fake dpkg, APT
// cache and healthy file in a test folder.
type banc struct {
	t       *testing.T
	racine  string
	dossier string
	priv    ed25519.PrivateKey
	cleID   string
	journal string
	sain    string
	apt     string
}

func remplacer[T any](t *testing.T, p *T, v T) {
	t.Helper()
	avant := *p
	*p = v
	t.Cleanup(func() { *p = avant })
}

func nouveauBanc(t *testing.T) *banc {
	t.Helper()
	r := t.TempDir()
	b := &banc{t: t, racine: r, dossier: filepath.Join(r, "etat"), journal: filepath.Join(r, "dpkg.log"),
		sain: filepath.Join(r, "run", "sain"), apt: filepath.Join(r, "apt")}
	for _, d := range []string{filepath.Join(b.dossier, Dossier), filepath.Dir(b.sain), b.apt} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, err := signature.Generer()
	if err != nil {
		t.Fatal(err)
	}
	b.priv, b.cleID = priv, signature.ID(pub)
	b.ecrireConfiance(pub)
	// Root's copy of the keys: already taken (first pass done).
	remplacer(t, &racineConfiance, filepath.Join(r, "racine"))
	if err := scripts.SynchroniserRacine(b.dossier, racineConfiance); err != nil {
		t.Fatal(err)
	}
	dpkg := filepath.Join(r, "dpkg")
	if err := os.WriteFile(dpkg, []byte(fauxDpkg), 0o755); err != nil {
		t.Fatal(err)
	}
	remplacer(t, &cheminDpkg, dpkg)
	remplacer(t, &cheminSain, b.sain)
	remplacer(t, &cacheAPT, b.apt)
	remplacer(t, &delaiSain, 2*time.Second)
	remplacer(t, &periodeSain, 20*time.Millisecond)
	remplacer(t, &versionCourante, "0.5.0")
	remplacer(t, &urlDepot, "http://127.0.0.1:1/aucune")
	t.Setenv("RELAIS_AGENT_APT_URL", "")
	t.Setenv("RELAIS_AGENT_APT_KEY_FILE", "")
	t.Setenv("FAUX_DPKG_JOURNAL", b.journal)
	t.Setenv("FAUX_DPKG_SAIN", b.sain)
	t.Setenv("FAUX_DPKG_SAIN_VERSION", "")
	t.Setenv("FAUX_DPKG_ECHEC", "")
	return b
}

// ecrireConfiance writes confiance.json (format of internal/agent/scripts)
// with the single key pub.
func (b *banc) ecrireConfiance(pub ed25519.PublicKey) {
	b.t.Helper()
	c := map[string]any{"cles": []map[string]any{{
		"id": signature.ID(pub), "publique": base64.StdEncoding.EncodeToString(pub), "acceptee": 1, "par": "premiere",
	}}}
	j, _ := json.Marshal(c)
	if err := os.WriteFile(filepath.Join(b.dossier, "confiance.json"), j, 0o600); err != nil {
		b.t.Fatal(err)
	}
}

// contenuPaquet is a fake package of version v.
func contenuPaquet(v string) []byte { return []byte("paquet relais-agent " + v + "\n") }

func empreinte(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// maj returns the signed update (bench key) of contenu.
func (b *banc) maj(id int64, version string, contenu []byte) agentproto.MajAgent {
	return majSignee(b.priv, id, version, contenu)
}

func majSignee(priv ed25519.PrivateKey, id int64, version string, contenu []byte) agentproto.MajAgent {
	s := sha256.Sum256(contenu)
	return agentproto.MajAgent{ID: id, Version: version, Arch: "arm64", SHA256: hex.EncodeToString(s[:]),
		Signature: signature.Signer(priv, signature.ChargeAgent(version, "arm64", s[:])),
		CleID:     signature.ID(priv.Public().(ed25519.PublicKey)), Taille: int64(len(contenu))}
}

// deposer does what the agent does: package verified, dropped, request
// written.
func (b *banc) deposer(m agentproto.MajAgent, contenu []byte) {
	b.t.Helper()
	if err := recevoirPaquet(b.dossier, m, bytes.NewReader(contenu), true); err != nil {
		b.t.Fatalf("dépôt par l'agent : %v", err)
	}
}

// aptCourant puts the current package (0.5.0) in the APT cache.
func (b *banc) aptCourant() []byte {
	b.t.Helper()
	c := contenuPaquet("0.5.0 apt")
	if err := os.WriteFile(filepath.Join(b.apt, nomPaquet("0.5.0", "arm64")), c, 0o644); err != nil {
		b.t.Fatal(err)
	}
	return c
}

// appels returns the calls of the fake dpkg: "-i <package name> <sha256>"
// (dpkg reads a verified copy, outside the agent's state).
func (b *banc) appels() []string {
	j, err := os.ReadFile(b.journal)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		b.t.Fatal(err)
	}
	var l []string
	for _, a := range strings.Split(strings.TrimSpace(string(j)), "\n") {
		c := strings.Fields(a)
		if len(c) != 3 || strings.HasPrefix(c[1], b.dossier) {
			b.t.Errorf("dpkg %q : copie hors de l'état de l'agent attendue", a)
		}
		if len(c) == 3 {
			c[1] = filepath.Base(c[1])
		}
		l = append(l, strings.Join(c, " "))
	}
	return l
}

func (b *banc) paquets() string { return filepath.Join(b.dossier, Dossier, dossierPaquets) }

// appel returns the expected call of the fake dpkg for the package of
// version v.
func (b *banc) appel(v string, contenu []byte) string {
	return "-i " + nomPaquet(v, "arm64") + " " + empreinte(contenu)
}

func (b *banc) etat() etatMaj {
	b.t.Helper()
	j, err := os.ReadFile(filepath.Join(b.dossier, Dossier, fichierEtat))
	if err != nil {
		b.t.Fatal(err)
	}
	var e etatMaj
	if err := json.Unmarshal(j, &e); err != nil {
		b.t.Fatal(err)
	}
	return e
}

// garde returns the content of the kept package of version v, nil if
// missing.
func (b *banc) garde(v string) []byte {
	c, err := os.ReadFile(filepath.Join(b.paquets(), nomPaquet(v, "arm64")))
	if err != nil {
		return nil
	}
	return c
}
