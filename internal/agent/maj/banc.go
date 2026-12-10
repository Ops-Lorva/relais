package maj

import (
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// Banc sets up the package for a test bench that itself plays dpkg, root
// (relais-maj.path) and the agent's restart: paths and timeouts in place
// of the box's. An empty value keeps the box's. Regler applies them,
// before starting anything, and returns what restores them; the running
// version is then given at each call.
type Banc struct {
	Dpkg, Sain, Racine, CacheAPT, Socket, Web      string
	DelaiSain, PeriodeSain, PeriodeEtat, DelaiPret time.Duration
}

// Regler applies b's settings; remettre restores the previous ones.
func (b Banc) Regler() (remettre func()) {
	var fins []func()
	chaine := func(p *string, v string) {
		if v != "" {
			avant := *p
			*p = v
			fins = append(fins, func() { *p = avant })
		}
	}
	duree := func(p *time.Duration, v time.Duration) {
		if v != 0 {
			avant := *p
			*p = v
			fins = append(fins, func() { *p = avant })
		}
	}
	chaine(&cheminDpkg, b.Dpkg)
	chaine(&cheminSain, b.Sain)
	chaine(&racineConfiance, b.Racine)
	chaine(&cacheAPT, b.CacheAPT)
	chaine(&cheminSocket, b.Socket)
	chaine(&adresseWeb, b.Web)
	duree(&delaiSain, b.DelaiSain)
	duree(&periodeSain, b.PeriodeSain)
	duree(&periodeEtat, b.PeriodeEtat)
	duree(&delaiPret, b.DelaiPret)
	return func() {
		for _, f := range fins {
			f()
		}
	}
}

// Appliquer is Appliquer by the binary of the given version.
func (Banc) Appliquer(dossier, version string) error { return appliquerDemande(dossier, version) }

// Brancher is Brancher for the agent of the given version.
func (Banc) Brancher(c *agentclient.Client, dossier string, url func() string, version string) {
	brancher(c, dossier, url, version)
}
