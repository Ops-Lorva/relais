package cliguard

import (
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Class is what a command line, or a batch, needs before it runs.
type Class int

const (
	// ReadOnly runs at once, without approval nor elevation.
	ReadOnly Class = iota
	// Approval waits for a human in the hub, except in Go mode.
	Approval
	// Hard always waits for a human in the hub, Go mode or not.
	Hard
)

var classNames = [...]string{"read_only", "approval", "hard"}

func (c Class) String() string {
	if c < 0 || int(c) >= len(classNames) {
		return "class(" + strconv.Itoa(int(c)) + ")"
	}
	return classNames[c]
}

func (c Class) MarshalText() ([]byte, error) {
	if c < 0 || int(c) >= len(classNames) {
		return nil, fmt.Errorf("cliguard: unknown class %d", int(c))
	}
	return []byte(classNames[c]), nil
}

func (c *Class) UnmarshalText(b []byte) error {
	for i, n := range classNames {
		if string(b) == n {
			*c = Class(i)
			return nil
		}
	}
	return fmt.Errorf("cliguard: unknown class %q", b)
}

// Reason says why a line is not read-only; shown to the approver.
type Reason string

const (
	// Hard.
	ReasonReload      Reason = "reload"       // reload, reboot, boot
	ReasonErase       Reason = "erase"        // write erase, erase, format, delete…
	ReasonNetworkCopy Reason = "network_copy" // copy to tftp/ftp/scp/http…
	ReasonShellSyntax Reason = "shell_syntax" // Linux: not one command of plain words
	ReasonShell       Reason = "shell"        // Linux: shell, interpreter, wrapper or editor
	// ReasonScripted: programs or triggers other commands (EEM, kron,
	// scheduler, tclsh, python, bash, alias, macro, rollback timers), or
	// a line the guard does not recognise after one of them in the batch.
	ReasonScripted Reason = "scripted"
	// ReasonBoxPort: the line may change the switch port the box is
	// plugged into (set by the hub, which knows that port: see
	// TouchesInterface, EntersInterface).
	ReasonBoxPort Reason = "box_port"
	// ReasonReplaceConfig: replaces or rolls back the running
	// configuration, or overwrites the saved one from another source.
	ReasonReplaceConfig Reason = "replace_config"
	// ReasonNotInspection: Linux, a command outside the inspection
	// commands, or one of their options that writes, changes the system
	// or never ends.
	ReasonNotInspection Reason = "not_inspection"
	// ReasonSecretShow: an output that prints secrets the scrubbing may
	// not know; an AI never reads a secret, so a person approves it.
	ReasonSecretShow Reason = "secret_show"
	// Hard: any line of a platform the guard does not know.
	ReasonUnknownPlatform Reason = "unknown_platform"
	// Approval.
	ReasonConfigMode     Reason = "config_mode"
	ReasonSaveOrCopy     Reason = "save_or_copy"
	ReasonClear          Reason = "clear"
	ReasonDebug          Reason = "debug"
	ReasonPrivilege      Reason = "privilege"
	ReasonPivot          Reason = "pivot"
	ReasonDevicePipe     Reason = "device_pipe"
	ReasonFileRead       Reason = "file_read"
	ReasonInteractive    Reason = "interactive"
	ReasonTerminal       Reason = "terminal"
	ReasonArguments      Reason = "arguments" // read-only verb, arguments outside the allowed form
	ReasonUnknownCommand Reason = "unknown_command"
)

// Verdict is the classification of one line of a batch. It never carries
// the line itself, which may hold a value typed by the AI.
type Verdict struct {
	Line   int    `json:"line"` // 1-based
	Class  Class  `json:"class"`
	Reason Reason `json:"reason,omitempty"`
}

// Limits of a batch.
const (
	MaxCommands   = 20
	MaxCommandLen = 512
)

// InvalidError refuses a batch: a line is empty, too long, or holds a
// byte outside printable ASCII (control, CR, LF, tab, homoglyph,
// bidirectional character). Line: 1-based, 0 for the batch as a whole.
// The message never repeats the line.
type InvalidError struct {
	Line    int
	Problem string
}

func (e *InvalidError) Error() string {
	if e.Line == 0 {
		return "cliguard: " + e.Problem
	}
	return fmt.Sprintf("cliguard: line %d: %s", e.Line, e.Problem)
}

// Classify classifies a batch of command lines for platform p. The class
// of the batch is that of its most dangerous line; verdicts are in the
// order of cmds. A batch with an invalid line is refused whole.
func Classify(p Platform, cmds []string) (Class, []Verdict, error) {
	if len(cmds) == 0 {
		return 0, nil, &InvalidError{0, "no command"}
	}
	if len(cmds) > MaxCommands {
		return 0, nil, &InvalidError{0, "more than " + strconv.Itoa(MaxCommands) + " commands"}
	}
	verdicts := make([]Verdict, len(cmds))
	batch := ReadOnly
	scripted, stranger := false, false
	for i, c := range cmds {
		if problem := invalid(c); problem != "" {
			return 0, nil, &InvalidError{i + 1, problem}
		}
		class, reason := classifyLine(p, c)
		// After an alias or a sub-mode the guard does not model (tclsh,
		// bash, an EEM applet…), a line it does not recognise may be
		// anything; on Linux, any line (an alias or a function may take
		// the name of an inspection command).
		if scripted && class != Hard && (reason == ReasonUnknownCommand || p == Linux) {
			class, reason = Hard, ReasonScripted
		}
		// A line whose command word the guard does not know may define a
		// word in a syntax it does not model: a later unknown word is not
		// trusted either.
		if w := netCommandWord(p, c); w != "" && !knownNetWord(w) {
			if stranger && class != Hard {
				class, reason = Hard, ReasonScripted
			}
			stranger = true
		}
		scripted = scripted || reason == ReasonScripted
		verdicts[i] = Verdict{Line: i + 1, Class: class, Reason: reason}
		batch = max(batch, class)
	}
	return batch, verdicts, nil
}

func invalid(c string) string {
	if len(c) > MaxCommandLen {
		return "longer than " + strconv.Itoa(MaxCommandLen) + " characters"
	}
	for i := 0; i < len(c); i++ {
		if c[i] < 0x20 || c[i] > 0x7e {
			return "character outside printable ASCII"
		}
	}
	if strings.TrimSpace(c) == "" {
		return "empty command"
	}
	return ""
}

func classifyLine(p Platform, line string) (Class, Reason) {
	// We cannot tell what a line does on a CLI we do not know: a human
	// approves it in the hub, even in Go mode. A person fixes it by
	// setting the platform of the connection, on the box's page.
	if !known(p) {
		return Hard, ReasonUnknownPlatform
	}
	low := strings.ToLower(line)
	if r := hardReason(p, low); r != "" {
		return Hard, r
	}
	if p == Linux {
		return linuxClass(strings.Fields(line))
	}
	if strings.ContainsAny(low, "|;&`<>") {
		return Approval, ReasonDevicePipe
	}
	words := strings.Fields(low)
	switch p {
	case IOS, NXOS, ArubaOSSwitch, AOSCX, Comware:
		if r, known := netReadOnly(p, words); known {
			switch r {
			case "":
				return ReadOnly, ""
			case ReasonSecretShow:
				// An AI never reads a secret: a person approves it, Go
				// mode or not.
				return Hard, r
			}
			return Approval, r
		}
		if r := netApproval(words[0]); r != "" {
			return Approval, r
		}
		return Approval, ReasonUnknownCommand
	}
	return Hard, ReasonUnknownPlatform
}

// abbrev says whether word w may abbreviate v: a prefix of at least min
// characters (min 1: any prefix, used for the dangerous words so that an
// abbreviation the device would accept is never missed).
func abbrev(w, v string, min int) bool {
	return len(w) >= min && strings.HasPrefix(v, w)
}

func abbrevAny(w string, vs ...string) bool {
	for _, v := range vs {
		if abbrev(w, v, 1) {
			return true
		}
	}
	return false
}

// Hard words of the network platforms, matched by any prefix.
var netHard = []struct {
	words  []string
	reason Reason
}{
	{[]string{"reload", "reboot", "boot", "install", "boot-loader", "bootrom"}, ReasonReload},
	{[]string{"erase", "format", "delete", "squeeze", "zeroize"}, ReasonErase},
	{[]string{"tftp", "ftp", "sftp", "scp", "tftp-server"}, ReasonNetworkCopy},
}

// copyDestinations: the network and removable destinations of copy, as
// bare words that the device accepts abbreviated (ArubaOS-Switch: copy
// running-config tf 10.0.0.9 x.cfg); any prefix of one is one.
var copyDestinations = []string{"tftp", "sftp", "scp", "ftp", "http", "https", "rcp", "xmodem", "usb"}

var (
	// networkScheme: a network destination, "tftp:" or "tftp://…".
	networkScheme = regexp.MustCompile(`^(tftp|ftp|sftp|scp|http|https|rcp):`)
	// networkWord: the same as a bare word (ArubaOS: copy … tftp <ip> <file>).
	networkWord = regexp.MustCompile(`^(tftp|ftp|sftp|scp|http|https|rcp)(:|$)`)
)

// hardReason returns the reason that makes the line hard, "" if none.
func hardReason(p Platform, low string) Reason {
	if p == Linux {
		return linuxStrictHard(low)
	}
	// A CLI variable ($(v) on NX-OS) may hold any command.
	if strings.Contains(low, "$(") {
		return ReasonScripted
	}
	if outputSent(low) {
		return ReasonNetworkCopy
	}
	for _, seg := range segments(low) {
		if r := netHardSegment(seg); r != "" {
			return r
		}
	}
	return ""
}

// segments returns the parts of a network line the device, or what the
// line programs, may run as commands: each part of a chained line, and
// the content of each double-quoted string (EEM action cli command,
// tclsh exec "…"), itself cut the same way.
func segments(low string) []string {
	parts := []string{low}
	for rest := low; ; {
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i+1:], '"')
		if j < 0 {
			parts = append(parts, rest[i+1:])
			break
		}
		parts = append(parts, rest[i+1:i+1+j])
		rest = rest[i+j+2:]
	}
	var l []string
	for _, part := range parts {
		// The device may run each part of a chained line.
		l = append(l, strings.FieldsFunc(strings.ReplaceAll(part, "$(", ";"), func(r rune) bool { return strings.ContainsRune(";&`()[]", r) })...)
	}
	return l
}

