package screenhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// maxCDPMessage bounds a message of the browser; a larger one ends the
// channel (a page cannot make the browser send one: results are asked
// for by value only where they are short).
const maxCDPMessage = 8 << 20

// errCDPClosed: the browser's channel is closed.
var errCDPClosed = errors.New("screenhost: browser channel closed")

// cdpMessage is a message of the browser's DevTools protocol: the reply
// to a call (ID) or an event (Method).
type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// cdp speaks the DevTools protocol of a browser started with
// --remote-debugging-pipe: NUL-terminated JSON messages, written to its
// descriptor 3, read from its descriptor 4. Only relais-screen holds both
// pipes: neither a page nor another session reaches them.
type cdp struct {
	wmu sync.Mutex
	w   io.WriteCloser

	mu     sync.Mutex
	next   int64
	calls  map[int64]chan cdpMessage
	closed bool
	// events receives the events in order; closed with the channel.
	events chan cdpMessage
	done   chan struct{}
}

func newCDP(w io.WriteCloser, r io.ReadCloser) *cdp {
	c := &cdp{w: w, calls: map[int64]chan cdpMessage{}, events: make(chan cdpMessage, 256), done: make(chan struct{})}
	go c.read(r)
	return c
}

// read dispatches the browser's messages until its pipe ends.
func (c *cdp) read(r io.ReadCloser) {
	defer r.Close()
	defer c.close()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		b, err := readNUL(br, maxCDPMessage)
		if err != nil {
			return
		}
		var m cdpMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.calls[m.ID]
			delete(c.calls, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		if m.Method != "" {
			select {
			case c.events <- m:
			case <-c.done:
				return
			}
		}
	}
}

// readNUL reads up to the next NUL (excluded), at most max bytes.
func readNUL(r *bufio.Reader, max int) ([]byte, error) {
	var b []byte
	for {
		frag, err := r.ReadSlice(0)
		b = append(b, frag...)
		if len(b) > max+1 {
			return nil, errors.New("screenhost: browser message too long")
		}
		if err == nil {
			return b[:len(b)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// call sends method to the browser (session: a page's, empty for the
// browser) and decodes its result into result when not nil.
func (c *cdp) call(ctx context.Context, session, method string, params, result any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errCDPClosed
	}
	c.next++
	id := c.next
	ch := make(chan cdpMessage, 1)
	c.calls[id] = ch
	c.mu.Unlock()
	if params == nil {
		params = struct{}{}
	}
	b, err := json.Marshal(struct {
		ID        int64  `json:"id"`
		Method    string `json:"method"`
		SessionID string `json:"sessionId,omitempty"`
		Params    any    `json:"params"`
	}{id, method, session, params})
	if err != nil {
		return err
	}
	c.wmu.Lock()
	_, err = c.w.Write(append(b, 0))
	c.wmu.Unlock()
	clear(b)
	if err != nil {
		c.close()
		return errCDPClosed
	}
	select {
	case m := <-ch:
		if m.Error != nil {
			return errors.New("screenhost: " + method + ": " + m.Error.Message)
		}
		if result != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, result)
		}
		return nil
	case <-c.done:
		return errCDPClosed
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// close ends the channel: pending calls fail, the browser's pipe is
// closed.
func (c *cdp) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.done)
	c.mu.Unlock()
	c.w.Close()
}
