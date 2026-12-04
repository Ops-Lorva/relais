package agent

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// ArchPaquet rend l'architecture Debian du paquet de cet agent, annoncée
// au hub dans bonjour : runtime.GOARCH, armhf pour arm compilé avec
// GOARM=7 (flottants matériels).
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