// netHardSegment: the hard reason of one segment. Its command word is
// matched by any prefix; "do" runs an exec command from the
// configuration. Any later word is tried as a command too (reload in a
// script's action, boot after no), but only spelled out or abbreviated
// to 4 characters or more, so that the words of a plain line are not
// taken for one; not on show and display, which only read, nor on copy,
// whose arguments netHardWords reads.
func netHardSegment(seg string) Reason {
	words := strings.Fields(strings.NewReplacer(`"`, " ", "'", " ").Replace(seg))
	for len(words) > 1 && words[0] == "do" {
		words = words[1:]
	}
	if len(words) == 0 {
		return ""
	}
	if r := netHardWords(words); r != "" {
		return r
	}
	if r := netScripted(words); r != "" {
		return r
	}
	if r := netReplace(words); r != "" {
		return r
	}
	if transferVerb(words[0]) {
		return ReasonNetworkCopy
	}
	if abbrev(words[0], "show", 2) || abbrev(words[0], "display", 3) || abbrev(words[0], "copy", 3) {
		return ""
	}
	for i := 1; i < len(words); i++ {
		if ipClientSetting(words, i) {
			continue
		}
		if len(words[i]) >= 4 || isHardWord(words[i]) {
			if r := netHardWords(words[i:]); r != "" {
				return r
			}
		}
	}
	return ""
}

// ipClientSetting: words[i] is ftp or tftp in a client setting of that
// protocol (ip ftp username u, ip tftp source-interface x), which sends
// nothing.
func ipClientSetting(words []string, i int) bool {
	return words[i-1] == "ip" && (words[i] == "ftp" || words[i] == "tftp") && i+1 < len(words) &&
		slices.Contains([]string{"username", "password", "source-interface", "passive", "blocksize"}, words[i+1])
}

// isHardWord: w is one of the hard words spelled out.
func isHardWord(w string) bool {
	for _, h := range netHard {
		if slices.Contains(h.words, w) {
			return true
		}
	}
	return false
}

// netScriptedWords: command words that program or trigger other
// commands, matched by any prefix, except the commands of their own that
// prefix one (mac address-table).
var (
	netScriptedWords = []string{"event", "action", "kron", "scheduler", "job", "tclsh", "python", "guestshell",
		"bash", "run", "run-script", "source", "start-shell", "alias", "macro", "autonomic"}
	netScriptedNot = map[string]bool{"mac": true}
)

