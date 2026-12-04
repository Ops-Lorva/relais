package menu

import "github.com/Ops-Lorva/relais/internal/i18n"

// scripts est l'entrée « Scripts » du menu principal : liste, formulaire
// en texte, sortie en direct, clés en attente de confiance.
//
// Bouchon de la tâche 0 du jalon 5 : le corps est la tâche 9.
func (m *menu) scripts() {
	m.message(i18n.T(m.langue, "menu.scripts"), i18n.T(m.langue, "menu.scripts.none"))
}
