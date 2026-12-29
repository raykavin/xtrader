package exness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Subprotocol is the WebSocket subprotocol of the streams, as the client of
// the documentation asks it.
const Subprotocol = "exness-ws-protocol"

// The streams of an account.
const (
	StreamTicks  = pathWSTicks
	StreamEvents = pathWSEvents
)

// The kinds of the messages of the events stream.
const (
	EventTradingSnapshot = "trading_state_snapshot"
	EventTransaction     = "transaction_event"
	EventAccountState    = "account_state_event"
	EventInstrument      = "instrument_event"
)

// maxMessage bounds a message read from a stream.
const maxMessage = 4 << 20

// Tick is a quote of the ticks stream.
type Tick struct {
	Instrument string    `json:"instrument"`
	Bid        float64   `json:"bid"`
	Ask        float64   `json:"ask"`
	Time       time.Time `json:"timestamp"`
}

// TransactionPayload is what a transaction changed: only the entities it
// created or changed.
type TransactionPayload struct {
	Orders       []Order       `json:"orders,omitempty"`
	Positions    []Position    `json:"positions,omitempty"`
	Deals        []Deal        `json:"deals,omitempty"`
	AccountState *AccountState `json:"account_state,omitempty"`
}

// Event is a message of the events stream: Payload decoded by its type (a
// snapshot into Snapshot, a transaction into Transaction, an account state
// into AccountState).
type Event struct {
	Type            string          `json:"event_type"`
	OperationID     string          `json:"operation_id,omitempty"`
	ClientRequestID *string         `json:"client_request_id,omitempty"`
	Status          string          `json:"status,omitempty"`
	ErrorCode       int             `json:"error_code,omitempty"`
	ErrorMessage    string          `json:"error_message,omitempty"`
	Description     string          `json:"description,omitempty"`
	EventTime       string          `json:"event_time,omitempty"`
	Payload         json.RawMessage `json:"payload,omitempty"`

	Snapshot     *Snapshot           `json:"-"`
	Transaction  *TransactionPayload `json:"-"`
	AccountState *AccountState       `json:"-"`
}

// RequestID returns the idempotency key of the request of the event, "" for
// none.
func (e Event) RequestID() string {
	if e.ClientRequestID == nil {
		return ""
	}
	return *e.ClientRequestID
}

// StreamState is the state of a stream: connected or not, why, and the
// reconnections done. Fatal tells a refusal of the credentials, not retried.
type StreamState struct {
	Stream     string
	Connected  bool
	Err        error
	Fatal      bool
	Reconnects int
}

// StreamHandler receives the messages and the states of a stream, called in
// the goroutine reading it: they must not block.
type StreamHandler struct {
	OnTick  func(Tick)
	OnEvent func(Event)
	OnState func(StreamState)
}

// StreamOptions tunes a stream.
type StreamOptions struct {
	// PingEvery checks the connection, 20 s for zero.
	PingEvery time.Duration
	// Backoff is the wait before the reconnection n (from 1), nil for 1 s
	// doubled up to 30 s.
	Backoff func(n int) time.Duration
	// LastTicks asks the latest tick of each instrument on subscribing.
	LastTicks bool
}