// netScripted returns ReasonScripted if the segment's words program or
// trigger other commands: EEM, kron, scheduler, shells and interpreters,
// aliases, macros, the archive log and rollback, and the timers that
// roll a configuration back by themselves.
func netScripted(words []string) Reason {
	w0 := words[0]
	switch {
	case !netScriptedNot[w0] && abbrevAny(w0, netScriptedWords...):
		return ReasonScripted
	case abbrev(w0, "time-period", 6):
		return ReasonScripted
	case len(words) > 1 && abbrev(w0, "archive", 2) && abbrevAny(words[1], "log", "rollback"):
		return ReasonScripted
	// NX-OS: cli alias, cli var, terminal alias.
	case len(words) > 1 && w0 == "cli" && abbrevAny(words[1], "alias", "variable"):
		return ReasonScripted
	case len(words) > 1 && abbrev(w0, "terminal", 4) && abbrev(words[1], "alias", 1):
		return ReasonScripted
	case abbrev(w0, "configure", 4):
		for _, w := range words[1:] {
			if abbrev(w, "revert", 3) || abbrev(w, "timer", 3) {
				return ReasonScripted
			}
		}
	}
	return ""
}

// netReplace returns ReasonReplaceConfig if the segment's words replace
// or roll back the running configuration: configure replace (IOS,
// NX-OS), rollback running-config (NX-OS), checkpoint rollback and
// checkpoint auto (AOS-CX), configuration replace and rollback
// configuration (Comware).
func netReplace(words []string) Reason {
	w0 := words[0]
	switch {
	case abbrev(w0, "rollback", 4):
		return ReasonReplaceConfig
	case len(words) > 1 && (abbrev(w0, "configure", 4) || abbrev(w0, "configuration", 4)) && abbrev(words[1], "replace", 1):
		return ReasonReplaceConfig
	case len(words) > 1 && abbrev(w0, "checkpoint", 4) && (abbrev(words[1], "rollback", 2) || abbrev(words[1], "auto", 2)):
		return ReasonReplaceConfig
	}
	return ""
}

// linuxSyntax: any character that makes a shell line more than one
// command of plain words (expansion, quoting, globbing, redirection,
// chaining, grouping).
const linuxSyntax = "$`\\'\"*?[]{}()<>;&|\n"

var (
	// Hard command words of Linux, by prefix of any word.
	linuxHardPrefixes = []struct {
		prefix string
		reason Reason
	}{
		{"reboot", ReasonReload}, {"poweroff", ReasonReload}, {"halt", ReasonReload}, {"shutdown", ReasonReload},
		{"init", ReasonReload}, {"telinit", ReasonReload}, {"kexec", ReasonReload},
		{"mkfs", ReasonErase}, {"mkswap", ReasonErase}, {"wipefs", ReasonErase}, {"fdisk", ReasonErase},
		{"sfdisk", ReasonErase}, {"sgdisk", ReasonErase}, {"parted", ReasonErase}, {"shred", ReasonErase},
	}
	// Exact command words of Linux that are hard.
	linuxHardCommands = map[string]Reason{
		"rm": ReasonErase, "dd": ReasonErase,
		"scp": ReasonNetworkCopy, "sftp": ReasonNetworkCopy, "ftp": ReasonNetworkCopy, "tftp": ReasonNetworkCopy,
		"rsync": ReasonNetworkCopy, "curl": ReasonNetworkCopy, "wget": ReasonNetworkCopy, "nc": ReasonNetworkCopy,
		"ncat": ReasonNetworkCopy, "netcat": ReasonNetworkCopy, "socat": ReasonNetworkCopy,
	}
	// systemctl verbs that change the system's state.
	systemctlHard = map[string]bool{
		"reboot": true, "poweroff": true, "halt": true, "kexec": true, "isolate": true, "emergency": true,
		"rescue": true, "suspend": true, "hibernate": true, "hybrid-sleep": true, "suspend-then-hibernate": true,
		"soft-reboot": true, "default": true, "switch-root": true,
	}
	// Command words that run something else, interpret a program or edit
	// a file.
	linuxShellCommands = map[string]bool{
		"sh": true, "bash": true, "dash": true, "zsh": true, "ksh": true, "ash": true, "csh": true, "tcsh": true,
		"fish": true, "busybox": true, "env": true, "xargs": true, "eval": true, "exec": true, "sudo": true,
		"su": true, "doas": true, "pkexec": true, "nohup": true, "timeout": true, "watch": true, "setsid": true,
		"chroot": true, "nice": true, "ionice": true, "stdbuf": true, "unshare": true, "nsenter": true,
		"script": true, "expect": true, "tclsh": true, "perl": true, "ruby": true, "node": true, "php": true,
		"lua": true, "awk": true, "gawk": true, "mawk": true, "nawk": true, "tee": true, "vi": true, "vim": true,
		"nvim": true, "nano": true, "emacs": true, "ed": true, "crontab": true, "at": true, "batch": true,
		"command": true, "builtin": true, "time": true, "strace": true, "gdb": true,
	}
)

// linuxStrictHard models a Linux line only if it is one simple command
// of plain words; anything else is hard (fail closed). On such a line:
// shells, interpreters, wrappers and editors as command word, the hard
// words by prefix in any word, systemctl changing the system's state,
// the sysrq trigger, network copies. This is a guard against honest
// mistakes, not a security boundary: a shell has too many ways around a
// word list.
func linuxStrictHard(low string) Reason {
	if strings.ContainsAny(low, linuxSyntax) {
		return ReasonShellSyntax
	}
	words := strings.Fields(low)
	if len(words) == 0 {
		return ""
	}
	if shellAssignment.MatchString(words[0]) {
		return ReasonShellSyntax
	}
	base := func(w string) string {
		if i := strings.LastIndexByte(w, '/'); i >= 0 && i < len(w)-1 {
			return w[i+1:]
		}
		return w
	}
	cmd := base(words[0])
	for _, w := range words {
		b := base(w)
		for _, h := range linuxHardPrefixes {
			if strings.HasPrefix(b, h.prefix) {
				return h.reason
			}
		}
		if strings.Contains(w, "sysrq") {
			return ReasonReload
		}
	}
	if cmd == "systemctl" {
		for _, w := range words[1:] {
			if systemctlHard[w] || strings.HasSuffix(w, ".target") {
				return ReasonReload
			}
		}
	}
	if r := linuxHardCommands[cmd]; r != "" {
		return r
	}
	for _, w := range words {
		if networkScheme.MatchString(w) {
			return ReasonNetworkCopy
		}
	}
	switch {
	case linuxShellCommands[cmd], strings.HasPrefix(cmd, "python"):
		return ReasonShell
	case cmd == "find":
		for _, w := range words[1:] {
			if w == "-exec" || w == "-execdir" || w == "-ok" || w == "-okdir" || w == "-delete" || strings.HasPrefix(w, "-fprint") || w == "-fls" {
				return ReasonShell
			}
		}
	case cmd == "sed":
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "-i") || strings.HasPrefix(w, "--in-place") || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "i") {
				return ReasonShell
			}
		}
	}
	return ""
}

