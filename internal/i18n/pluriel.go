package i18n

// categorie rend la forme plurielle de n dans la langue : "one" ou
// "other". En français, 0 et 1 sont au singulier ; en anglais et en
// espagnol, 1 seulement.
func categorie(langue string, n int) string {
	if n < 0 {
		n = -n
	}
	if langue == "fr" {
		if n <= 1 {
			return "one"
		}
		return "other"
	}
	if n == 1 {
		return "one"
	}
	return "other"
}
