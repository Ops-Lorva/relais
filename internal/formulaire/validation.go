package formulaire

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Erreurs de validation (clés i18n, par champ).
const (
	ErreurRequis    = "form.error.required"
	ErreurUneValeur = "form.error.single"
	ErreurNombre    = "form.error.number"
	ErreurMin       = "form.error.min"
	ErreurMax       = "form.error.max"
	ErreurMotif     = "form.error.pattern"
	ErreurChoix     = "form.error.choice"
	ErreurListeVide = "form.error.empty_list"
	ErreurCase      = "form.error.checkbox"
	ErreurIP        = "form.error.ip"
	ErreurReseau    = "form.error.network"
	ErreurVLAN      = "form.error.vlan"
	ErreurInterface = "form.error.interface"
	ErreurConnexion = "form.error.connection"
	ErreurType      = "form.error.type"
	ErreurCoffre    = "form.error.vault"
)

var motifInterface = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9/.:-]{0,63}$`)

// Valider contrôle valeurs (formulaire posté) et rend les valeurs à
// transmettre (champs masqués exclus, mot_de_passe compris : à mettre
// dans Secrets par l'appelant) et les erreurs par champ (clés i18n). À la
// moindre erreur, les valeurs rendues sont nil : rien à lancer. Une case
// vaut "true" ou "false" ; un champ multiple, ses valeurs séparées par
// une espace ; un champ vide prend son Defaut.
func Valider(champs []Champ, valeurs map[string][]string) (map[string]string, map[string]string) {
	vis := Visibles(champs, valeurs)
	ok := map[string]string{}
	errs := map[string]string{}
	for _, c := range champs {
		if !vis[c.ID] {
			continue
		}
		v, e := validerChamp(c, valeurs[c.ID])
		if e != "" {
			errs[c.ID] = e
			continue
		}
		if v != "" || c.Type == "case" || c.Requis {
			ok[c.ID] = v
		}
	}
	coffre(champs, ok, errs)
	if len(errs) > 0 {
		return nil, errs
	}
	return ok, errs
}

// coffre : hors CoffrePartout (admin), un identifiant du coffre ne part
// que vers une connexion déclarée sur le boîtier ; vers une adresse
// saisie ou seulement proposée, ou sans connexion (le script choisit seul
// sa cible), il se saisit à la main (red team J5).
func coffre(champs []Champ, ok, errs map[string]string) {
	if !slices.ContainsFunc(champs, func(c Champ) bool { return c.Type == TypeConnexion }) {
		for _, i := range champs {
			if i.Type == "identifiant" && ok[i.ID] != "" && !i.CoffrePartout {
				errs[i.ID] = ErreurCoffre
			}
		}
		return
	}
	for _, c := range champs {
		cx, choisie := ok[c.ID]
		if c.Type != TypeConnexion || !choisie || c.CoffrePartout || slices.Contains(c.Declarees, cx) {
			continue
		}
		for _, i := range champs {
			if i.Type == "identifiant" && ok[i.ID] != "" {
				errs[i.ID] = ErreurCoffre
			}
		}
	}
}

// AReafficher rend les valeurs postées à remettre dans le formulaire
// après une erreur : tout sauf les mots de passe, jamais renvoyés.
func AReafficher(champs []Champ, valeurs map[string][]string) map[string][]string {
	re := make(map[string][]string, len(valeurs))
	for _, c := range champs {
		if c.Type != "mot_de_passe" && valeurs[c.ID] != nil {
			re[c.ID] = slices.Clone(valeurs[c.ID])
		}
	}
	return re
}

// validerChamp contrôle les valeurs brutes d'un champ visible.
func validerChamp(c Champ, brut []string) (string, string) {
	var vs []string
	for _, v := range brut {
		if c.Type != "mot_de_passe" {
			v = strings.TrimSpace(v)
		}
		if v != "" {
			vs = append(vs, v)
		}
	}
	if c.Type == "case" {
		switch len(vs) {
		case 0:
			return "false", ""
		case 1:
			if b, ok := lireCase(vs[0]); ok {
				return strconv.FormatBool(b), ""
			}
		}
		return "", ErreurCase
	}
	if estListe(c) && len(c.Options) == 0 && !c.Libre && (c.Requis || c.Source != "" || len(vs) > 0) {
		return "", ErreurListeVide
	}
	if len(vs) == 0 && c.Defaut != nil {
		if d := fmt.Sprint(c.Defaut); d != "" {
			vs = []string{d}
		}
	}
	if len(vs) == 0 {
		if c.Requis {
			return "", ErreurRequis
		}
		return "", ""
	}
	if len(vs) > 1 && !c.Multiple {
		return "", ErreurUneValeur
	}
	for i, v := range vs {
		n, e := validerValeur(c, v)
		if e != "" {
			return "", e
		}
		vs[i] = n
	}
	return strings.Join(vs, " "), ""
}

// estListe dit si le champ se choisit dans une liste.
func estListe(c Champ) bool {
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console", TypeConnexion, TypeDestination:
		return true
	}
	return c.Source != ""
}

// validerValeur contrôle une valeur non vide et la rend normalisée.
func validerValeur(c Champ, v string) (string, string) {
	if estListe(c) && c.Type != TypeConnexion {
		if dansOptions(c.Options, v) {
			return v, ""
		}
		if !c.Libre {
			return "", ErreurChoix
		}
		if e := valeurLibre(c, v); e != "" {
			return "", e
		}
		return v, ""
	}
	switch c.Type {
	case TypeConnexion:
		return validerConnexion(c, v)
	case "texte":
		return v, bornesTexte(c, v)
	case "mot_de_passe":
		return v, ""
	case "nombre":
		x, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return "", ErreurNombre
		}
		return v, bornes(c, x)
	case "ip":
		if a, err := netip.ParseAddr(v); err != nil || a.Zone() != "" {
			return "", ErreurIP
		}
		return v, ""
	case "reseau":
		if p, err := netip.ParsePrefix(v); err != nil || p != p.Masked() {
			return "", ErreurReseau
		}
		return v, ""
	case "vlan":
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4094 {
			return "", ErreurVLAN
		}
		return v, ""
	case "interface":
		if !motifInterface.MatchString(v) {
			return "", ErreurInterface
		}
		return v, ""
	}
	return "", ErreurType
}

// valeurLibre contrôle une saisie libre selon le type du champ (une liste
// lue sur l'équipement garde son type : vlan, interface… ; un choix lu sur
// l'équipement prend le format de sa source).
func valeurLibre(c Champ, v string) string {
	switch c.Source {
	case SourceInterfaces:
		if !motifInterface.MatchString(v) {
			return ErreurInterface
		}
	case SourceVLANs:
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4094 {
			return ErreurVLAN
		}
	}
	switch c.Type {
	case "choix", "identifiant", "fichier", "port_console":
		return bornesTexte(Champ{Motif: c.Motif}, v)
	}
	l := c
	l.Source, l.Libre = "", false
	_, e := validerValeur(l, v)
	return e
}

// validerConnexion : une connexion proposée, ou (champ libre) une adresse
// nouvelle "ssh:<ip>", "telnet:<ip>" ou "<ip>" (SSH).
func validerConnexion(c Champ, v string) (string, string) {
	if dansOptions(c.Options, v) {
		return v, ""
	}
	if !c.Libre {
		return "", ErreurChoix
	}
	proto, adresse, ok := strings.Cut(v, ":")
	if !ok || (proto != "ssh" && proto != "telnet") {
		proto, adresse = "ssh", v
	}
	if a, err := netip.ParseAddr(adresse); err != nil || a.Zone() != "" {
		return "", ErreurConnexion
	}
	return proto + ":" + adresse, ""
}

// bornesTexte contrôle motif (correspondance entière) et longueur.
func bornesTexte(c Champ, v string) string {
	if c.Motif != "" {
		re, err := regexp.Compile(`^(?:` + c.Motif + `)$`)
		if err != nil || !re.MatchString(v) {
			return ErreurMotif
		}
	}
	return bornes(c, float64(utf8.RuneCountInString(v)))
}

// bornes contrôle x entre Min et Max.
func bornes(c Champ, x float64) string {
	if c.Min != nil && x < *c.Min {
		return ErreurMin
	}
	if c.Max != nil && x > *c.Max {
		return ErreurMax
	}
	return ""
}

func dansOptions(opts []Option, v string) bool {
	return slices.ContainsFunc(opts, func(o Option) bool { return o.Valeur == v })
}

// lireCase lit une case : on, true, 1, oui → vrai ; off, false, 0, non → faux.
func lireCase(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "on", "true", "1", "oui", "yes", "si", "sí":
		return true, true
	case "", "off", "false", "0", "non", "no":
		return false, true
	}
	return false, false
}
