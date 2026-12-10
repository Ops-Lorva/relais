package cliguard

// pagers lists, per platform, the commands the hub sends before the AI's
// to turn the pager off. Linux: none, the read-only forms have no pager.
var pagers = map[Platform][]string{
	IOS:           {"terminal length 0", "terminal width 0"},
	NXOS:          {"terminal length 0", "terminal width 511"},
	ArubaOSSwitch: {"no page"},
	AOSCX:         {"no page"},
	Comware:       {"screen-length disable"},
}

// PagerCommands returns the commands that turn the pager of platform p
// off, nil if there are none. The slice is the caller's.
func PagerCommands(p Platform) []string {
	l := pagers[p]
	if l == nil {
		return nil
	}
	return append([]string(nil), l...)
}
