package aide

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// scriptedDevice plays an IOS-like device already logged in, prompt
// "sw1#", answering commands from a table; a few commands have a
// behaviour of their own.
func scriptedDevice(rw io.ReadWriter, outputs map[string]string, got chan<- string) {
	r := &lecteurLignes{r: bufio.NewReader(rw)}
	w := func(s string) { io.WriteString(rw, s) }
	w("Banner line\r\nsw1#")
	for {
		l, err := r.lire()
		if err != nil {
			return
		}
		if got != nil {
			got <- l
		}
		w(l + "\r\n")
		switch l {
		case "exit":
			return
		case "ask-pass":
			w("Password: ")
			continue
		case "reload":
			w("Proceed with reload? [confirm]")
			a, err := r.lire()
			if err != nil {
				return
			}
			if got != nil {
				got <- a
			}
			w(a + "\r\nreloading after " + a + "\r\n")
		case "copy run start":
			w("Destination filename [startup-config]? ")
			a, err := r.lire()
			if err != nil {
				return
			}
			if got != nil {
				got <- a
			}
			w(a + "\r\n[OK]\r\n")
		case "fake-prompt":
			w("line1\r\nother#\r\n")
			time.Sleep(3 * calme)
			w("line2\r\nsw1(config)#\r\n")
			time.Sleep(3 * calme)
			w("line3\r\n")
		case "big":
			for i := range 200 {
				w(fmt.Sprintf("row %03d of the big output\r\n", i))
			}
		default:
			w(outputs[l])
		}
		w("sw1#")
	}
}

func cliOn(t *testing.T, outputs map[string]string) (*CLI, chan string) {
	t.Helper()
	a, b := net.Pipe()
	got := make(chan string, 100)
	go func() {
		scriptedDevice(b, outputs, got)
		b.Close()
	}()
	c := NewCLI("ssh", a)
	t.Cleanup(func() { c.Close() })
	if p, err := c.LearnPrompt(nil, 5*time.Second); err != nil || p != "sw1#" {
		t.Fatalf("LearnPrompt = %q, %v", p, err)
	}
	return c, got
}

func TestCLIRun(t *testing.T) {
	c, _ := cliOn(t, map[string]string{"show clock": "12:00:00.000 UTC Thu Dec 10 2026\r\n", "show version": "IOS 17\r\nUptime 3 days\r\n"})
	out, err := c.Run("show clock", nil, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"12:00:00.000 UTC Thu Dec 10 2026"}) || out.Truncated {
		t.Fatalf("show clock: %+v %v", out, err)
	}
	out, err = c.Run("show version", nil, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"IOS 17", "Uptime 3 days"}) {
		t.Fatalf("show version: %+v %v", out, err)
	}
}

