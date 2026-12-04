package formulaire

import "strings"

// lireCondition lit un visible_si : « champ == valeur », « champ !=
// valeur » ou « champ » seul (case cochée, valeur non vide). Les
// guillemets simples ou doubles autour de la valeur sont ôtés. Vide :
// nil (toujours visible).
func lireCondition(s string) *Condition {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, op := range []string{"==", "!="} {
		if g, d, ok := strings.Cut(s, op); ok {
			v := strings.TrimSpace(d)
			if len(v) >= 2 && (v[0] == '\'' || v[0] == '"') && v[len(v)-1] == v[0] {
				v = v[1 : len(v)-1]
			}
			return &Condition{Champ: strings.TrimSpace(g), Operateur: op, Valeur: v}
		}
	}
	return &Condition{Champ: s, Operateur: "=="}
}

// Visibles dit, pour chaque champ, s'il est affiché avec les valeurs
// postées. Un champ dont la condition porte sur un champ masqué (ou
// inconnu) est masqué ; une condition en boucle masque les champs pris
// dedans.
func Visibles(champs []Champ, valeurs map[string][]string) map[string]bool {
	parID := make(map[string]Champ, len(champs))
	for _, c := range champs {
		parID[c.ID] = c
	}
	vis := make(map[string]bool, len(champs))
	enCours := map[string]bool{}
	var visible func(id string) bool
	visible = func(id string) bool {
		if v, ok := vis[id]; ok {
			return v
		}
		c, ok := parID[id]
		if !ok || enCours[id] {
			return false
		}
		enCours[id] = true
		v := c.VisibleSi == nil || (visible(c.VisibleSi.Champ) && remplie(parID[c.VisibleSi.Champ], valeurs, c.VisibleSi))
		delete(enCours, id)
		vis[id] = v
		return v
	}
	for _, c := range champs {
		visible(c.ID)
	}
	return vis
}

// remplie dit si la condition cond est vraie pour le champ ref.
func remplie(ref Champ, valeurs map[string][]string, cond *Condition) bool {
	brut := valeurs[ref.ID]
	v := ""
	if len(brut) > 0 {
		v = strings.TrimSpace(brut[0])
	}
	if ref.Type == "case" {
		if b, ok := lireCase(v); ok && b {
			v = "true"
		} else {
			v = "false"
		}
	}
	switch {
	case cond.Valeur == "" && cond.Operateur == "==":
		return v != "" && v != "false"
	case cond.Operateur == "!=":
		return v != cond.Valeur
	default:
		return v == cond.Valeur
	}
}
