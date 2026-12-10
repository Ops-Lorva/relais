package cliguard

import (
	"slices"
	"testing"
)

// TestAlwaysAPerson: what replaces or reloads the configuration, sends
// files to or from the network, or changes the boot image is hard on
// every platform that spells it (the auditor's table).
func TestAlwaysAPerson(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX, Comware} {
		checkLines(t, p, []lineCase{
			// Transfers to or from an address.
			{"backup startup-configuration to 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"backup startup-configuration to 2001:db8::9 x.cfg", Hard, ReasonNetworkCopy},
			{"restore startup-configuration from 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"export config 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"upload running-config 10.0.0.9", Hard, ReasonNetworkCopy},
			{"download x.cfg 10.0.0.9", Hard, ReasonNetworkCopy},
			{"transfer x.bin 10.0.0.9", Hard, ReasonNetworkCopy},
			{"import config http://10.0.0.9/x", Hard, ReasonNetworkCopy},
			{"tftp-server nvram:startup-config", Hard, ReasonNetworkCopy},
			{"tftp-server flash:x.bin", Hard, ReasonNetworkCopy},
			{"tftp-server acl 2000", Hard, ReasonNetworkCopy},

			// The running configuration replaced or rolled back.
			{"configure replace flash:x.cfg force", Hard, ReasonReplaceConfig},
			{"conf rep flash:x.cfg", Hard, ReasonReplaceConfig},
			{"configure replace bootflash:x.cfg", Hard, ReasonReplaceConfig},
			{"rollback running-config checkpoint c1", Hard, ReasonReplaceConfig},
			{"checkpoint rollback c1", Hard, ReasonReplaceConfig},
			{"checkpoint auto 5", Hard, ReasonReplaceConfig},
			{"configuration replace file flash:/x.cfg", Hard, ReasonReplaceConfig},
			{"rollback configuration to file flash:/x.cfg", Hard, ReasonReplaceConfig},
			{"do configure replace flash:x.cfg", Hard, ReasonReplaceConfig},

			// The saved configuration overwritten from another source.
			{"copy flash:x.cfg startup-config", Hard, ReasonReplaceConfig},
			{"copy tftp://10.0.0.9/x.cfg startup-config", Hard, ReasonNetworkCopy},
			{"copy bootflash:x.cfg startup-config", Hard, ReasonReplaceConfig},
			{"copy config x.cfg config startup-config", Hard, ReasonReplaceConfig},
			{"copy tftp startup-config 10.0.0.9 x.cfg", Hard, ReasonNetworkCopy},
			{"copy checkpoint c1 startup-config", Hard, ReasonReplaceConfig},
			{"copy start start", Hard, ReasonReplaceConfig},
			{"startup saved-configuration x.cfg", Hard, ReasonReplaceConfig},
			{"startup-default primary config x.cfg", Hard, ReasonReplaceConfig},

			// Boot image and register.
			{"boot-loader file flash:/x.ipe slot 1 main", Hard, ReasonReload},
			{"boot-loader update all", Hard, ReasonReload},
			{"bootrom update file flash:/x.bin slot 1", Hard, ReasonReload},
			{"startup bootrom-access enable", Hard, ReasonReload},
			{"config-register 0x2142", Hard, ReasonReload},
			{"copy tftp flash 10.0.0.9 x.swi primary", Hard, ReasonNetworkCopy},
			{"copy tftp://10.0.0.9/x.swi primary", Hard, ReasonNetworkCopy},
			{"copy sftp://u@10.0.0.9/x.swi secondary", Hard, ReasonNetworkCopy},
			{"copy flash:x.swi primary", Hard, ReasonReload},

			// Saving the running configuration stays approval.
			{"write memory", Approval, ReasonSaveOrCopy},
			{"wr mem", Approval, ReasonSaveOrCopy},
			{"save", Approval, ReasonSaveOrCopy},
			{"save force", Approval, ReasonSaveOrCopy},
			{"copy running-config startup-config", Approval, ReasonSaveOrCopy},
			{"copy run start", Approval, ReasonSaveOrCopy},
			{"copy system:running-config nvram:startup-config", Approval, ReasonSaveOrCopy},
			{"copy running-config flash:x.cfg", Approval, ReasonSaveOrCopy},
			{"copy tftp://10.0.0.9/x.cfg running-config", Hard, ReasonNetworkCopy},
			{"configure terminal", Approval, ReasonConfigMode},
			{"conf t", Approval, ReasonConfigMode},

			// Client settings of a transfer protocol send nothing.
			{"ip ftp username u", Approval, ReasonUnknownCommand},
			{"ip ftp source-interface Gi0/0", Approval, ReasonUnknownCommand},
			{"ip tftp source-interface Gi0/0", Approval, ReasonUnknownCommand},
			{"ip scp server enable", Hard, ReasonNetworkCopy},
		})
	}
}

