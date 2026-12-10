package aide

// Exported entry point for the hub (MCP step 3): the hub drives a
// device's command line itself, over a TCP stream through the box, with
// the identification, prompt and pagination logic of the scripts. The
// agent does not call it; nothing of the agent's behaviour changes.

import (
	"errors"
	"io"
	"net"
	"regexp"
	"strings"
	"time"
)

var (
	// ErrPasswordPrompt: the device asked for a password during a command;
	// the hub never answers one outside Login. The session is then out of
	// step: close it.
	ErrPasswordPrompt = errors.New("cli: password prompt during a command")
	// ErrConfirmPrompt: the device asked for a confirmation and no answer
	// was left. The session is then out of step: close it.
	ErrConfirmPrompt = errors.New("cli: confirmation prompt without an answer")
	// ErrTimeout: the prompt did not come back in time.
	ErrTimeout = errors.New("cli: timeout waiting for the prompt")
)

var (
	cliPassword = regexp.MustCompile(`(?i)(password|passphrase|passcode) *: *$`)
	cliConfirm  = regexp.MustCompile(`(?i)(\[confirm\]|\[y(es)?/n(o)?\]|\(y(es)?/n(o)?\)|\? *$)`)
	// Learned prompts: Cisco-like "host#", "host(config-if)#"; Comware
	// "<host>", "[host-GigabitEthernet1/0/1]".
	promptCisco   = regexp.MustCompile(`^([^\s()<>\[\]#]+)(\([^)]*\))?[>#]$`)
	promptComware = regexp.MustCompile(`^[<\[]([^\s<>\[\]]+)[>\]]$`)
)

// CLI is a session to a device's command line, one command at a time.
type CLI struct {
	s      *session
	prompt *regexp.Regexp
}

// Output is what a command printed, cleaned (ANSI sequences, carriage
// returns, control characters removed), without the echo of the command
// nor the final prompt, the secrets of Login and Mask masked. Answered:
// how many of Run's answers were sent to confirmations.
type Output struct {
	Lines     []string
	Truncated bool
	Answered  int
}

// NewCLI opens a CLI over t: kind "ssh" (a shell already authenticated)
// or "console".
func NewCLI(kind string, t io.ReadWriteCloser) *CLI {
	return &CLI{s: nouvelleSession(kind, t)}
}

// NewTelnetCLI opens a CLI over a TCP connection to a telnet port. tap,
// if not nil, receives what the device sends, without the telnet
// commands (to record the session).
func NewTelnetCLI(c net.Conn, tap func([]byte)) *CLI {
	var t io.ReadWriteCloser = nouveauTelnet(c)
	if tap != nil {
		t = &tappedTelnet{telnet: t.(*telnet), tap: tap}
	}
	return &CLI{s: nouvelleSession("telnet", t)}
}

// tappedTelnet hands the decoded data to tap.
type tappedTelnet struct {
	*telnet
	tap func([]byte)
}

func (t *tappedTelnet) Read(b []byte) (int, error) {
	n, err := t.telnet.Read(b)
	if n > 0 {
		t.tap(b[:n])
	}
	return n, err
}

// Login identifies the session with ident (USER, PASS, ENABLE) up to the
// privileged prompt: Username:, Password:, >, enable. The only phase in
// which secrets are sent; their echo is masked. A refused or missing
// credential: ErrIdentifiantRefuse.
func (c *CLI) Login(ident map[string]string, timeout time.Duration) error {
	c.s.cmd.Lock()
	defer c.s.cmd.Unlock()
	return c.s.login(ident, timeout)
}

// LearnPrompt sends an empty line and reads until generic (nil:
// MotifInvite) recognises the prompt, then keeps the exact prompt: the
// following commands end only on it (in any configuration mode), not on
// a line of output that merely looks like a prompt. Returns the prompt.
func (c *CLI) LearnPrompt(generic *regexp.Regexp, timeout time.Duration) (string, error) {
	if generic == nil {
		generic = regexp.MustCompile(MotifInvite)
	}
	c.s.cmd.Lock()
	defer c.s.cmd.Unlock()
	if err := c.s.envoyer(""); err != nil {
		return "", err
	}
	last := ""
	if _, err := c.s.lireJusque([]*regexp.Regexp{generic}, timeout, func(l string) {
		if l = strings.TrimSpace(l); l != "" {
			last = l
		}
	}); err != nil {
		if errors.Is(err, errDelai) {
			return "", ErrTimeout
		}
		return "", err
	}
	c.prompt = promptPattern(last)
	return last, nil
}