// TestCLIFakePrompt: a line that looks like a prompt, followed by a
// silence, does not end the output; the learned prompt does, in any mode.
func TestCLIFakePrompt(t *testing.T) {
	c, _ := cliOn(t, nil)
	out, err := c.Run("fake-prompt", nil, 10*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"line1", "other#", "line2", "sw1(config)#", "line3"}) {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestCLIPasswordPromptStops(t *testing.T) {
	c, _ := cliOn(t, nil)
	out, err := c.Run("ask-pass", nil, 5*time.Second, 1<<16)
	if !errors.Is(err, ErrPasswordPrompt) || len(out.Lines) == 0 || out.Lines[len(out.Lines)-1] != "Password: " {
		t.Fatalf("%+v %v", out, err)
	}
	// Never answered, even with answers left.
	c, got := cliOn(t, nil)
	out, err = c.Run("ask-pass", []string{"guess"}, 5*time.Second, 1<<16)
	if !errors.Is(err, ErrPasswordPrompt) || out.Answered != 0 {
		t.Fatalf("with answers: %+v %v", out, err)
	}
	time.Sleep(3 * calme)
	for len(got) > 0 {
		if l := <-got; l == "guess" {
			t.Fatal("password prompt answered")
		}
	}
}

// TestCLIConfirm: without answers a confirmation stops; with them, they
// are sent in order.
func TestCLIConfirm(t *testing.T) {
	c, _ := cliOn(t, nil)
	if _, err := c.Run("reload", nil, 5*time.Second, 1<<16); !errors.Is(err, ErrConfirmPrompt) {
		t.Fatalf("no answers: %v", err)
	}
	c, got := cliOn(t, nil)
	out, err := c.Run("copy run start", []string{""}, 5*time.Second, 1<<16)
	if err != nil || out.Lines[len(out.Lines)-1] != "[OK]" {
		t.Fatalf("%+v %v", out, err)
	}
	if out.Answered != 1 {
		t.Fatalf("answered %d", out.Answered)
	}
	out, err = c.Run("reload", []string{"y", "show clock"}, 5*time.Second, 1<<16)
	if err != nil || !slices.Contains(out.Lines, "reloading after y") || out.Answered != 1 {
		t.Fatalf("%+v %v", out, err)
	}
	var sent []string
	for len(got) > 0 {
		sent = append(sent, <-got)
	}
	if !slices.Equal(sent, []string{"", "copy run start", "", "reload", "y"}) {
		t.Fatalf("sent %q", sent)
	}
}

// TestCLIMaxBytes: the output is cut at the limit, the session stays in
// step for the next command.
func TestCLIMaxBytes(t *testing.T) {
	c, _ := cliOn(t, map[string]string{"show clock": "noon\r\n"})
	out, err := c.Run("big", nil, 5*time.Second, 100)
	if err != nil || !out.Truncated || len(strings.Join(out.Lines, "\n")) > 100 {
		t.Fatalf("%d lines, truncated %v, %v", len(out.Lines), out.Truncated, err)
	}
	out, err = c.Run("show clock", nil, 5*time.Second, 100)
	if err != nil || !slices.Equal(out.Lines, []string{"noon"}) {
		t.Fatalf("after truncation: %+v %v", out, err)
	}
}

func TestCLITimeout(t *testing.T) {
	a, b := net.Pipe()
	go func() {
		io.WriteString(b, "sw1#")
		io.Copy(io.Discard, b)
	}()
	c := NewCLI("ssh", a)
	defer c.Close()
	if _, err := c.LearnPrompt(nil, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run("show clock", nil, 500*time.Millisecond, 100); !errors.Is(err, ErrTimeout) {
		t.Fatalf("%v", err)
	}
}

// TestCLIMask: a value given to Mask, and the login secrets, never come
// back in the output.
func TestCLIMask(t *testing.T) {
	c, _ := cliOn(t, map[string]string{"show snmp": "community s3cr3t-community\r\n"})
	c.Mask("s3cr3t-community")
	out, err := c.Run("show snmp", nil, 5*time.Second, 1<<16)
	if err != nil || !slices.Equal(out.Lines, []string{"community " + Masque}) {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := c.Run("bad\nline", nil, time.Second, 100); err == nil {
		t.Fatal("line with LF sent")
	}
}

// TestCLITelnetLogin: identification over telnet up to enable, prompt
// learned, pager command, then a paged-free output; no secret in it.
func TestCLITelnetLogin(t *testing.T) {
	f := &fauxEquipement{login: true, utilisateur: "admin", mdp: "Pa55word", enable: "En4ble"}
	conn, err := net.Dial("tcp", fauxTelnet(t, f))
	if err != nil {
		t.Fatal(err)
	}
	c := NewTelnetCLI(conn, nil)
	defer c.Close()
	if err := c.Login(map[string]string{"USER": "admin", "PASS": "Pa55word", "ENABLE": "En4ble"}, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if p, err := c.LearnPrompt(nil, 5*time.Second); err != nil || p != "Switch#" {
		t.Fatalf("prompt %q %v", p, err)
	}
	if _, err := c.Run("terminal length 0", nil, 5*time.Second, 1<<16); err != nil {
		t.Fatal(err)
	}
	out, err := c.Run("show run", nil, 5*time.Second, 1<<16)
	if err != nil || len(out.Lines) != 26 || out.Lines[0] != "ligne 1" || out.Lines[25] != "end" {
		t.Fatalf("%+v %v", out, err)
	}
	for _, l := range out.Lines {
		if strings.Contains(l, "Pa55word") || strings.Contains(l, "En4ble") {
			t.Fatalf("secret in output: %q", l)
		}
	}
}

// TestCLIPaging: without the pager command, --More-- is skipped.
func TestCLIPaging(t *testing.T) {
	f := &fauxEquipement{enable: "En4bleX"}
	a, b := net.Pipe()
	go func() {
		f.servir(b)
		b.Close()
	}()
	c := NewCLI("ssh", a)
	defer c.Close()
	if err := c.Login(map[string]string{"ENABLE": "En4bleX"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.LearnPrompt(nil, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	out, err := c.Run("show run", nil, 5*time.Second, 1<<16)
	if err != nil || len(out.Lines) != 26 || out.Lines[25] != "end" {
		t.Fatalf("%q %v", out.Lines, err)
	}
}

func TestPromptPattern(t *testing.T) {
	for _, c := range []struct {
		learned string
		match   []string
		other   []string
	}{
		{"sw1#", []string{"sw1#", "sw1>", "sw1(config)#", "sw1(config-if)# "}, []string{"other#", "xsw1#", "sw1 #", "sw1#x"}},
		{"<h3c-01>", []string{"<h3c-01>", "[h3c-01]", "[h3c-01-GigabitEthernet1/0/1]"}, []string{"<h3c-02>", "h3c-01>"}},
		{"admin@srv:~$", []string{"admin@srv:~$", "admin@srv:~$ "}, []string{"admin@srv:/tmp$", "root@srv:~#"}},
	} {
		re := promptPattern(c.learned)
		for _, m := range c.match {
			if !re.MatchString(m) {
				t.Errorf("%q: %q not matched", c.learned, m)
			}
		}
		for _, m := range c.other {
			if re.MatchString(m) {
				t.Errorf("%q: %q matched", c.learned, m)
			}
		}
	}
}