// TestDefinedWords: an alias, a CLI variable, or a line the guard does
// not know (it may define a word in a syntax it does not model) makes a
// later unknown word hard.
func TestDefinedWords(t *testing.T) {
	for _, c := range []struct {
		p    Platform
		cmds []string
		want []Class
	}{
		{NXOS, []string{"conf t", "cli alias name zz rel", "end", "zz"}, []Class{Approval, Hard, Hard, Hard}},
		{NXOS, []string{"conf t", "cli alias name zz wr e", "end", "zz"}, []Class{Approval, Hard, Hard, Hard}},
		{NXOS, []string{"cli alias name zz rel"}, []Class{Hard}},
		{NXOS, []string{"conf t", "cli var name v rel", "end", "$(v)"}, []Class{Approval, Hard, Hard, Hard}},
		{NXOS, []string{"terminal alias zz rel", "zz"}, []Class{Hard, Hard}},
		{IOS, []string{"conf t", "qq define zz", "zz"}, []Class{Approval, Approval, Hard}},
		{IOS, []string{"conf t", "qq define zz", "do zz"}, []Class{Approval, Approval, Hard}},
		{Comware, []string{"system-view", "qq zz", "zz"}, []Class{Approval, Approval, Hard}},
		// A known word after an unknown one stays as it was.
		{IOS, []string{"conf t", "qq define zz", "hostname x", "end"}, []Class{Approval, Approval, Approval, Approval}},
		// Usual configuration batches: every word is known.
		{IOS, []string{"configure terminal", "interface gi1/0/5", "description uplink", "switchport mode access",
			"switchport access vlan 10", "spanning-tree portfast", "no shutdown", "exit", "ip route 10.0.0.0 255.0.0.0 10.1.1.1",
			"ntp server 10.0.0.1", "logging host 10.0.0.2", "end"}, nil},
		{Comware, []string{"system-view", "sysname sw1", "vlan 10", "name users", "quit", "interface GigabitEthernet1/0/5",
			"port link-type access", "port access vlan 10", "undo shutdown", "return"}, nil},
		{ArubaOSSwitch, []string{"config", "hostname sw1", "vlan 10", "name users", "untagged 1-4", "exit",
			"interface 5", "name printer", "enable", "exit", "write memory"}, nil},
		{AOSCX, []string{"config", "hostname sw1", "vlan 10", "name users", "exit", "interface 1/1/5",
			"no shutdown", "vlan access 10", "exit", "write memory"}, nil},
	} {
		_, v, err := Classify(c.p, c.cmds)
		if err != nil {
			t.Fatalf("%q: %v", c.cmds, err)
		}
		for i := range c.cmds {
			want := Approval
			if c.want != nil {
				want = c.want[i]
			}
			if v[i].Class != want {
				t.Errorf("%s %q line %d = %s (%s), want %s", c.p, c.cmds, i+1, v[i].Class, v[i].Reason, want)
			}
		}
	}
}

