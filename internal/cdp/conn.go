package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Conn is a CDP connection to the browser endpoint. Page-level commands are sent
// over the same socket using flattened sessions (Target.attachToTarget{flatten:true}).
type Conn struct {
	ws      *wsConn
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan response
	closed  chan struct{}
	err     error

	subMu  sync.RWMutex
	subs   map[int]func(Event)
	nextSb int
}

// Event is a CDP event (a message without an id).
type Event struct {
	Method    string
	SessionID string
	Params    json.RawMessage
}

// Subscribe registers fn for every event; call the returned func to unsubscribe.
// fn runs on the read goroutine, so it must not block or call Call.
func (c *Conn) Subscribe(fn func(Event)) func() {
	c.subMu.Lock()
	defer c.subMu.Unlock()
	if c.subs == nil {
		c.subs = map[int]func(Event){}
	}
	c.nextSb++
	id := c.nextSb
	c.subs[id] = fn
	return func() {
		c.subMu.Lock()
		delete(c.subs, id)
		c.subMu.Unlock()
	}
}

type request struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type response struct {
	ID        int64           `json:"id"`
	Result    json.RawMessage `json:"result"`
	Error     *Error          `json:"error"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
}

// Error is a protocol error returned by the browser.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data"`
}

func (e *Error) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("cdp %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("cdp %d: %s", e.Code, e.Message)
}

// Dial opens a CDP connection. timeout covers the handshake, which can wait on
// Edge's "allow remote debugging" consent prompt in attach mode.
func Dial(wsURL string, timeout time.Duration) (*Conn, error) {
	ws, err := wsDial(wsURL, timeout)
	if err != nil {
		return nil, err
	}
	c := &Conn{ws: ws, pending: map[int64]chan response{}, closed: make(chan struct{})}
	go c.readLoop()
	return c, nil
}

func (c *Conn) readLoop() {
	defer close(c.closed)
	for {
		data, err := c.ws.ReadMessage()
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var r response
		if json.Unmarshal(data, &r) != nil {
			continue
		}
		if r.ID == 0 {
			if r.Method != "" {
				ev := Event{Method: r.Method, SessionID: r.SessionID, Params: r.Params}
				c.subMu.RLock()
				for _, fn := range c.subs {
					fn(ev)
				}
				c.subMu.RUnlock()
			}
			continue
		}
		c.mu.Lock()
		ch := c.pending[r.ID]
		delete(c.pending, r.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- r
		}
	}
}

// Call sends method with params on sessionID ("" = browser) and decodes the result into out (may be nil).
func (c *Conn) Call(ctx context.Context, sessionID, method string, params, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan response, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return fmt.Errorf("connection closed: %w", c.err)
	}
	c.pending[id] = ch
	c.mu.Unlock()

	b, err := json.Marshal(request{ID: id, Method: method, Params: params, SessionID: sessionID})
	if err != nil {
		return err
	}
	if err := c.ws.WriteText(b); err != nil {
		return err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return fmt.Errorf("%s: connection closed", method)
		}
		if r.Error != nil {
			return fmt.Errorf("%s: %w", method, r.Error)
		}
		if out != nil && len(r.Result) > 0 {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}

// Done is closed when the connection drops.
func (c *Conn) Done() <-chan struct{} { return c.closed }

// Close detaches from the browser. It never closes Edge or its tabs.
func (c *Conn) Close() error { return c.ws.Close() }