// dial opens a signed stream: the handshake a signed GET of the exact path of
// the stream. A refusal of the API is an APIError.
func (c *Client) dial(ctx context.Context, template string) (*websocket.Conn, error) {
	address, path, err := c.WSURL(ctx, template)
	if err != nil {
		return nil, err
	}
	headers, err := c.opts.Signer.Sign("GET", path, nil, "", c.opts.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	for name, value := range headers {
		header[name] = []string{value}
	}
	header.Set("User-Agent", c.opts.UserAgent)
	client := *c.http
	client.Timeout = 0 // a stream outlives the timeout of the requests
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, address, &websocket.DialOptions{
		HTTPClient:      &client,
		HTTPHeader:      header,
		Subprotocols:    []string{Subprotocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			return nil, parseError("GET "+template, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		var netErr interface{ Timeout() bool }
		if errors.As(err, &netErr) || strings.Contains(err.Error(), "dial") {
			c.invalidate()
		}
		return nil, fmt.Errorf("exness: the stream %s: %w", template, err)
	}
	conn.SetReadLimit(maxMessage)
	return conn, nil
}

// subscription is a command of subscription of a stream.
type subscription struct {
	ID        string         `json:"id"`
	Subscribe map[string]any `json:"subscribe"`
}

// RunTicks keeps the ticks of instruments flowing to the handler until ctx
// ends, reconnecting with a backoff; a refusal of the credentials stops it,
// its error returned.
func (c *Client) RunTicks(ctx context.Context, instruments []string, handler StreamHandler, opts StreamOptions) error {
	subscribe := map[string]any{"event": "ticks", "instruments": instruments}
	if opts.LastTicks {
		subscribe["send-last-ticks-on-subscribe"] = true
	}
	return c.run(ctx, StreamTicks, []subscription{{ID: "xt-ticks", Subscribe: subscribe}}, handler, opts)
}

// RunEvents keeps the events of the account flowing to the handler: the
// transactions (a trading_state_snapshot first, the baseline after every
// connection) and the account state (every 2 s, also a heartbeat).
func (c *Client) RunEvents(ctx context.Context, handler StreamHandler, opts StreamOptions) error {
	return c.run(ctx, StreamEvents, []subscription{
		{ID: "xt-transactions", Subscribe: map[string]any{"event": "transactions"}},
		{ID: "xt-account-state", Subscribe: map[string]any{"event": "account_state"}},
	}, handler, opts)
}

func (c *Client) run(ctx context.Context, template string, subscriptions []subscription, handler StreamHandler,
	opts StreamOptions) error {
	if opts.PingEvery <= 0 {
		opts.PingEvery = 20 * time.Second
	}
	if opts.Backoff == nil {
		opts.Backoff = func(n int) time.Duration {
			wait := time.Second << min(n-1, 5)
			return min(wait, 30*time.Second)
		}
	}
	state := func(s StreamState) {
		s.Stream = template
		if handler.OnState != nil {
			handler.OnState(s)
		}
	}
	for attempt := 0; ; attempt++ {
		err := c.session(ctx, template, subscriptions, handler, opts, func() {
			state(StreamState{Connected: true, Reconnects: attempt})
		})
		if ctx.Err() != nil {
			state(StreamState{Err: ctx.Err(), Reconnects: attempt})
			return ctx.Err()
		}
		apiErr, isAPI := AsAPIError(err)
		fatal := isAPI && apiErr.Auth()
		state(StreamState{Err: err, Fatal: fatal, Reconnects: attempt})
		if fatal {
			return err
		}
		wait := opts.Backoff(attempt + 1)
		if isAPI && apiErr.RateLimited() {
			wait = max(wait, 30*time.Second)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// session is one connection of a stream: dialed, subscribed, read until it
// fails or ctx ends.
func (c *Client) session(ctx context.Context, template string, subscriptions []subscription, handler StreamHandler,
	opts StreamOptions, connected func()) error {
	conn, err := c.dial(ctx, template)
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	for _, sub := range subscriptions {
		data, err := json.Marshal(sub)
		if err != nil {
			return err
		}
		if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
			return fmt.Errorf("exness: the subscription of %s: %w", template, err)
		}
	}
	connected()

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var pingErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // the connection checked: a ping answered, or the session ends
		defer wg.Done()
		ticker := time.NewTicker(opts.PingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-ticker.C:
				pingCtx, stop := context.WithTimeout(sessionCtx, 10*time.Second)
				err := conn.Ping(pingCtx)
				stop()
				if err != nil && sessionCtx.Err() == nil {
					pingErr = fmt.Errorf("exness: the stream %s didn't answer a ping: %w", template, err)
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()
	defer wg.Wait()
	defer cancel()
	for {
		kind, data, err := conn.Read(sessionCtx)
		if err != nil {
			if pingErr != nil {
				return pingErr
			}
			return fmt.Errorf("exness: the stream %s: %w", template, err)
		}
		if kind != websocket.MessageText {
			continue
		}
		if err := dispatch(template, data, handler); err != nil {
			return err
		}
	}
}

// wsError is an error message of a stream.
type wsError struct {
	ID           string `json:"id"`
	Code         *int   `json:"code"`
	ErrorMessage string `json:"error_message"`
	Description  string `json:"description"`
}

// dispatch decodes a message: a tick, an event, or an error of the stream (a
// refused subscription ends the session, the credentials fatal).
func dispatch(template string, data []byte, handler StreamHandler) error {
	var probe struct {
		EventType  string `json:"event_type"`
		Instrument string `json:"instrument"`
		Code       *int   `json:"code"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil // not JSON: ignored
	}
	switch {
	case probe.Code != nil && probe.EventType == "":
		var e wsError
		_ = json.Unmarshal(data, &e)
		status := http.StatusBadRequest
		switch *e.Code {
		case CodeInvalidAPIKey, CodeInvalidSignature:
			status = http.StatusUnauthorized
		case CodePermissionDenied:
			status = http.StatusForbidden
		}
		return &APIError{Status: status, Code: *e.Code, Name: e.ErrorMessage, Description: e.Description,
			Operation: "stream " + template + " " + e.ID}
	case probe.EventType != "":
		var event Event
		if err := json.Unmarshal(data, &event); err != nil {
			return nil
		}
		switch event.Type {
		case EventTradingSnapshot:
			var snapshot Snapshot
			if json.Unmarshal(event.Payload, &snapshot) == nil {
				event.Snapshot = &snapshot
			}
		case EventTransaction:
			var payload TransactionPayload
			if len(event.Payload) > 0 && json.Unmarshal(event.Payload, &payload) == nil {
				event.Transaction = &payload
			}
		case EventAccountState:
			var payload struct {
				AccountState AccountState `json:"account_state"`
			}
			if json.Unmarshal(event.Payload, &payload) == nil {
				event.AccountState = &payload.AccountState
			}
		}
		if handler.OnEvent != nil {
			handler.OnEvent(event)
		}
	case probe.Instrument != "":
		var tick Tick
		if err := json.Unmarshal(data, &tick); err == nil && handler.OnTick != nil {
			handler.OnTick(tick)
		}
	}
	return nil // an acknowledgement of a subscription, or unknown: ignored
}