var shellAssignment = regexp.MustCompile(`^[a-z_][a-z0-9_]*=`)

func known(p Platform) bool {
	switch p {
	case IOS, NXOS, ArubaOSSwitch, AOSCX, Comware, Linux:
		return true
	}
	return false
}

func netHardWords(words []string) Reason {
	w0 := words[0]
	for _, h := range netHard {
		if abbrevAny(w0, h.words...) {
			return h.reason
		}
	}
	if len(words) > 1 {
		if abbrev(w0, "write", 1) && abbrev(words[1], "erase", 1) {
			return ReasonErase
		}
		// write network: the running configuration to a TFTP server.
		if abbrev(w0, "write", 1) && abbrev(words[1], "network", 1) {
			return ReasonNetworkCopy
		}
		if abbrev(w0, "archive", 1) && abbrev(words[1], "upload-sw", 1) {
			return ReasonNetworkCopy
		}
		if abbrev(w0, "archive", 1) && abbrev(words[1], "download-sw", 1) {
			return ReasonReload
		}
		// Comware: startup saved-configuration (the next startup file),
		// startup bootrom-access.
		if abbrev(w0, "startup", 4) && abbrev(words[1], "saved-configuration", 1) {
			return ReasonReplaceConfig
		}
		if abbrev(w0, "startup", 4) && abbrev(words[1], "bootrom-access", 1) {
			return ReasonReload
		}
		// Comware: reset saved-configuration, reset recycle-bin.
		if abbrev(w0, "reset", 3) && abbrevAny(words[1], "saved-configuration", "recycle-bin") {
			return ReasonErase
		}
	}
	// IOS config-register; ArubaOS-Switch startup-default (the startup
	// configuration file).
	if abbrev(w0, "config-register", 8) {
		return ReasonReload
	}
	if abbrev(w0, "startup-default", 9) {
		return ReasonReplaceConfig
	}
	if abbrev(w0, "copy", 3) {
		// copy [/options] SOURCE DESTINATION…: a network word anywhere,
		// source or destination, is checked first, before any reading of
		// the line that could end it.
		var args []string
		for _, a := range words[1:] {
			if !strings.HasPrefix(a, "/") {
				args = append(args, a)
			} else if abbrev(a, "/erase", 2) {
				return ReasonErase // erases the destination file system first
			}
		}
		if slices.ContainsFunc(words[1:], remoteWord) {
			return ReasonNetworkCopy
		}
		return copyOver(args)
	}
	for _, w := range words[1:] {
		if networkScheme.MatchString(w) {
			return ReasonNetworkCopy
		}
	}
	return ""
}

