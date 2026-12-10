package agent

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// ArchPaquet returns the Debian architecture of this agent's package,
// announced to the hub in bonjour: runtime.GOARCH, armhf for arm built
// with GOARM=7 (hardware floating point).
func ArchPaquet() string {
	goarm := ""
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "GOARM" {
				goarm = s.Value
			}
		}
	}
	return archPaquet(runtime.GOARCH, goarm)
}

func archPaquet(goarch, goarm string) string {
	if goarch == "arm" && strings.HasPrefix(goarm, "7") && !strings.Contains(goarm, "softfloat") {
		return "armhf"
	}
	return goarch
}
