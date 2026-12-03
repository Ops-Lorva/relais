package menu

import (
	"context"
	"strings"
	"time"
)

// hub montre le lien au hub ; un boîtier non rattaché s'y appaire.
func (m *menu) hub() {
	titre := m.t("menu.hub")
	h := m.svc.Hub()
	if h.Provisionne {
		l := []string{m.t("menu.hub.provisioned", h.URL)}
		if h.EnLigne {
			l = append(l, m.t("menu.hub.online", h.Chemin))
		} else {
			l = append(l, m.t("menu.hub.offline"))
			if h.Cause != "" {
				l = append(l, m.t("menu.hub.cause", h.Cause))
			}
		}
		m.message(titre, l...)
		return
	}
	if _, ok := m.choisir(titre, []string{m.t("menu.hub.not_provisioned")}, []string{m.t("menu.hub.pair")}, m.t("menu.back")); !ok {
		return
	}
	m.page(m.t("menu.hub.pair"), nil)
	url, ok := m.saisirValide(m.t("menu.hub.url"), func(s string) bool { return strings.HasPrefix(s, "https://") })
	if !ok {
		return
	}
	code, ok := m.saisirValide(m.t("menu.hub.code"), func(s string) bool { return s != "" })
	if !ok {
		return
	}
	ctx, fin := context.WithTimeout(context.Background(), time.Minute)
	defer fin()
	m.resultat(titre, m.svc.Appairer(ctx, url, code), m.t("menu.hub.paired"))
}