// remoteWord: a word of copy that names a place off the device: a
// network or removable destination or a prefix of one (tf, s), a URL, a
// share (//host/x), an address, user@host or host:path with an address
// or a dotted name.
func remoteWord(a string) bool {
	if networkWord.MatchString(a) || abbrevAny(a, copyDestinations...) || strings.Contains(a, "://") ||
		strings.Contains(a, "@") || strings.HasPrefix(a, "//") || strings.HasPrefix(a, `\\`) {
		return true
	}
	if _, err := netip.ParseAddr(a); err == nil {
		return true
	}
	host, _, ok := strings.Cut(a, ":")
	if !ok {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return strings.Contains(host, ".")
}

// copyOver: the reason of a local copy whose destination is the saved
// configuration or a boot image; "" otherwise, saving the running
// configuration among them, recognised only in its exact forms: two
// arguments, running-config (abbreviated, or system:running-config) to
// startup-config (abbreviated, nvram:startup-config, startup-config:).
func copyOver(args []string) Reason {
	running := func(a string) bool { return abbrev(a, "running-config", 1) || a == "system:running-config" }
	startup := func(a string) bool {
		return abbrev(a, "startup-config", 4) || a == "nvram:startup-config" || a == "startup-config:"
	}
	if len(args) < 2 {
		return ""
	}
	if len(args) == 2 && running(args[0]) && (startup(args[1]) || abbrev(args[1], "startup-config", 1)) {
		return ""
	}
	for _, a := range args[1:] {
		if startup(a) {
			return ReasonReplaceConfig
		}
	}
	for _, a := range args[1:] {
		// ArubaOS-Switch, AOS-CX: an image to the primary or secondary bank.
		if abbrev(a, "primary", 3) || abbrev(a, "secondary", 3) {
			return ReasonReload
		}
	}
	return ""
}

// transferVerbs: command words that send or fetch a file, hard by
// themselves whatever their arguments, matched from 3 characters on (4
// for restore and transfer, which reset and traceroute share 3 of).
var transferVerbs = []readVerb{{word: "backup", min: 3}, {word: "restore", min: 4}, {word: "export", min: 3},
	{word: "import", min: 3}, {word: "upload", min: 3}, {word: "download", min: 3}, {word: "transfer", min: 4},
	{word: "archive", min: 3}}

func transferVerb(w string) bool {
	return slices.ContainsFunc(transferVerbs, func(v readVerb) bool { return abbrev(w, v.word, v.min) })
}

// outputSent: a network line sends its output to a file or a server
// (| redirect, | append, | tee, >, >>), whatever the destination.
func outputSent(low string) bool {
	if strings.Contains(low, ">") {
		return true
	}
	parts := strings.Split(low, "|")
	for _, part := range parts[1:] {
		if w := strings.Fields(part); len(w) > 0 && abbrevAny3(w[0], "redirect", "append", "tee") {
			return true
		}
	}
	return false
}

func abbrevAny3(w string, vs ...string) bool {
	return slices.ContainsFunc(vs, func(v string) bool { return abbrev(w, v, 3) })
}

// Approval words of the network platforms, matched by any prefix, in
// this order.
var netApprovalWords = []struct {
	words  []string
	reason Reason
}{
	{[]string{"configure", "config", "system-view", "do"}, ReasonConfigMode},
	{[]string{"write", "copy", "save", "archive"}, ReasonSaveOrCopy},
	{[]string{"clear", "reset"}, ReasonClear},
	{[]string{"debug", "undebug", "test", "send"}, ReasonDebug},
	{[]string{"enable", "disable", "login", "su", "sudo"}, ReasonPrivilege},
	{[]string{"ssh", "telnet", "connect", "rlogin", "rsh"}, ReasonPivot},
	{[]string{"more", "type", "cat"}, ReasonFileRead},
	{[]string{"terminal", "screen-length"}, ReasonTerminal},
}

func netApproval(w0 string) Reason {
	for _, a := range netApprovalWords {
		if abbrevAny(w0, a.words...) {
			return a.reason
		}
	}
	return ""
}

// readVerb is a read-only verb of a platform, accepted from min
// characters on: a length at which the device cannot read another
// command.
type readVerb struct {
	word  string
	min   int
	check func(p Platform, args []string) Reason
}

var netReadVerbs = map[Platform][]readVerb{
	IOS:           {{"show", 2, checkShow}, {"ping", 3, checkPing}, {"traceroute", 5, checkTrace}, {"dir", 3, checkDir}},
	NXOS:          {{"show", 2, checkShow}, {"ping", 3, checkPing}, {"traceroute", 5, checkTrace}, {"dir", 3, checkDir}},
	ArubaOSSwitch: {{"show", 2, checkShow}, {"ping", 3, checkPing}, {"traceroute", 5, checkTrace}},
	AOSCX:         {{"show", 2, checkShow}, {"ping", 3, checkPing}, {"traceroute", 5, checkTrace}},
	Comware:       {{"display", 3, checkShow}, {"ping", 3, checkPing}, {"tracert", 5, checkTrace}},
}

// netReadOnly: known reports that the first word is a read-only verb of
// p; the reason is then "" if the arguments keep it read-only.
func netReadOnly(p Platform, words []string) (reason Reason, known bool) {
	for _, v := range netReadVerbs[p] {
		if abbrev(words[0], v.word, v.min) {
			return v.check(p, words[1:]), true
		}
	}
	return "", false
}

var (
	// fileSystem: "flash:", "nvram:startup-config", "bootflash:x".
	fileSystem = regexp.MustCompile(`^[a-z][a-z0-9-]*:`)
	macColons  = regexp.MustCompile(`^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
	hostName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
	objectName = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]{0,63}$`)
	dirPath    = regexp.MustCompile(`^[a-z0-9._/:-]{1,128}$`)
)

func isFileSystem(w string) bool {
	if !fileSystem.MatchString(w) || macColons.MatchString(w) {
		return false
	}
	if _, err := netip.ParseAddr(w); err == nil {
		return false
	}
	if _, err := netip.ParsePrefix(w); err == nil {
		return false
	}
	return true
}

// checkShow: show (display on Comware) is read-only, except reading a
// file and the outputs that print secrets the scrubbing may not know
// (secret_show, hard: see classifyLine).
func checkShow(_ Platform, args []string) Reason {
	for _, a := range args {
		if isFileSystem(a) {
			return ReasonFileRead
		}
	}
	if len(args) == 0 {
		return ""
	}
	a0 := args[0]
	switch {
	case abbrev(a0, "file", 1):
		return ReasonFileRead
	case abbrevAny(a0, "tech-support", "diagnostic-information"):
		return ReasonSecretShow
	case configSection(args):
		return ReasonSecretShow
	case slices.ContainsFunc(secretShows, func(w string) bool { return secretWord(a0, w) }):
		return ReasonSecretShow
	case len(args) > 1 && abbrev(a0, "vtp", 2) && abbrev(args[1], "password", 1):
		return ReasonSecretShow
	case abbrev(a0, "crypto", 2) && slices.ContainsFunc(args[1:], func(w string) bool { return secretWord(w, "key") }):
		return ReasonSecretShow
	}
	for i, a := range args {
		if secretWord(a, "keychain") || secretWord(a, "keyring") || strings.HasPrefix(a, "pre-shared") {
			return ReasonSecretShow
		}
		// OSPF: the interfaces and virtual links print their authentication.
		if abbrev(a, "ospf", 2) && i <= 1 && slices.ContainsFunc(args[i+1:], func(w string) bool {
			return abbrev(w, "interface", 2) || abbrevAny(w, "virtual-links", "sham-links")
		}) {
			return ReasonSecretShow
		}
	}
	return ""
}

// secretSections: the sections of a configuration that hold secrets.
var secretSections = []string{"aaa", "snmp", "tacacs", "hwtacacs", "radius", "hsrp", "standby", "vrrp", "glbp", "key",
	"keychain", "crypto", "wireless", "wlan", "username", "local-user", "line", "user-interface", "password"}

// configSection: args show a secret section of the running or saved
// configuration (show running-config snmp, display current-configuration
// configuration radius); the whole configuration is read-only, scrubbed.
func configSection(args []string) bool {
	if len(args) < 2 || !(abbrev(args[0], "running-config", 3) || abbrev(args[0], "startup-config", 3) ||
		abbrev(args[0], "current-configuration", 2) || abbrev(args[0], "saved-configuration", 2)) {
		return false
	}
	section := args[1]
	if abbrev(section, "configuration", 4) && len(args) > 2 {
		section = args[2]
	}
	return slices.ContainsFunc(secretSections, func(v string) bool { return secretWord(section, v) })
}

// secretShows: what follows show (display) to print secrets the
// scrubbing may not know: SNMP communities and users, RADIUS and TACACS+
// keys, wireless keys, key chains, HSRP, VRRP and GLBP authentication.
var secretShows = []string{"snmp", "snmp-agent", "radius", "tacacs", "hwtacacs", "aaa", "wireless", "wlan", "key",
	"keychain", "standby", "vrrp", "glbp"}

// secretWord: w names v, abbreviated or as the start of a longer word
// (snmp-server, radius-server, tacacs+, snmpv3).
func secretWord(w, v string) bool {
	return abbrev(w, v, 1) || strings.HasPrefix(w, v)
}

func validHost(w string) bool {
	if _, err := netip.ParseAddr(w); err == nil {
		return true
	}
	return len(w) <= 253 && hostName.MatchString(w)
}

func validCount(w string) bool {
	n, err := strconv.Atoi(w)
	return err == nil && n >= 1 && n <= 10
}

func validName(w string) bool { return objectName.MatchString(w) }

// Options of ping and traceroute per platform: keyword and its value.
var (
	pingOptions = map[Platform]map[string]func(string) bool{
		IOS:           {"repeat": validCount, "source": validName, "vrf": validName},
		NXOS:          {"count": validCount, "source": validName, "vrf": validName},
		ArubaOSSwitch: {"repetitions": validCount, "source": validName},
		AOSCX:         {"repetitions": validCount, "source": validName, "vrf": validName},
		Comware:       {"-c": validCount, "-a": validName, "-vpn-instance": validName},
	}
	traceOptions = map[Platform]map[string]func(string) bool{
		IOS:     {"vrf": validName},
		NXOS:    {"vrf": validName},
		AOSCX:   {"vrf": validName},
		Comware: {"-vpn-instance": validName},
	}
)

func checkPing(p Platform, args []string) Reason {
	if p == IOS && len(args) > 0 && (args[0] == "ip" || args[0] == "ipv6") {
		args = args[1:]
	}
	return checkTarget(args, pingOptions[p])
}

func checkTrace(p Platform, args []string) Reason {
	return checkTarget(args, traceOptions[p])
}

// checkTarget: exactly one address or host name, and only the given
// options, each with a valid value. Without arguments the device asks
// questions (extended ping).
func checkTarget(args []string, options map[string]func(string) bool) Reason {
	if len(args) == 0 {
		return ReasonInteractive
	}
	hosts := 0
	for i := 0; i < len(args); i++ {
		if valid, ok := options[args[i]]; ok {
			if i+1 == len(args) || !valid(args[i+1]) {
				return ReasonArguments
			}
			i++
			continue
		}
		if !validHost(args[i]) {
			return ReasonArguments
		}
		hosts++
	}
	if hosts != 1 {
		return ReasonArguments
	}
	return ""
}

func checkDir(_ Platform, args []string) Reason {
	if len(args) == 0 || len(args) == 1 && dirPath.MatchString(args[0]) {
		return ""
	}
	return ReasonArguments
}

var (
	linuxUnit  = regexp.MustCompile(`^[A-Za-z0-9@_][A-Za-z0-9@._-]{0,127}$`)
	linuxExact = map[string]bool{
		"uptime": true, "uname -a": true, "hostname": true, "ss -tuln": true, "df -h": true, "free -m": true,
	}
	linuxIP = regexp.MustCompile(`^ip( -br)? (a|addr|link|route|neigh)( show)?$`)
)

// linuxReadOnly matches the exact read-only forms of Linux, on the words
// as typed (Linux is case-sensitive).
func linuxReadOnly(words []string) bool {
	line := strings.Join(words, " ")
	if linuxExact[line] || linuxIP.MatchString(line) {
		return true
	}
	args := words[1:]
	switch words[0] {
	case "ping":
		return len(args) == 3 && args[0] == "-c" && validCount(args[1]) && validHost(args[2])
	case "traceroute":
		return len(args) == 1 && validHost(args[0])
	case "systemctl":
		return len(args) == 3 && args[0] == "status" && linuxUnit.MatchString(args[1]) && args[2] == "--no-pager"
	case "journalctl":
		if len(args) == 5 && args[0] == "-n" && args[2] == "-u" && linuxUnit.MatchString(args[3]) && args[4] == "--no-pager" {
			n, err := strconv.Atoi(args[1])
			return err == nil && n >= 1 && n <= 500
		}
	}
	return false
}

// linuxClass classifies a Linux line linuxStrictHard let through, on the
// words as typed: the exact read-only forms; a line that defines a word
// or changes the shell (hard, and so is every line after it: see
// Classify); an inspection command (approval) whose options are all
// listed and whose arguments name no refused path; anything else hard.
func linuxClass(words []string) (Class, Reason) {
	if linuxReadOnly(words) {
		return ReadOnly, ""
	}
	if linuxDefinitions[words[0]] {
		return Hard, ReasonScripted
	}
	cmd, ok := linuxCommand(words[0])
	if !ok {
		return Hard, ReasonNotInspection
	}
	c, ok := linuxInspection[cmd]
	if !ok || slices.ContainsFunc(words[1:], refusedPath) {
		return Hard, ReasonNotInspection
	}
	args := words[1:]
	if c.verbs != nil {
		if len(args) == 0 || !slices.Contains(c.verbs, args[0]) {
			return Hard, ReasonNotInspection
		}
		args = args[1:]
	}
	positional, ok := c.options.parse(args)
	// Words that are not options only where the entry says which.
	if !ok || c.paths == noPaths && c.check == nil && len(positional) > 0 ||
		c.check != nil && !c.check(words[1:], positional) || !c.paths.accepts(args, positional) {
		return Hard, ReasonNotInspection
	}
	if c.reason == "" {
		return Approval, ReasonArguments
	}
	return Approval, c.reason
}

// linuxDefinitions: shell builtins that define a word (alias, function),
// run a file in the shell, or change how the shell finds or runs a
// command.
var linuxDefinitions = map[string]bool{
	"alias": true, "unalias": true, "function": true, "source": true, ".": true, "export": true, "hash": true,
	"enable": true, "declare": true, "typeset": true, "readonly": true, "local": true, "set": true, "shopt": true,
	"trap": true, "bind": true, "unset": true, "complete": true,
}

// linuxCommand returns the command word's name: a bare word, or a path
// in a system binary directory (./cat or /tmp/cat may be anything).
func linuxCommand(w string) (string, bool) {
	dir, base := path.Split(w)
	switch dir {
	case "", "/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/", "/usr/local/bin/", "/usr/local/sbin/":
		return base, base != ""
	}
	return "", false
}

// refusedPath: a word that names, or may name, a file holding a secret:
// /etc/shadow, /etc/gshadow, /etc/sudoers*, /root, any .ssh directory,
// the box's and the hub's own files (/var/lib/relais, /etc/relais), a
// process's files under /proc/PID (environ, root, cwd…), a private key's
// usual name (id_*, *.pem, *.key); and any path that climbs (..) or
// starts from a home (~). The value of --name=value is read too. A
// symbolic link elsewhere is not seen.
func refusedPath(w string) bool {
	if _, v, ok := strings.Cut(w, "="); ok {
		w = v
	}
	if strings.HasPrefix(w, "~") {
		return true
	}
	segs := strings.Split(w, "/")
	for _, s := range segs {
		if s == ".." || s == ".ssh" {
			return true
		}
	}
	base := segs[len(segs)-1]
	if strings.HasPrefix(base, "id_") || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
		return true
	}
	if !strings.HasPrefix(w, "/") {
		return false
	}
	clean := path.Clean(w)
	for _, p := range []string{"/etc/shadow", "/etc/gshadow", "/etc/sudoers"} {
		if strings.HasPrefix(clean, p) {
			return true
		}
	}
	for _, p := range []string{"/root", "/var/lib/relais", "/etc/relais"} {
		if clean == p || strings.HasPrefix(clean, p+"/") {
			return true
		}
	}
	if p := strings.Split(clean, "/"); len(p) > 3 && p[1] == "proc" {
		if _, err := strconv.Atoi(p[2]); err == nil || p[2] == "self" || p[2] == "thread-self" {
			return true
		}
	}
	return false
}