// promptPattern turns a learned prompt into the pattern that recognises
// it, in any mode of the same device.
func promptPattern(p string) *regexp.Regexp {
	if m := promptComware.FindStringSubmatch(p); m != nil {
		return regexp.MustCompile(`^[<\[]` + regexp.QuoteMeta(m[1]) + `(-[^>\]]*)?[>\]] *$`)
	}
	if m := promptCisco.FindStringSubmatch(p); m != nil {
		return regexp.MustCompile(`^` + regexp.QuoteMeta(m[1]) + `(\([^)]*\))?[>#] *$`)
	}
	return regexp.MustCompile(`^` + regexp.QuoteMeta(p) + ` *$`)
}

// Mask adds a value to mask in the output (SNMP community, a line of a
// key…), besides the secrets of Login.
func (c *CLI) Mask(v string) {
	c.s.cmd.Lock()
	defer c.s.cmd.Unlock()
	c.s.garderSecret(v)
}

// Run sends one command line and reads its output up to the prompt.
// A confirmation ([confirm], [yes/no], a question ending with "?") takes
// the next of answers, in order (Output.Answered counts them); none left:
// ErrConfirmPrompt. A password prompt is never answered:
// ErrPasswordPrompt. Beyond maxBytes the lines are dropped and
// Truncated set, the reading going on up to the prompt so that the
// session stays in step. The prompt counts only as the line in progress
// (a real prompt is never followed by a line ending): a complete line
// that looks like it, even followed by a silence, is output.
func (c *CLI) Run(cmd string, answers []string, timeout time.Duration, maxBytes int) (Output, error) {
	if c.prompt == nil {
		return Output{}, errors.New("cli: LearnPrompt first")
	}
	if strings.ContainsAny(cmd, "\r\n") {
		return Output{}, errors.New("cli: one line per command")
	}
	c.s.cmd.Lock()
	defer c.s.cmd.Unlock()
	// What is left from before (a second prompt) is not this command's.
	if b, _ := c.s.prendre(); len(b) > 0 {
		c.s.ecran(b, func(string) {})
	}
	c.s.ligne = c.s.ligne[:0]
	if err := c.s.envoyer(cmd); err != nil {
		return Output{}, err
	}
	var out Output
	size, echo := 0, true
	var lastAdded bool
	var lastAt time.Time
	collect := func(l string) {
		l = strings.TrimSuffix(l, "\n")
		lastAt, lastAdded = time.Now(), false
		if echo {
			echo = false
			if strings.HasSuffix(l, cmd) {
				return
			}
		}
		if out.Truncated || size+len(l) > maxBytes {
			out.Truncated = true
			return
		}
		out.Lines = append(out.Lines, l)
		size += len(l) + 1
		lastAdded = true
	}
	limit := time.Now().Add(timeout)
	motifs := []*regexp.Regexp{c.prompt, cliPassword, cliConfirm}
	for {
		k, err := c.s.lireJusque(motifs, time.Until(limit), collect)
		if err != nil {
			if errors.Is(err, errDelai) {
				return out, ErrTimeout
			}
			return out, err
		}
		switch k {
		case 0:
			// Recognised on a complete line, after a silence: output.
			if time.Since(lastAt) >= calme/2 {
				continue
			}
			if lastAdded && len(out.Lines) > 0 {
				out.Lines = out.Lines[:len(out.Lines)-1]
			}
			return out, nil
		case 1:
			return out, ErrPasswordPrompt
		default:
			if len(answers) == 0 {
				return out, ErrConfirmPrompt
			}
			if err := c.s.envoyer(answers[0]); err != nil {
				return out, err
			}
			answers = answers[1:]
			out.Answered++
		}
	}
}

// Close closes the session's transport.
func (c *CLI) Close() error {
	c.s.fermer()
	return nil
}
