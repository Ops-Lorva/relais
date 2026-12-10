package i18n

// categorie returns the plural form of n in the language: "one" or
// "other". In French, 0 and 1 are singular; in English and Spanish, only
// 1.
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