// linuxOptions lists the options an inspection command accepts: short
// letters without a value (flags) and with one (valued: -n 5, -n5), long
// names in full (true: with a value, --name=v or --name v). Anything else
// starting with a dash, an abbreviated long option, "-" and "--" among
// them, is refused.
type linuxOptions struct {
	flags, valued string
	long          map[string]bool
}

// parse returns the words of args that are not options nor their
// values; ok false on an option not listed.
func (o linuxOptions) parse(args []string) (positional []string, ok bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "--"):
			name, _, withValue := strings.Cut(a[2:], "=")
			valued, listed := o.long[name]
			if !listed || withValue && !valued {
				return nil, false
			}
			if valued && !withValue {
				if i+1 == len(args) {
					return nil, false
				}
				i++
			}
		case strings.HasPrefix(a, "-"):
			if len(a) == 1 {
				return nil, false
			}
			for j := 1; j < len(a); j++ {
				c := a[j]
				if strings.IndexByte(o.flags, c) >= 0 {
					continue
				}
				if strings.IndexByte(o.valued, c) < 0 {
					return nil, false
				}
				if j == len(a)-1 {
					if i+1 == len(args) {
						return nil, false
					}
					i++
				}
				break
			}
		default:
			positional = append(positional, a)
		}
	}
	return positional, true
}

