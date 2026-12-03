package menu

import (
	"fmt"
	"strings"
)

// fichiers liste les dossiers du boîtier ; le dépôt et la copie passent
// par SCP dans echange/.
func (m *menu) fichiers() {
	var l []string
	for _, d := range []string{"echange", "depots", "captures"} {
		l = append(l, ansiGras+m.t("menu.files."+d)+ansiNormal)
		fs, err := m.svc.Fichiers(d)
		switch {
		case err != nil:
			l = append(l, "  "+m.t("menu.error", err))
		case len(fs) == 0:
			l = append(l, "  "+m.t("menu.files.empty"))
		}
		for _, f := range fs {
			l = append(l, fmt.Sprintf("  %-40s %s", f.Nom, taille(f.Taille)))
		}
		l = append(l, "")
	}
	adresse := m.nom()
	if a := m.svc.Etat().Reseau.Adresses; len(a) > 0 {
		adresse, _, _ = strings.Cut(a[0], "/")
	}
	l = append(l, m.t("menu.files.scp", "tech@"+adresse+":echange/"))
	m.message(m.t("menu.files"), l...)
}

// taille écrit une taille en octets, Kio, Mio ou Gio.
func taille(n int64) string {
	const k = 1024
	switch {
	case n < k:
		return fmt.Sprintf("%d o", n)
	case n < k*k:
		return fmt.Sprintf("%.1f Kio", float64(n)/k)
	case n < k*k*k:
		return fmt.Sprintf("%.1f Mio", float64(n)/(k*k))
	}
	return fmt.Sprintf("%.1f Gio", float64(n)/(k*k*k))
}
