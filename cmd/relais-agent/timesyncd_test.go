package main

import (
	"regexp"
	"testing"
)

// TestTimesyncdRecommande: the system helper sets up NTP through
// systemd-timesyncd, absent from a minimal Debian. The package recommends
// it and install.sh installs it if missing (unless another NTP daemon is
// in place).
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