// pathMode: which words of an inspection command are paths.
type pathMode int

const (
	noPaths       pathMode = iota
	pathsRequired          // every word that is not an option, at least one
	pathsOptional          // every word that is not an option
	afterPattern           // grep: the first word is the pattern (unless -e), then at least one path
)

// accepts: the paths of positional are all readable, and present when
// the mode requires them (without one, the command reads the session's
// home, or waits on its input).
func (m pathMode) accepts(args, positional []string) bool {
	switch m {
	case noPaths:
		return true
	case afterPattern:
		pattern := !slices.ContainsFunc(args, func(a string) bool {
			return strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a, 'e')
		})
		if pattern && len(positional) > 0 {
			positional = positional[1:]
		}
		fallthrough
	case pathsRequired:
		if len(positional) == 0 {
			return false
		}
	}
	return !slices.ContainsFunc(positional, func(w string) bool { return !readablePath(w) })
}

// readableFiles: the only files outside /var/log an inspection command
// may read. Under /proc and /sys, files of the kernel's state, never a
// process's (its root, cwd or file descriptors reach any file); under
// /etc, files that hold no secret: the system's name and version, the
// host names and resolvers, the time zone. /tmp is not readable: a link
// there cannot be checked.
var readableFiles = []string{"/proc/meminfo", "/proc/loadavg", "/proc/cpuinfo", "/proc/uptime", "/proc/stat",
	"/proc/version", "/proc/mounts", "/proc/net/dev", "/proc/net/route", "/proc/net/arp",
	"/etc/os-release", "/etc/hostname", "/etc/hosts", "/etc/resolv.conf", "/etc/timezone", "/etc/issue"}

// sysNetFile: /sys/class/net/<name>/{operstate,speed,carrier,address,mtu}.
var sysNetFile = regexp.MustCompile(`^/sys/class/net/[A-Za-z0-9_][A-Za-z0-9_.:@-]{0,14}/(operstate|speed|carrier|address|mtu)$`)

// readablePath: w is one of readableFiles, a network interface's state,
// or /var/log or a path under it, absolute and clean, without a part
// starting with a dot and not refused (refusedPath). The content of the
// logs is scrubbed like any output. A symbolic link under /var/log is
// not resolved: it may lead elsewhere.
func readablePath(w string) bool {
	if !strings.HasPrefix(w, "/") || path.Clean(w) != w || refusedPath(w) {
		return false
	}
	if slices.Contains(readableFiles, w) || sysNetFile.MatchString(w) {
		return true
	}
	if w != "/var/log" && !strings.HasPrefix(w, "/var/log/") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(w[1:], "/"), func(part string) bool { return strings.HasPrefix(part, ".") })
}

// inspection is a Linux command a line may run without a person in the
// hub: its verbs (the first argument must be one; no option before it),
// its options, which of its words are paths, and a check of the whole
// (args: every word after the command; positional: those that are not
// options, after the verb). Without paths nor check, a word that is not
// an option is refused.
type inspection struct {
	reason  Reason // "" for ReasonArguments
	verbs   []string
	options linuxOptions
	paths   pathMode
	check   func(args, positional []string) bool
}

