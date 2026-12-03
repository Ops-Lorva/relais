package rangement

import "testing"

func TestDossier(t *testing.T) {
	for chemin, attendu := range map[string]string{
		"cisco/scripts/ios/base-config":   "cisco/ios",
		"cisco/configs/access-switch.cfg": "cisco",
		"cisco/configs/ios/access-base":   "cisco/ios",
		"network/discovery":               "network",
		"network/scripts/discovery":       "network",
		"scripts/cisco/ios/x":             "cisco/ios",
		"configs/cisco/base":              "cisco",
		"scripts/diagnostic":              "",
		"diagnostic":                      "",
		"cisco/scripts-ios/x":             "cisco/scripts-ios",
		"myscripts/configsx/x":            "myscripts/configsx",
	} {
		if d := Dossier(chemin); d != attendu {
			t.Errorf("Dossier(%q) = %q, %q attendu", chemin, d, attendu)
		}
	}
}
