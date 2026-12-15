// Package screenproto is the contract between the hub and relais-screen,
// the neighbour container that renders the web screen of a device: a
// Chromium per session, without network (network_mode: none), whose every
// request goes back to the hub and from there, as a tcp stream, to the
// box of the session.
//
// The two only talk through two Unix sockets on a shared volume:
//
//   - screen.sock: relais-screen listens, the hub connects. One connection
//     is one session: a JSON Request line, a JSON Response line, then the
//     raw RFB stream of the screen until either end closes.
//     A relais-screen that announces FeatureControl also takes, on another
//     connection, the control channel of a running session (control.go).
//   - proxy.sock: the hub listens. Each connection starts with the token
//     line of a session (TokenLine), then carries HTTP proxy traffic
//     (plain requests and CONNECT) for that session's box only.
//
// See docs/web-screen-hub.md.
package screenproto

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Ops-Lorva/relais/internal/agentproto"
)

// Environment variables read by both ends.
const (
	// EnvSocket: path of screen.sock (DefaultSocket).
	EnvSocket = "RELAIS_SCREEN_SOCKET"
	// EnvProxy: path of proxy.sock (DefaultProxy).
	EnvProxy = "RELAIS_SCREEN_PROXY"
	// EnvMax: number of simultaneous screens of relais-screen (DefaultMax).
	EnvMax = "RELAIS_SCREEN_MAX"
)

// Default paths, on the volume shared by the two containers.
const (
	DefaultDir    = "/run/relais-screen"
	DefaultSocket = DefaultDir + "/screen.sock"
	DefaultProxy  = DefaultDir + "/proxy.sock"
)

// SocketGID is the group of both sockets (0660): the hub's group. The
// session accounts of relais-screen are never in it.
const SocketGID = 10001

// DefaultMax and MaxMax bound the number of simultaneous screens.
const (
	DefaultMax = 4
	MaxMax     = 64
)

// TokenBytes is the size of a session token before hex encoding.
const TokenBytes = 32

// MaxLine bounds a request or response line, in bytes.
const MaxLine = 4096

// Refusal reasons of relais-screen, in Response.Error.
const (
	// ReasonBusy: every session slot is taken.
	ReasonBusy = "busy"
	// ReasonInvalid: unreadable request, refused address or bad token.
	ReasonInvalid = "invalid request"
	// ReasonUnavailable: the browser or the X server is missing.
	ReasonUnavailable = "browser unavailable"
	// ReasonStart: the screen could not be started.
	ReasonStart = "start failed"
)

// Request is the first line sent by the hub on screen.sock.
type Request struct {
	// URL: page to open, canonical form of agentproto.CibleWeb.
	URL string `json:"url"`
	// Width, Height: screen size in pixels, brought within bounds by
	// agentproto.TailleWeb.
	Width  int `json:"width"`
	Height int `json:"height"`
	// Token: the session's token (NewToken), which relais-screen puts at
	// the head of each of its connections to proxy.sock.
	Token string `json:"token,omitempty"`
	// Control: instead of a new screen, the token of a running session
	// whose control channel this connection opens (FeatureControl); the
	// other fields are then empty.
	Control string `json:"control,omitempty"`
	// LongURL: with Control, the hub takes addresses up to MaxLongURL
	// (FeatureLongURL). An older relais-screen ignores it.
	LongURL bool `json:"long_url,omitempty"`
}

// Response is the line returned by relais-screen before the RFB stream.
type Response struct {
	// Error: empty if the screen is ready, otherwise one of the Reason*.
	Error string `json:"error,omitempty"`
	// Features: what this relais-screen serves beyond the screen
	// (FeatureControl); none for an older one.
	Features []string `json:"features,omitempty"`
}

var (
	errLineTooLong = errors.New("screenproto: line too long")
	errBadToken    = errors.New("screenproto: bad token")
)

// NewToken returns a random session token: TokenBytes, lowercase hex.
func NewToken() (string, error) {
	b := make([]byte, TokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ValidToken says whether s has the form of a token from NewToken.
func ValidToken(s string) bool {
	if len(s) != 2*TokenBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// TokenLine is the line that opens a connection to proxy.sock.
func TokenLine(token string) string { return token + "\n" }

// ReadTokenLine reads the token line of a proxy.sock connection; what
// follows stays in r.
func ReadTokenLine(r *bufio.Reader) (string, error) {
	line, err := readLine(r, 2*TokenBytes+1)
	if err != nil {
		return "", err
	}
	if !ValidToken(string(line)) {
		return "", errBadToken
	}
	return string(line), nil
}

// WriteRequest writes d as one line.
func WriteRequest(w io.Writer, d Request) error { return writeLine(w, d) }

// ReadRequest reads and checks a request: canonical literal address,
// valid token; the size is brought within bounds. A control request only
// carries a valid token.
func ReadRequest(r *bufio.Reader) (Request, error) {
	var d Request
	line, err := readLine(r, MaxLine)
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(line, &d); err != nil {
		return d, err
	}
	if d.Control != "" {
		if !ValidToken(d.Control) || d != (Request{Control: d.Control, LongURL: d.LongURL}) {
			return d, errBadToken
		}
		return d, nil
	}
	if d.LongURL {
		return d, errors.New("screenproto: long_url without control")
	}
	if c, ok := agentproto.CibleWeb(d.URL); !ok || c != d.URL {
		return d, fmt.Errorf("screenproto: refused address %q", d.URL)
	}
	if !ValidToken(d.Token) {
		return d, errBadToken
	}
	d.Width, d.Height = agentproto.TailleWeb(d.Width, d.Height)
	return d, nil
}

// WriteResponse writes the response line; reason is empty when the screen
// is ready.
func WriteResponse(w io.Writer, reason string) error {
	return writeLine(w, Response{Error: reason})
}

// WriteReady writes the response line of a ready screen, announcing
// features.
func WriteReady(w io.Writer, features ...string) error {
	return writeLine(w, Response{Features: features})
}

// ReadResponse reads the response line: nil when the screen is ready,
// otherwise an error whose text is the reason. The RFB stream follows in r.
func ReadResponse(r *bufio.Reader) error {
	_, err := ReadReady(r)
	return err
}

// ReadReady is ReadResponse that also returns the features announced by
// relais-screen.
func ReadReady(r *bufio.Reader) ([]string, error) {
	line, err := readLine(r, MaxLine)
	if err != nil {
		return nil, err
	}
	var rep Response
	if err := json.Unmarshal(line, &rep); err != nil {
		return nil, err
	}
	if rep.Error != "" {
		return nil, errors.New(rep.Error)
	}
	return rep.Features, nil
}

// ParseMax reads RELAIS_SCREEN_MAX: empty gives DefaultMax, otherwise 1
// to MaxMax.
func ParseMax(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return DefaultMax, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxMax {
		return 0, fmt.Errorf("%s: %q is not a number from 1 to %d", EnvMax, s, MaxMax)
	}
	return n, nil
}

func writeLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// readLine reads up to '\n' (excluded), at most max bytes.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		frag, err := r.ReadSlice('\n')
		line = append(line, frag...)
		if len(line) > max+1 {
			return nil, errLineTooLong
		}
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}
