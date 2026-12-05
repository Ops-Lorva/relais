package main

import (
	"regexp"
	"testing"
)

// TestTimesyncdRecommande : l'aide système règle le NTP par
// systemd-timesyncd, absent d'une Debian minimale. Le paquet le recommande
// et install.sh l'installe s'il manque (sauf autre démon NTP en place).
func TestTimesyncdRecommande(t *testing.T) {
	if !regexp.MustCompile(`(?m)^Recommends:.*\bsystemd-timesyncd\b`).MatchString(lireDeploy(t, "debian/control.in")) {
		t.Error("control.in sans Recommends: systemd-timesyncd")
	}
	install := lireDeploy(t, "install.sh")
	for _, m := range []string{
		"installer_timesyncd",
		"apt_journal install --no-install-recommends systemd-timesyncd",
		"time-daemon",
	} {
		if !regexp.MustCompile(regexp.QuoteMeta(m)).MatchString(install) {
			t.Errorf("install.sh sans %s", m)
		}
	}
}
