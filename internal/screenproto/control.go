package screenproto

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"unicode/utf8"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// FeatureControl: relais-screen serves the control channel of its
// sessions. The hub opens it on a second connection to screen.sock whose
// request only carries the session's token (Request.Control); the answer
// is a Response line, then JSON lines both ways until either end closes:
// Command from the hub, Event from relais-screen. The channel ends with
// the session.
const FeatureControl = "control"

// FeatureLongURL: relais-screen gives the addresses up to MaxLongURL
// (State.Cut beyond) to a hub that asks for it (Request.LongURL), so that
// the hub masks a typed password before cutting the address to MaxURL
// itself. A hub that does not ask gets MaxURL at most, as before.
const FeatureLongURL = "long-url"

// FeatureAuth: relais-screen reports the HTTP authentication (Basic,
// Digest) the page in front asks for (State.Auth, State.Realm) and answers
// it with a credential the hub sends (OpAuth); the browser's own sign-in
// box stays meanwhile.
const FeatureAuth = "http-auth"

// FeatureAuthRelease: relais-screen takes OpRelease. A hub sends it only
// to one that announces it: an older relais-screen ends the channel on an
// unknown command.
const FeatureAuthRelease = "auth-release"

// Bounds of the control channel.
const (
	// MaxControlLine bounds a Command line, in bytes.
	MaxControlLine = 16 << 10
	// MaxEventLine bounds an Event line: an address of MaxLongURL whose
	// JSON escapes each byte (\u0026 for &) fits.
	MaxEventLine = 64 << 10
	// MaxLongURL bounds the address of a page given to a hub that asked
	// for long addresses (FeatureLongURL).
	MaxLongURL = 8 << 10
	// MaxURL bounds the address of a page, as agentproto.CibleWeb does for
	// an opening.
	MaxURL = 2048
	// MaxSecret bounds a user name or a password to fill.
	MaxSecret = 1024
	// MaxRealm bounds the realm of an HTTP authentication, in bytes.
	MaxRealm = 256
)

// Operations of a Command.
const (
	OpBack     = "back"
	OpForward  = "forward"
	OpReload   = "reload"
	OpStop     = "stop"
	OpNavigate = "navigate"
	// OpFill types User and Password into the login form of the page in
	// front, only if its origin is still Origin.
	OpFill = "fill"
	// OpAuth answers the HTTP authentication the page in front asks for
	// with User and Password, only if its origin is Origin: the page is
	// asked again, its next challenge of Origin gets them, once.
	OpAuth = "auth"
	// OpRelease gives the HTTP authentication of Origin the page in front
	// waits on to the browser's own sign-in box at once
	// (FeatureAuthRelease).
	OpRelease = "auth-release"
)