// linuxInspection: the only Linux commands that run without a person in
// the hub (approval class: Go mode runs them). Kept short on purpose:
// each reads the machine's state and writes nothing with the options
// listed; when in doubt a command is left out (find, sed, sort, less,
// base64, printenv, lsof, netstat, podman…), and so is every command that
// changes something.
var linuxInspection = map[string]inspection{
	// Files.
	"cat":  {reason: ReasonFileRead, paths: pathsRequired, options: linuxOptions{flags: "nAbEsTv"}},
	"head": {reason: ReasonFileRead, paths: pathsRequired, options: linuxOptions{valued: "nc", long: map[string]bool{"lines": true, "bytes": true}}},
	"tail": {reason: ReasonFileRead, paths: pathsRequired, options: linuxOptions{valued: "nc", long: map[string]bool{"lines": true, "bytes": true}}},
	// grep: no -r (a whole tree, secrets included), no -f (patterns from a file).
	"grep": {reason: ReasonFileRead, paths: afterPattern, options: linuxOptions{flags: "ivnclwxEFoHhs", valued: "mABCe",
		long: map[string]bool{"ignore-case": false, "invert-match": false, "line-number": false, "count": false, "max-count": true}}},
	"ls":    {paths: pathsRequired, options: linuxOptions{flags: "laAhtrSdi1FR"}},
	"stat":  {paths: pathsRequired},
	"wc":    {paths: pathsRequired, options: linuxOptions{flags: "lwcm"}},
	"du":    {paths: pathsRequired, options: linuxOptions{flags: "shac", valued: "d", long: map[string]bool{"max-depth": true}}},
	"df":    {paths: pathsOptional, options: linuxOptions{flags: "hiTPl"}},
	"lsblk": {options: linuxOptions{flags: "fap"}},
	// System.
	"uptime": {options: linuxOptions{flags: "ps"}},
	"uname":  {options: linuxOptions{flags: "arsnmvopi"}},
	"id":     {options: linuxOptions{flags: "ugGn"}},
	"who":    {},
	"whoami": {},
	"free":   {options: linuxOptions{flags: "hmgkbtw"}},
	// ps: exact forms only; never BSD words (ps e, ps auxe print the
	// processes' environments).
	"ps":    {options: linuxOptions{flags: "efF", valued: "op"}, check: psForm},
	"nproc": {},
	// hostname and date set what they show when given a value.
	"hostname": {options: linuxOptions{flags: "IifsdA"}},
	"date":     {options: linuxOptions{flags: "uR"}, check: func(_, p []string) bool { return len(p) == 0 || len(p) == 1 && strings.HasPrefix(p[0], "+") }},
	// Network.
	"ip": {verbs: ipObjects, check: func(_, p []string) bool { return len(p) == 0 || slices.Contains(ipReadVerbs, p[0]) }},
	"ss": {options: linuxOptions{flags: "tuanlps46xwHeimo"}},
	"ping": {options: linuxOptions{flags: "46nq", valued: "cWwI"}, check: func(a, p []string) bool {
		return len(p) == 1 && validHost(p[0]) && pingBounded(a)
	}},
	"traceroute": {options: linuxOptions{flags: "n46IT", valued: "wqm"}, check: oneHost},
	"dig":        {check: digQuery},
	"nslookup":   {check: func(_, p []string) bool { return len(p) >= 1 && len(p) <= 2 && !slices.ContainsFunc(p, notHost) }},
	// Services and logs.
	"journalctl": {options: linuxOptions{flags: "krxa", valued: "unpo", long: map[string]bool{"no-pager": false,
		"unit": true, "lines": true, "priority": true, "since": true, "until": true, "reverse": false, "dmesg": false,
		"output": true, "boot": false}}},
	// systemctl: units only.
	"systemctl": {verbs: systemctlRead, options: linuxOptions{flags: "la", valued: "n",
		long: map[string]bool{"no-pager": false, "full": false, "all": false, "failed": false, "lines": true, "type": true, "state": true}},
		check: func(_, p []string) bool {
			return !slices.ContainsFunc(p, func(u string) bool { return !linuxUnit.MatchString(u) })
		}},
	// docker: ps without words, logs of one container.
	"docker": {verbs: []string{"ps", "logs"}, options: linuxOptions{flags: "aqt", valued: "n",
		long: map[string]bool{"all": false, "no-trunc": false, "tail": true, "timestamps": false, "since": true, "until": true}},
		check: func(a, p []string) bool {
			return a[0] == "ps" && len(p) == 0 || a[0] == "logs" && len(p) == 1 && validName(p[0])
		}},
}

// psColumns: the columns ps -eo may print (environ is not one).
var psColumns = []string{"pid", "ppid", "user", "uid", "pcpu", "%cpu", "pmem", "%mem", "rss", "vsz", "stat", "start",
	"lstart", "etime", "time", "tty", "comm", "args", "cmd", "nlwp", "pri", "ni"}

// psForm: ps -ef, ps -eF, ps -eo COLUMNS, ps -p PID.
func psForm(a, _ []string) bool {
	switch {
	case len(a) == 1:
		return a[0] == "-ef" || a[0] == "-eF"
	case len(a) == 2 && a[0] == "-eo":
		return !slices.ContainsFunc(strings.Split(a[1], ","), func(c string) bool { return !slices.Contains(psColumns, c) })
	case len(a) == 2 && a[0] == "-p":
		n, err := strconv.Atoi(a[1])
		return err == nil && n > 0
	}
	return false
}

func notHost(w string) bool { return !validHost(w) }

// digQuery: dig [@server] name [type], each word a host, an @host or a
// record type.
func digQuery(a, p []string) bool {
	if len(p) < 1 || len(p) > 3 || len(a) != len(p) {
		return false
	}
	return !slices.ContainsFunc(p, func(w string) bool {
		s, at := strings.CutPrefix(w, "@")
		return !validHost(s) && (at || !dnsType.MatchString(w))
	})
}

var dnsType = regexp.MustCompile(`^(A|AAAA|MX|NS|TXT|SOA|CNAME|PTR|SRV|CAA|ANY)$`)

var (
	systemctlRead = []string{"status", "is-active", "is-enabled", "is-failed", "is-system-running", "list-units",
		"list-unit-files", "list-timers", "list-sockets", "list-dependencies", "show", "cat"}
	ipObjects = []string{"a", "addr", "address", "l", "link", "r", "ro", "route", "n", "neigh", "neighbor",
		"neighbour", "ru", "rule", "maddr", "mroute"}
	ipReadVerbs = []string{"show", "list", "ls", "lst", "get"}
)

// oneHost: exactly one address or host name.
func oneHost(_, positional []string) bool { return len(positional) == 1 && validHost(positional[0]) }

// pingBounded: a count of 1 to 100 echoes (-c N or -cN).
func pingBounded(args []string) bool {
	for i, a := range args {
		v, ok := strings.CutPrefix(a, "-c")
		if !ok {
			continue
		}
		if v == "" && i+1 < len(args) {
			v = args[i+1]
		}
		n, err := strconv.Atoi(v)
		return err == nil && n >= 1 && n <= 100
	}
	return false
}
