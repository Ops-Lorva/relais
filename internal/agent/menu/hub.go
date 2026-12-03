package menu

import (
	"context"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// hub montre le lien au hub ; un boîtier non rattaché s'y appaire.
func (m *menu) hub() {
	titre := i18n.T(m.langue, "menu.hub")
	h := m.svc.Hub()
	if h.Provisionne {
		l := []string{i18n.T(m.langue, "menu.hub.provisioned", h.URL)}
		if h.EnLigne {
			l = append(l, i18n.T(m.langue, "menu.hub.online", h.Chemin))
		} else {
			l = append(l, i18n.T(m.langue, "menu.hub.offline"))
			if h.Cause != "" {
				l = append(l, i18n.T(m.langue, "menu.hub.cause", h.Cause))
			}
		}
		m.message(titre, l...)
		return
	}
	if _, ok := m.choisir(titre, []string{i18n.T(m.langue, "menu.hub.not_provisioned")}, []string{i18n.T(m.langue, "menu.hub.pair")}, i18n.T(m.langue, "menu.back")); !ok {
		return
	}
	m.page(i18n.T(m.langue, "menu.hub.pair"), nil)
	url, ok := m.saisirValide(i18n.T(m.langue, "menu.hub.url"), func(s string) bool { return strings.HasPrefix(s, "https://") })
	if !ok {
		return
	}
	code, ok := m.saisirValide(i18n.T(m.langue, "menu.hub.code"), func(s string) bool { return s != "" })
	if !ok {
		return
	}
	ctx, fin := context.WithTimeout(context.Background(), time.Minute)
	defer fin()
	m.resultat(titre, m.svc.Appairer(ctx, url, code), i18n.T(m.langue, "menu.hub.paired"))
}
