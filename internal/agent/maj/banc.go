package maj

import (
	"time"

	"github.com/Ops-Lorva/relais/internal/agentclient"
)

// Banc règle le paquet pour un banc d'essai qui joue lui-même dpkg, root
// (relais-maj.path) et le redémarrage de l'agent : chemins et délais à la
// place de ceux du boîtier. Une valeur vide garde celle du boîtier.
// Regler les applique, avant de lancer quoi que ce soit, et rend de quoi
// les remettre ; la version qui tourne se donne ensuite à chaque appel.
type Banc struct {
	Dpkg, Sain, Racine, CacheAPT, Socket, Web      string
	DelaiSain, PeriodeSain, PeriodeEtat, DelaiPret time.Duration
}

// Regler applique les réglages de b ; remettre rend ceux d'avant.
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

// Appliquer est Appliquer par le binaire de version donnée.
func (Banc) Appliquer(dossier, version string) error { return appliquerDemande(dossier, version) }

// Brancher est Brancher pour l'agent de version donnée.
func (Banc) Brancher(c *agentclient.Client, dossier string, url func() string, version string) {
	brancher(c, dossier, url, version)
}
