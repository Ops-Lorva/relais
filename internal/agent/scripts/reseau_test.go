package scripts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Ops-Lorva/relais/internal/agentclient"
	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// TestConfinementReseau (red team J5, low): without cgroup v2 or with a
// kernel older than 5.7, RestrictNetworkInterfaces is ignored by systemd;
// the agent says so instead of keeping quiet.
func TestConfinementReseau(t *testing.T) {
	d := t.TempDir()
	v2 := filepath.Join(d, "cgroup.controllers")
	if err := os.WriteFile(v2, []byte("cpuset cpu io memory pids\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(d, "absent")
	for _, c := range []struct {
		controleurs, version string
		pris                 bool
	}{
		{v2, "6.12.63+deb13-amd64", true},
		{v2, "6.6.51+rpt-rpi-v8", true},
		{v2, "5.7.0", true},
		{v2, "5.4.0-1-amd64", false},
		{v2, "4.19.0", false},
		{v2, "inconnu", false},
		{absent, "6.12.63", false},
	} {
		raison := confinementReseau(c.controleurs, c.version)
		if (raison == "") != c.pris {
			t.Errorf("%s, noyau %q : %q", filepath.Base(c.controleurs), c.version, raison)
		}
	}
}

// TestConfinementReseauSignale: at each connection, a confinement not
// enforced is reported to the hub (erreur, ref scripts.reseau); enforced,
// nothing.
func TestConfinementReseauSignale(t *testing.T) {
	for _, version := range []string{"4.19.0", "6.12.63"} {
		b := nouveauBanc(t)
		d := t.TempDir()
		remplacerVar(t, &cheminControleurs, filepath.Join(d, "cgroup.controllers"))
		remplacerVar(t, &cheminVersionNoyau, filepath.Join(d, "osrelease"))
		os.WriteFile(cheminControleurs, nil, 0o644)
		os.WriteFile(cheminVersionNoyau, []byte(version+"\n"), 0o644)
		c := &agentclient.Client{Jeton: "jeton-agent"}
		Brancher(c, b.m, func() string { return "" })
		var recus []agentproto.Erreur
		if c.SurConnecte == nil {
			c.SurConnecte = func(func(agentproto.Message) error) {}
		}
		c.SurConnecte(func(m agentproto.Message) error {
			var e agentproto.Erreur
			if m.Type == agentproto.TErreur && m.Lire(&e) == nil && e.Ref == RefErreurReseau {
				recus = append(recus, e)
			}
			return nil
		})
		if (len(recus) == 1) != (version == "4.19.0") {
			t.Errorf("noyau %s : %+v", version, recus)
		}
	}
}

func remplacerVar[T any](t *testing.T, p *T, v T) {
	t.Helper()
	avant := *p
	*p = v
	t.Cleanup(func() { *p = avant })
}
