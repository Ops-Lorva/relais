package cliguard

import (
	"fmt"
	"net/netip"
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
	ReasonSecretShow     Reason = "secret_show"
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
	scripted := false
	for i, c := range cmds {
		if problem := invalid(c); problem != "" {
			return 0, nil, &InvalidError{i + 1, problem}
		}
		class, reason := classifyLine(p, c)
		// After an alias or a sub-mode the guard does not model (tclsh,
		// bash, an EEM applet…), a line it does not recognise may be
		// anything.
		if scripted && reason == ReasonUnknownCommand {
			class, reason = Hard, ReasonScripted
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
	if strings.ContainsAny(low, "|;&`<>") || strings.Contains(low, "$(") {
		return Approval, ReasonDevicePipe
	}
	words := strings.Fields(low)
	switch p {
	case Linux:
		if ok, r := linuxReadOnly(strings.Fields(line)); ok {
			return ReadOnly, ""
		} else if r != "" {
			return Approval, r
		}
		if r := linuxApproval[words[0]]; r != "" {
			return Approval, r
		}
		return Approval, ReasonUnknownCommand
	case IOS, NXOS, ArubaOSSwitch, AOSCX, Comware:
		if r, known := netReadOnly(p, words); known {
			if r == "" {
				return ReadOnly, ""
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
	{[]string{"reload", "reboot", "boot", "install"}, ReasonReload},
	{[]string{"erase", "format", "delete", "squeeze", "zeroize"}, ReasonErase},
	{[]string{"tftp", "ftp", "sftp", "scp"}, ReasonNetworkCopy},
}

// copyDestinations: the network and removable destinations of copy, as
// bare words that the device accepts abbreviated (ArubaOS-Switch: copy
// running-config tf 10.0.0.9 x.cfg); any prefix of one is one.
var copyDestinations = []string{"tftp", "sftp", "scp", "ftp", "http", "https", "xmodem", "usb"}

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
	if abbrev(words[0], "show", 2) || abbrev(words[0], "display", 3) || abbrev(words[0], "copy", 3) {
		return ""
	}
	for i := 1; i < len(words); i++ {
		if len(words[i]) >= 4 || isHardWord(words[i]) {
			if r := netHardWords(words[i:]); r != "" {
				return r
			}
		}
	}
	return ""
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
	case abbrev(w0, "configure", 4):
		for _, w := range words[1:] {
			if abbrev(w, "revert", 3) || abbrev(w, "timer", 3) {
				return ReasonScripted
			}
		}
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
		"source": true, ".": true, "command": true, "builtin": true, "time": true, "strace": true, "gdb": true,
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
		// Comware: reset saved-configuration, reset recycle-bin.
		if abbrev(w0, "reset", 3) && abbrevAny(words[1], "saved-configuration", "recycle-bin") {
			return ReasonErase
		}
	}
	if abbrev(w0, "copy", 3) {
		// copy [/options] SOURCE DESTINATION…: a network source is a
		// download (approval), a network word anywhere after it an upload.
		var args []string
		for _, a := range words[1:] {
			if !strings.HasPrefix(a, "/") {
				args = append(args, a)
			} else if abbrev(a, "/erase", 2) {
				return ReasonErase // erases the destination file system first
			}
		}
		for i := 1; i < len(args); i++ {
			if networkWord.MatchString(args[i]) || abbrevAny(args[i], copyDestinations...) {
				return ReasonNetworkCopy
			}
		}
		return ""
	}
	for _, w := range words[1:] {
		if networkScheme.MatchString(w) {
			return ReasonNetworkCopy
		}
	}
	return ""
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

var linuxApproval = map[string]Reason{
	"sudo": ReasonPrivilege, "su": ReasonPrivilege, "doas": ReasonPrivilege, "pkexec": ReasonPrivilege,
	"ssh": ReasonPivot, "telnet": ReasonPivot,
	"cat": ReasonFileRead, "more": ReasonFileRead, "less": ReasonFileRead, "head": ReasonFileRead,
	"tail": ReasonFileRead, "tac": ReasonFileRead, "xxd": ReasonFileRead, "od": ReasonFileRead,
	"strings": ReasonFileRead, "base64": ReasonFileRead, "hexdump": ReasonFileRead,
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
// file and the outputs that print secrets the scrubbing may not know.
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
// as typed (Linux is case-sensitive). Not ok with a reason: a read-only
// verb whose arguments are outside the form.
func linuxReadOnly(words []string) (ok bool, reason Reason) {
	line := strings.Join(words, " ")
	if linuxExact[line] || linuxIP.MatchString(line) {
		return true, ""
	}
	args := words[1:]
	switch words[0] {
	case "ping":
		if len(args) == 3 && args[0] == "-c" && validCount(args[1]) && validHost(args[2]) {
			return true, ""
		}
		return false, ReasonArguments
	case "traceroute":
		if len(args) == 1 && validHost(args[0]) {
			return true, ""
		}
		return false, ReasonArguments
	case "systemctl":
		if len(args) == 0 || args[0] != "status" {
			return false, ""
		}
		if len(args) == 3 && linuxUnit.MatchString(args[1]) && args[2] == "--no-pager" {
			return true, ""
		}
		return false, ReasonArguments
	case "journalctl":
		if len(args) == 5 && args[0] == "-n" && args[2] == "-u" && linuxUnit.MatchString(args[3]) && args[4] == "--no-pager" {
			if n, err := strconv.Atoi(args[1]); err == nil && n >= 1 && n <= 500 {
				return true, ""
			}
		}
		return false, ReasonArguments
	}
	return false, ""
}
