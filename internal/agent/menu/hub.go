package menu

import (
	"context"
	"strings"
	"time"

	"github.com/Ops-Lorva/relais/internal/i18n"
)

// causes: cause of an inactive tunnel → translation key, with the labels
// of the local page (web, box.hub.cause.*).
var causes = map[string]string{
	"udp_bloque": "menu.hub.cause.udp",
	"noyau":      "menu.hub.cause.kernel",
	"config":     "menu.hub.cause.config",
}

// hub shows the link to the hub; a box not attached is paired there.
func (m *menu) hub() {
	titre := i18n.T(m.langue, "menu.hub")
	h := m.svc.Hub()
	if h.Provisionne {
		e := m.etatHub(h)
		l := []string{m.st.pastille(e.ton) + " " + e.detail, i18n.T(m.langue, "menu.hub.provisioned", h.URL)}
		if !h.EnLigne && h.Cause != "" {
			cause := h.Cause
			if c, ok := causes[cause]; ok {
				cause = i18n.T(m.langue, c)
			}
			l = append(l, i18n.T(m.langue, "menu.hub.cause", cause))
		}
		m.message(titre, l...)
		return
	}
	if _, ok := m.choisir(titre, []string{m.st.pastille(tonEteint) + " " + i18n.T(m.langue, "menu.hub.not_provisioned")}, []string{i18n.T(m.langue, "menu.hub.pair")}, i18n.T(m.langue, "menu.back")); !ok {
		return
	}
	m.page(titre+" › "+i18n.T(m.langue, "menu.hub.pair"), nil)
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
