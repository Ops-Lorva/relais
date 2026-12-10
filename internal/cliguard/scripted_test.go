package cliguard

import (
	"slices"
	"testing"
)

// TestScripted: commands that program or trigger other commands (EEM,
// kron, scheduler, shells, interpreters, aliases, macros, rollback
// timers) are hard on every network platform, abbreviated or after do.
func TestScripted(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX, Comware} {
		checkLines(t, p, []lineCase{
			{"event manager applet X", Hard, ReasonScripted},
			{"ev man app X", Hard, ReasonScripted},
			{"event timer countdown time 10", Hard, ReasonScripted},
			{"action 1 reload", Hard, ReasonScripted},
			{"action 1.0 cli command \"enable\"", Hard, ReasonScripted},
			{"kron policy-list X", Hard, ReasonScripted},
			{"kr occ X in 1 oneshot", Hard, ReasonScripted},
			{"scheduler job name X", Hard, ReasonScripted},
			{"sch job name X", Hard, ReasonScripted},
			{"job X", Hard, ReasonScripted},
			{"tclsh", Hard, ReasonScripted},
			{"tc", Hard, ReasonScripted},
			{"do tclsh", Hard, ReasonScripted},
			{"python bootflash:x.py", Hard, ReasonScripted},
			{"py", Hard, ReasonScripted},
			{"guestshell run x", Hard, ReasonScripted},
			{"run bash sudo reboot", Hard, ReasonScripted},
			{"run guestshell", Hard, ReasonScripted},
			{"run-script bootflash:x", Hard, ReasonScripted},
			{"source x.tcl", Hard, ReasonScripted},
			{"start-shell", Hard, ReasonScripted},
			{"bash", Hard, ReasonScripted},
			{"alias exec zz reload", Hard, ReasonScripted},
			{"al exec zz show run", Hard, ReasonScripted},
			{"do alias exec zz reload", Hard, ReasonScripted},
			{"macro name X", Hard, ReasonScripted},
			{"macro apply X", Hard, ReasonScripted},
			{"autonomic", Hard, ReasonScripted},
			{"archive log config", Hard, ReasonScripted},
			{"archive rollback", Hard, ReasonScripted},
			{"time-period 60", Hard, ReasonScripted},
			{"configure terminal revert timer 5", Hard, ReasonScripted},
			{"configure replace flash:x time 5", Hard, ReasonScripted},

			// reload anywhere in the line, and in a quoted string.
			{"exec \"reload\"", Hard, ReasonReload},
			{"puts [exec \"reload\"]", Hard, ReasonReload},
			{"x \"write erase\"", Hard, ReasonErase},
			{"x \"r\"", Hard, ReasonReload},
			{"description boot camp", Hard, ReasonReload},
			{"no boot system", Hard, ReasonReload},
			{"foo reload in 10", Hard, ReasonReload},
			{"foo reload at 23:00", Hard, ReasonReload},

			// What stays as it was.
			{"lldp run", Approval, ReasonUnknownCommand},
			{"cdp run", Approval, ReasonUnknownCommand},
			{"mac address-table aging-time 300", Approval, ReasonUnknownCommand},
			{"description link for printers", Approval, ReasonUnknownCommand},
			{"archive config", Approval, ReasonSaveOrCopy},
			{"configure terminal", Approval, ReasonConfigMode},
		})
	}
}

// TestScriptedShow: reading what is scheduled stays read-only.
func TestScriptedShow(t *testing.T) {
	for _, p := range []Platform{IOS, NXOS, ArubaOSSwitch, AOSCX} {
		checkLines(t, p, []lineCase{
			{"show reload", ReadOnly, ""},
			{"show kron schedule", ReadOnly, ""},
			{"show event manager policy registered", ReadOnly, ""},
			{"show alias", ReadOnly, ""},
		})
	}
	checkLines(t, Comware, []lineCase{{"display scheduler job", ReadOnly, ""}})
}

// TestScriptedBatch: once a batch defines an alias or enters a sub-mode
// the guard does not model, every later line it does not recognise is
// hard (the auditor's EEM applet, tclsh, alias).
func TestScriptedBatch(t *testing.T) {
	for _, c := range []struct {
		p    Platform
		cmds []string
		want []Class
	}{
		{IOS, []string{"configure terminal", "event manager applet X", "event timer countdown time 10", "action 1 reload", "end"},
			[]Class{Approval, Hard, Hard, Hard, Hard}},
		{IOS, []string{"tclsh", "exec \"reload\""}, []Class{Hard, Hard}},
		{IOS, []string{"tclsh", "puts hello"}, []Class{Hard, Hard}},
		{IOS, []string{"alias exec zz reload", "zz"}, []Class{Hard, Hard}},
		{IOS, []string{"alias exec zz reload", "show clock"}, []Class{Hard, ReadOnly}},
		{NXOS, []string{"run bash sudo reboot"}, []Class{Hard}},
		{NXOS, []string{"run bash", "rm -rf /bootflash"}, []Class{Hard, Hard}},
		{IOS, []string{"zz"}, []Class{Approval}},
		{IOS, []string{"configure terminal", "hostname x", "end"}, []Class{Approval, Approval, Approval}},
	} {
		class, v, err := Classify(c.p, c.cmds)
		if err != nil {
			t.Fatalf("%q: %v", c.cmds, err)
		}
		for i, want := range c.want {
			if v[i].Class != want {
				t.Errorf("%s %q line %d = %s (%s), want %s", c.p, c.cmds, i+1, v[i].Class, v[i].Reason, want)
			}
		}
		if wantBatch := slices.Max(c.want); class != wantBatch {
			t.Errorf("%q: batch %s, want %s", c.cmds, class, wantBatch)
		}
	}
	_, v, _ := Classify(IOS, []string{"alias exec zz reload", "zz"})
	if v[1].Reason != ReasonScripted {
		t.Errorf("line after an alias: reason %q", v[1].Reason)
	}
}

// TestInterfaceInQuotes: an interface named in a quoted string (EEM
// action cli command) or after another word counts.
func TestInterfaceInQuotes(t *testing.T) {
	line := []string{"action 1.0 cli command \"interface gi1/0/5\""}
	if !TouchesInterface(line, "Gi1/0/5") {
		t.Error("TouchesInterface: quoted interface missed")
	}
	if !EntersInterface(line) {
		t.Error("EntersInterface: quoted interface missed")
	}
	if !TouchesInterface([]string{"action 1.0 cli command \"interface 5\""}, "5") {
		t.Error("TouchesInterface: quoted Aruba port missed")
	}
	if !EntersInterface([]string{"x interface 5"}) {
		t.Error("EntersInterface: interface after another word missed")
	}
	if TouchesInterface(line, "Gi1/0/6") {
		t.Error("TouchesInterface: another port")
	}
}