// Command is a line of the hub on the control channel.
type Command struct {
	Op string `json:"op"`
	// URL: OpNavigate, canonical form of agentproto.CibleWeb.
	URL string `json:"url,omitempty"`
	// Origin: OpFill, OpAuth, OpRelease. User, Password: OpFill, OpAuth.
	// Password never goes anywhere
	// but into the page.
	Origin   string `json:"origin,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// State is what the address bar of the screen shows: the page in front.
type State struct {
	// URL: the address of the page, cut to MaxURL, or to MaxLongURL for a
	// hub that asked for long addresses.
	URL string `json:"url"`
	// Cut: URL was cut.
	Cut bool `json:"cut,omitempty"`
	// Back, Forward: its history allows them.
	Back    bool `json:"back,omitempty"`
	Forward bool `json:"forward,omitempty"`
	// Loading: the page is loading (stop applies).
	Loading bool `json:"loading,omitempty"`
	// Unverified: https page whose certificate the browser could not
	// verify (accepted all the same, see screenhost).
	Unverified bool `json:"unverified,omitempty"`
	// Auth, Realm: the origin and the realm (cut to MaxRealm) of the HTTP
	// authentication the page asks for (FeatureAuth); empty when none.
	Auth  string `json:"auth,omitempty"`
	Realm string `json:"realm,omitempty"`
}

// Results of an OpFill or an OpAuth, in Event.Fill.
const (
	// FillDone: the fields were typed; the credential awaits the challenge.
	FillDone = "done"
	// FillOrigin: the page in front is no longer of the origin asked, or
	// no longer asks for an authentication of it.
	FillOrigin = "origin"
	// FillNoField: no field to type into.
	FillNoField = "nofield"
)

// Event is a line of relais-screen on the control channel: a new state,
// or the result of the last OpFill.
type Event struct {
	State *State `json:"state,omitempty"`
	Fill  string `json:"fill,omitempty"`
}

var errCommand = errors.New("screenproto: bad command")

// WriteCommand writes c as one line.
func WriteCommand(w io.Writer, c Command) error { return writeLine(w, c) }

// ReadCommand reads and checks a command: known operation, only its
// fields, an address as an opening takes it, an origin of a literal
// address.
func ReadCommand(r *bufio.Reader) (Command, error) {
	var c Command
	line, err := readLine(r, MaxControlLine)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(line, &c); err != nil {
		return c, err
	}
	return c, c.check()
}

func (c Command) check() error {
	switch c.Op {
	case OpBack, OpForward, OpReload, OpStop:
		if c != (Command{Op: c.Op}) {
			return errCommand
		}
	case OpNavigate:
		if v, ok := agentproto.CibleWeb(c.URL); !ok || v != c.URL || c != (Command{Op: c.Op, URL: c.URL}) {
			return fmt.Errorf("screenproto: refused address %q", c.URL)
		}
	case OpFill, OpAuth:
		if c.URL != "" || c.Password == "" || len(c.Password) > MaxSecret || len(c.User) > MaxSecret ||
			!utf8.ValidString(c.User) || !utf8.ValidString(c.Password) {
			return errCommand
		}
		if c.Origin == "" || Origin(c.Origin+"/") != c.Origin {
			return errCommand
		}
		if v, ok := agentproto.CibleWeb(c.Origin); !ok || Origin(v) != c.Origin {
			return errCommand
		}
	case OpRelease:
		if c != (Command{Op: c.Op, Origin: c.Origin}) || c.Origin == "" || Origin(c.Origin+"/") != c.Origin {
			return errCommand
		}
	default:
		return errCommand
	}
	return nil
}

// WriteEvent writes e as one line.
func WriteEvent(w io.Writer, e Event) error { return writeLine(w, e) }

// ReadEvent reads and checks an event.
func ReadEvent(r *bufio.Reader) (Event, error) {
	var e Event
	line, err := readLine(r, MaxEventLine)
	if err != nil {
		return e, err
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return e, err
	}
	switch {
	case e.State != nil && e.Fill == "":
		if len(e.State.URL) > MaxLongURL || !utf8.ValidString(e.State.URL) ||
			e.State.Auth != "" && Origin(e.State.Auth+"/") != e.State.Auth ||
			e.State.Auth == "" && e.State.Realm != "" || len(e.State.Realm) > MaxRealm || !utf8.ValidString(e.State.Realm) {
			return e, errors.New("screenproto: bad state")
		}
	case e.State == nil && (e.Fill == FillDone || e.Fill == FillOrigin || e.Fill == FillNoField):
	default:
		return e, errors.New("screenproto: bad event")
	}
	return e, nil
}

// Origin returns the origin of an http or https address as a page of it
// sees it (scheme://host[:port], default port left out); empty for any
// other address, or one with user information.
func Origin(address string) string {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	host := u.Host
	if p := u.Port(); u.Scheme == "http" && p == "80" || u.Scheme == "https" && p == "443" {
		host = host[:len(host)-len(p)-1]
	}
	return u.Scheme + "://" + host
}
