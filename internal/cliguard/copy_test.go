package cliguard

import "testing"

// TestAbbreviatedNetworkCopy: after copy, a word that abbreviates a
// network or removable destination (ArubaOS-Switch: copy running-config
// tf 10.0.0.9 x.cfg) is a network copy, on every network platform.
func TestAbbreviatedNetworkCopy(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX, Comware} {
		checkLines(t, p, []lineCase{
			{"copy running-config tf 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy running-config sf user@10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy running-config t 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy startup-config sc u@10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy run f 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy run ht 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy run https 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy run xm", Hard, ReasonNetworkCopy},
			{"copy run usb x.cfg", Hard, ReasonNetworkCopy},
			{"copy run u x.cfg", Hard, ReasonNetworkCopy},
			{"copy running-config startup-config", Approval, ReasonSaveOrCopy},
			{"copy run start", Approval, ReasonSaveOrCopy},
			{"copy flash:a.bin usbflash0:a.bin", Approval, ReasonSaveOrCopy},
		})
	}
}