// TestLinuxDefinitions: a line that defines a word or changes the shell
// is hard, and so is every line after it.
func TestLinuxDefinitions(t *testing.T) {
	checkLines(t, Linux, []lineCase{
		{"alias zz=reboot", Hard, ReasonScripted},
		{"alias", Hard, ReasonScripted},
		{"unalias ls", Hard, ReasonScripted},
		{"function zz", Hard, ReasonScripted},
		{"source /tmp/x", Hard, ReasonScripted},
		{". /tmp/x", Hard, ReasonScripted},
		{"export PATH=/tmp", Hard, ReasonScripted},
		{"hash -p /tmp/x ls", Hard, ReasonScripted},
		{"enable -n kill", Hard, ReasonScripted},
	})
	for _, cmds := range [][]string{
		{"alias zz=rm", "zz -rf /srv"},
		{"alias zz=/sbin/reb", "zz"},
		{"alias ls=reboot", "ls"},
		{"alias uptime=reboot", "uptime"},
	} {
		class, v, err := Classify(Linux, cmds)
		if err != nil {
			t.Fatal(err)
		}
		if class != Hard || slices.ContainsFunc(v, func(x Verdict) bool { return x.Class != Hard }) {
			t.Errorf("%q = %v", cmds, v)
		}
	}
}

// TestCopyNetworkFirst: a network word anywhere in a copy, source or
// destination, is hard before any other reading of the line; only the
// exact forms of saving the running configuration stay approval.
func TestCopyNetworkFirst(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX, Comware} {
		checkLines(t, p, []lineCase{
			{"copy running-config tftp://10.0.0.9/x:startup-config", Hard, ReasonNetworkCopy},
			{"copy run scp://h/a:startup-config", Hard, ReasonNetworkCopy},
			{"copy running-config 10.0.0.9:startup-config", Hard, ReasonNetworkCopy},
			{"copy running-config u@h:startup-config", Hard, ReasonNetworkCopy},
			{"copy running-config h.example.com:startup-config", Hard, ReasonNetworkCopy},
			{"copy tftp://10.0.0.9/x.bin flash:", Hard, ReasonNetworkCopy},
			{"copy tftp://10.0.0.9/x.cfg running-config", Hard, ReasonNetworkCopy},
			{"copy r s", Hard, ReasonNetworkCopy},
			{"copy /erase tftp: flash:", Hard, ReasonErase},
			{"copy run //10.0.0.9/share/x", Hard, ReasonNetworkCopy},
			{"copy /noverify run //host/share/x", Hard, ReasonNetworkCopy},

			{"copy running-config startup-config", Approval, ReasonSaveOrCopy},
			{"copy run start", Approval, ReasonSaveOrCopy},
			{"copy running-config nvram:startup-config", Approval, ReasonSaveOrCopy},
			{"copy running-config startup-config:", Approval, ReasonSaveOrCopy},
			{"copy system:running-config nvram:startup-config", Approval, ReasonSaveOrCopy},
			{"copy run flash:x:startup-config", Approval, ReasonSaveOrCopy},
		})
	}
}

// TestTransferByWord: a transfer verb is hard by its command word alone,
// whatever its arguments name (a host name, no file); so is output sent
// to a file or a server (| redirect, | append, | tee, >).
func TestTransferByWord(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX, Comware} {
		checkLines(t, p, []lineCase{
			{"backup startup-configuration to tftp.example.com", Hard, ReasonNetworkCopy},
			{"restore startup-configuration from host.example x.cfg", Hard, ReasonNetworkCopy},
			{"rest startup-configuration from host", Hard, ReasonNetworkCopy},
			{"export x", Hard, ReasonNetworkCopy},
			{"import", Hard, ReasonNetworkCopy},
			{"upl x", Hard, ReasonNetworkCopy},
			{"download host", Hard, ReasonNetworkCopy},
			{"transfer", Hard, ReasonNetworkCopy},
			{"archive", Hard, ReasonNetworkCopy},
			{"do backup x", Hard, ReasonNetworkCopy},
			{"show run | redirect flash:x", Hard, ReasonNetworkCopy},
			{"show run | append host:x", Hard, ReasonNetworkCopy},
			{"show run | tee x", Hard, ReasonNetworkCopy},
			{"show run >> x", Hard, ReasonNetworkCopy},
			// What stays as it was.
			{"reset counters", Approval, ReasonClear},
			{"show run | include hostname", Approval, ReasonDevicePipe},
			{"ping 10.0.0.1", ReadOnly, ""},
			{"archive log config", Hard, ReasonScripted},
			{"archive download-sw tftp://10.0.0.9/x.tar", Hard, ReasonReload},
		})
	}
}
