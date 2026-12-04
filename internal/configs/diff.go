package configs

import "strings"

// Comparaison ligne à ligne par l'algorithme de Myers (« An O(ND)
// Difference Algorithm and Its Variations », 1986) : le plus court script
// d'édition, rendu en blocs avec contexte. Toujours appliquée à des
// versions déjà masquées.

// Genre d'une ligne comparée.
type Genre int

const (
	Egal Genre = iota
	Retrait
	Ajout
)

// Op est une ligne du script d'édition.
type Op struct {
	Genre Genre
	Texte string
}

// Signe rend le préfixe de la ligne : « - » retrait, « + » ajout.
func (o Op) Signe() string {
	switch o.Genre {
	case Retrait:
		return "-"
	case Ajout:
		return "+"
	}
	return " "
}

// Bloc est une suite de lignes autour de changes, avec le numéro (à
// partir de 1) de sa première ligne dans chaque version.
type Bloc struct {
	DebutA, DebutB int
	Lignes         []Op
}

// decouper rend les lignes d'un texte, sans la fin de ligne finale.
func decouper(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
}

// Comparer rend le plus court script d'édition qui mène de a à b.
func Comparer(a, b []string) []Op {
	n, m := len(a), len(b)
	max := n + m
	if max == 0 {
		return nil
	}
	decalage := max
	v := make([]int, 2*max+2)
	var traces [][]int
fin:
	for d := 0; d <= max; d++ {
		traces = append(traces, append([]int(nil), v...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[decalage+k-1] < v[decalage+k+1]) {
				x = v[decalage+k+1] // descente : ajout
			} else {
				x = v[decalage+k-1] + 1 // à droite : retrait
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[decalage+k] = x
			if x >= n && y >= m {
				break fin
			}
		}
	}
	// Remontée : de (n, m) au départ ; traces[d] est v avant le pas d.
	var ops []Op
	x, y := n, m
	for d := len(traces) - 1; d > 0; d-- {
		v := traces[d]
		k := x - y
		var kp int
		if k == -d || (k != d && v[decalage+k-1] < v[decalage+k+1]) {
			kp = k + 1
		} else {
			kp = k - 1
		}
		xp := v[decalage+kp]
		yp := xp - kp
		for x > xp && y > yp {
			x, y = x-1, y-1
			ops = append(ops, Op{Egal, a[x]})
		}
		if x == xp {
			y--
			ops = append(ops, Op{Ajout, b[y]})
		} else {
			x--
			ops = append(ops, Op{Retrait, a[x]})
		}
	}
	for x > 0 && y > 0 {
		x, y = x-1, y-1
		ops = append(ops, Op{Egal, a[x]})
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops
}

// Blocs groupe le script en blocs de changes, avec contexte lignes
// inchangées autour ; deux changes séparés d'au plus 2×contexte lignes
// partagent un bloc. Aucun change : aucun bloc.
func Blocs(ops []Op, contexte int) []Bloc {
	var blocs []Bloc
	// Positions dans a et b avant chaque op.
	pa, pb := make([]int, len(ops)), make([]int, len(ops))
	ia, ib := 0, 0
	for i, o := range ops {
		pa[i], pb[i] = ia, ib
		if o.Genre != Ajout {
			ia++
		}
		if o.Genre != Retrait {
			ib++
		}
	}
	i := 0
	for i < len(ops) {
		if ops[i].Genre == Egal {
			i++
			continue
		}
		debut := max(0, i-contexte)
		fin := i // dernier change du bloc
		for j := i + 1; j < len(ops) && j <= fin+2*contexte+1; j++ {
			if ops[j].Genre != Egal {
				fin = j
			}
		}
		dernier := min(len(ops)-1, fin+contexte)
		blocs = append(blocs, Bloc{DebutA: pa[debut] + 1, DebutB: pb[debut] + 1, Lignes: ops[debut : dernier+1]})
		i = dernier + 1
	}
	return blocs
}
