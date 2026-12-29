// Package exnesstest is a local simulator of the Exness Trader API for the
// tests: REST and WebSocket on loopback, every request's signature verified
// with the public key of a synthetic credential, scopes, idempotency, the
// acceptance of a mutating request followed by its transaction_event, and
// failures injected (an acceptance lost, an event before it, a stream cut,
// a refusal). It never reaches Exness.
package exnesstest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/shopspring/decimal"

	"github.com/raykavin/xtrader/exchange/exness"
)

// The synthetic credential of the simulator: the public test key of RFC 8032
// (Test 1), never a real one.
const (
	APIKey     = "exnsk-synthetic-example"
	PrivateKey = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60" +
		"d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	AccountID = "123456"
)

// The scopes of the key of the simulator.
const (
	ScopeFull     = "full"
	ScopeReadOnly = "read"
	ScopeNone     = "none" // eg: a Partnership or Transfers key: no Trading
)

// Request is a request received, its signature verified.
type Request struct {
	Method         string
	Path           string
	IdempotencyKey string
	Body           []byte
}

// Instrument is an instrument of the simulator.
type Instrument struct {
	Name          string
	Digits        int
	ContractSize  string
	VolumeMin     string
	VolumeMax     string
	VolumeStep    string
	QuoteCurrency string
	TradeMode     string
}

// Server is the simulator. Its zero value isn't usable: see New.
type Server struct {
	HTTP *httptest.Server

	mu          sync.Mutex
	public      ed25519.PublicKey
	scope       string
	demo        bool
	currency    string
	now         func() time.Time
	instruments map[string]Instrument
	quotes      map[string]exness.Tick
	candles     map[string][]exness.Candle // by instrument + " " + timeframe
	spreads     map[string]float64
	balance     decimal.Decimal
	positions   map[string]*exness.Position
	orders      map[string]*exness.Order
	deals       []exness.Deal
	operations  map[string]*exness.OperationStatus
	keys        map[string]keyed
	nextID      int64
	requests    []Request
	tickConns   map[*websocket.Conn]map[string]bool
	eventConns  map[*websocket.Conn]bool
	heldEvents  []exness.Event

	// failures
	dropAck      int
	eventFirst   bool
	holdEvents   bool
	rejectNext   *exness.APIError
	discoveryErr *exness.APIError
	accessPoint  string
	otherAccount string
	streamsDown  bool
}

// keyed is an idempotency key used: the operation of its first request.
type keyed struct {
	digest      string
	operationID string
}

// New starts a simulator with the instruments XAUUSD and EURUSD, a demo
// account in USD with 10000, the full Trading scope.
func New() *Server {
	key := ed25519.NewKeyFromSeed(mustHex(PrivateKey)[:ed25519.SeedSize])
	s := &Server{
		public:     key.Public().(ed25519.PublicKey),
		scope:      ScopeFull,
		demo:       true,
		currency:   "USD",
		now:        time.Now,
		quotes:     map[string]exness.Tick{},
		candles:    map[string][]exness.Candle{},
		spreads:    map[string]float64{},
		balance:    decimal.NewFromInt(10000),
		positions:  map[string]*exness.Position{},
		orders:     map[string]*exness.Order{},
		operations: map[string]*exness.OperationStatus{},
		keys:       map[string]keyed{},
		nextID:     1000,
		tickConns:  map[*websocket.Conn]map[string]bool{},
		eventConns: map[*websocket.Conn]bool{},
		instruments: map[string]Instrument{
			"XAUUSD": {Name: "XAUUSD", Digits: 2, ContractSize: "100", VolumeMin: "0.01", VolumeMax: "200",
				VolumeStep: "0.01", QuoteCurrency: "USD", TradeMode: exness.TradeEnabled},
			"EURUSD": {Name: "EURUSD", Digits: 5, ContractSize: "100000", VolumeMin: "0.01", VolumeMax: "200",
				VolumeStep: "0.01", QuoteCurrency: "USD", TradeMode: exness.TradeEnabled},
		},
	}
	s.HTTP = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Close stops the simulator.
func (s *Server) Close() {
	s.mu.Lock()
	for conn := range s.tickConns {
		_ = conn.CloseNow()
	}
	for conn := range s.eventConns {
		_ = conn.CloseNow()
	}
	s.mu.Unlock()
	s.HTTP.Close()
}

// URL is the Gateway and, unless SetAccessPoint, the Access Point.
func (s *Server) URL() string { return s.HTTP.URL }

// Options returns the options of a client of the simulator.
func (s *Server) Options() exness.Options {
	signer, err := exness.NewSigner(APIKey, PrivateKey)
	if err != nil {
		panic(err)
	}
	return exness.Options{Gateway: s.URL(), AccountID: AccountID, Signer: signer, InsecureLoopback: true,
		Now: s.Now, Backoff: func(int) time.Duration { return time.Millisecond }}
}

// Now is the clock of the simulator.
func (s *Server) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now()
}

// SetClock replaces the clock of the simulator (and of its clients).
func (s *Server) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// SetScope sets the scope of the key: ScopeFull, ScopeReadOnly or ScopeNone.
func (s *Server) SetScope(scope string) { s.mu.Lock(); s.scope = scope; s.mu.Unlock() }

// SetDemo sets the environment of the account.
func (s *Server) SetDemo(demo bool) { s.mu.Lock(); s.demo = demo; s.mu.Unlock() }

// SetAccessPoint makes the discovery answer access (eg: another host).
func (s *Server) SetAccessPoint(access string) { s.mu.Lock(); s.accessPoint = access; s.mu.Unlock() }

// AnswerOtherAccount makes the discovery and the account answer another
// account number.
func (s *Server) AnswerOtherAccount(account string) {
	s.mu.Lock()
	s.otherAccount = account
	s.mu.Unlock()
}

// FailDiscovery makes the discovery answer err (nil to stop).
func (s *Server) FailDiscovery(err *exness.APIError) {
	s.mu.Lock()
	s.discoveryErr = err
	s.mu.Unlock()
}

// RejectNext makes the next mutating request answer err.
func (s *Server) RejectNext(err *exness.APIError) { s.mu.Lock(); s.rejectNext = err; s.mu.Unlock() }

// DropAcks makes the next n mutating requests take effect but lose their
// acceptance: the connection closed before the answer.
func (s *Server) DropAcks(n int) { s.mu.Lock(); s.dropAck = n; s.mu.Unlock() }

// EventsBeforeAck sends the transaction_event of a request before its
// acceptance.
func (s *Server) EventsBeforeAck(on bool) { s.mu.Lock(); s.eventFirst = on; s.mu.Unlock() }

// HoldEvents keeps the transaction_events until ReleaseEvents.
func (s *Server) HoldEvents(on bool) { s.mu.Lock(); s.holdEvents = on; s.mu.Unlock() }

// ReleaseEvents sends the transaction_events held.
func (s *Server) ReleaseEvents() {
	s.mu.Lock()
	held := s.heldEvents
	s.heldEvents, s.holdEvents = nil, false
	s.mu.Unlock()
	for _, event := range held {
		s.broadcast(event)
	}
}

// BlockStreams refuses the handshakes of the streams with a 503 while on (a
// transient unavailability: the clients retry).
func (s *Server) BlockStreams(on bool) { s.mu.Lock(); s.streamsDown = on; s.mu.Unlock() }

// CutStreams closes every stream connected.
func (s *Server) CutStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for conn := range s.tickConns {
		_ = conn.Close(websocket.StatusGoingAway, "cut")
	}
	for conn := range s.eventConns {
		_ = conn.Close(websocket.StatusGoingAway, "cut")
	}
}

// Streams returns the streams of ticks and of events connected.
func (s *Server) Streams() (ticks, events int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tickConns), len(s.eventConns)
}

// AddInstrument adds or replaces an instrument.
func (s *Server) AddInstrument(in Instrument) {
	s.mu.Lock()
	s.instruments[in.Name] = in
	s.mu.Unlock()
}

// SetCandles sets the bid candles of an instrument in a timeframe.
func (s *Server) SetCandles(instrument, timeframe string, candles []exness.Candle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.candles[instrument+" "+timeframe] = candles
}

// Quote sets the quote of an instrument and sends its tick to the streams
// subscribed.
func (s *Server) Quote(instrument string, bid, ask float64) {
	s.mu.Lock()
	tick := exness.Tick{Instrument: instrument, Bid: bid, Ask: ask, Time: s.now().UTC()}
	s.quotes[instrument] = tick
	var conns []*websocket.Conn
	for conn, subscribed := range s.tickConns {
		if subscribed[instrument] {
			conns = append(conns, conn)
		}
	}
	s.mu.Unlock()
	data, _ := json.Marshal(tick)
	for _, conn := range conns {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = conn.Write(ctx, websocket.MessageText, data)
		cancel()
	}
}

// Requests returns the requests received.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Mutations returns the mutating requests received.
func (s *Server) Mutations() []Request {
	var out []Request
	for _, r := range s.Requests() {
		if r.Method != "GET" {
			out = append(out, r)
		}
	}
	return out
}

// Positions returns the open positions.
func (s *Server) Positions() []exness.Position {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openPositions()
}

// Orders returns the active orders (pending and sltp).
func (s *Server) Orders() []exness.Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeOrders()
}

// OpenManual opens a position as the trader would, outside the API client:
// not owned by any agent.
func (s *Server) OpenManual(instrument, side, volume string) string {
	s.mu.Lock()
	position, orders := s.open(instrument, side, volume, "", "")
	state := s.state()
	payload, _ := json.Marshal(exness.TransactionPayload{Positions: []exness.Position{*position}, Orders: orders,
		AccountState: &state})
	event := exness.Event{Type: exness.EventTransaction, Status: exness.EventSuccess,
		EventTime: s.now().UTC().Format(time.RFC3339Nano), Payload: payload}
	s.mu.Unlock()
	s.broadcast(event)
	return position.PositionID
}

func mustHex(text string) []byte {
	out := make([]byte, len(text)/2)
	for i := range out {
		v, err := strconv.ParseUint(text[2*i:2*i+2], 16, 8)
		if err != nil {
			panic(err)
		}
		out[i] = byte(v)
	}
	return out
}

// apiError writes an error of the API.
func apiError(w http.ResponseWriter, status, code int, name, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "error_message": name, "description": description})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// verify checks the signature of a request as the API does: the six
// headers, the payload against the request, the signature.
func (s *Server) verify(r *http.Request, body []byte) (string, error) {
	data, err := base64.RawURLEncoding.DecodeString(r.Header.Get(exness.HeaderData))
	if err != nil {
		return "", fmt.Errorf("EXN-DATA not base64url")
	}
	sign, err := base64.RawURLEncoding.DecodeString(r.Header.Get(exness.HeaderSign))
	if err != nil || !ed25519.Verify(s.public, data, sign) {
		return "", fmt.Errorf("bad signature")
	}
	var payload struct {
		APIKey         string `json:"api_key"`
		IdempotencyKey string `json:"idempotency_key"`
		Timestamp      int64  `json:"timestamp"`
		SignVersion    int    `json:"sign_version"`
		Method         string `json:"method"`
		Path           string `json:"path"`
		BodyHash       string `json:"body_hash"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", fmt.Errorf("EXN-DATA not JSON")
	}
	hash := sha256.Sum256(body)
	idem, present := r.Header[http.CanonicalHeaderKey(exness.HeaderIdempotencyKey)]
	switch {
	case payload.APIKey != APIKey || r.Header.Get(exness.HeaderAPIKey) != APIKey:
		return "", fmt.Errorf("api key")
	case payload.Method != r.Method:
		return "", fmt.Errorf("method")
	case payload.Path != r.URL.RequestURI():
		return "", fmt.Errorf("signed path %q, sent %q", payload.Path, r.URL.RequestURI())
	case payload.BodyHash != base64.RawURLEncoding.EncodeToString(hash[:]):
		return "", fmt.Errorf("body hash")
	case payload.SignVersion != 1 || r.Header.Get(exness.HeaderSignVersion) != "1":
		return "", fmt.Errorf("sign version")
	case strconv.FormatInt(payload.Timestamp, 10) != r.Header.Get(exness.HeaderTimestamp):
		return "", fmt.Errorf("timestamp")
	case !present || len(idem) != 1 || idem[0] != payload.IdempotencyKey:
		return "", fmt.Errorf("idempotency header")
	case r.Method == "GET" && payload.IdempotencyKey != "":
		return "", fmt.Errorf("GET with an idempotency key")
	case r.Method != "GET" && exness.ValidateIdempotencyKey(payload.IdempotencyKey) != nil:
		return "", fmt.Errorf("mutating without a valid idempotency key")
	}
	if skew := s.now().UnixMilli() - payload.Timestamp; skew > 30000 || skew < -30000 {
		return "", fmt.Errorf("timestamp outside the window")
	}
	return payload.IdempotencyKey, nil
}

var accountPath = regexp.MustCompile(`^/v1/(configuration|market-data|trading|history|server-events)/accounts/([0-9]+)(/.*)?$`)

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key, err := s.verify(r, body)
	if err != nil {
		apiError(w, http.StatusUnauthorized, exness.CodeInvalidSignature, "AUTH_INVALID_SIGNATURE", err.Error())
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.RequestURI(), IdempotencyKey: key,
		Body: body})
	scope := s.scope
	s.mu.Unlock()
	if scope == ScopeNone {
		apiError(w, http.StatusForbidden, exness.CodePermissionDenied, "AUTH_PERMISSION_DENIED", "insufficient scope")
		return
	}
	if r.URL.Path == "/v1/trading/access-point" {
		s.discover(w, r)
		return
	}
	m := accountPath.FindStringSubmatch(r.URL.Path)
	if m == nil {
		apiError(w, http.StatusNotFound, exness.CodeRequestInvalid, "REQUEST_INVALID", "unknown path")
		return
	}
	if m[2] != AccountID {
		apiError(w, http.StatusUnauthorized, exness.CodeInvalidAPIKey, "AUTH_INVALID_API_KEY", "account not available")
		return
	}
	area, rest := m[1], m[3]
	if r.Method != "GET" && scope != ScopeFull {
		apiError(w, http.StatusForbidden, exness.CodePermissionDenied, "AUTH_PERMISSION_DENIED", "read-only key")
		return
	}
	switch {
	case area == "server-events":
		s.stream(w, r, rest)
	case r.Method == "GET":
		s.read(w, r, area, rest)
	default:
		s.mutate(w, r, rest, key, body)
	}
}

func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	failure, access, other := s.discoveryErr, s.accessPoint, s.otherAccount
	s.mu.Unlock()
	if failure != nil {
		apiError(w, failure.Status, failure.Code, failure.Name, failure.Description)
		return
	}
	if r.URL.Query().Get("account_id") != AccountID {
		apiError(w, http.StatusUnauthorized, exness.CodeInvalidAPIKey, "AUTH_INVALID_API_KEY", "account not available")
		return
	}
	if access == "" {
		access = s.URL()
	}
	account := AccountID
	if other != "" {
		account = other
	}
	writeJSON(w, http.StatusOK, exness.Discovery{AccessPoint: access, AccountID: account})
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, area, rest string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case area == "configuration" && rest == "/account":
		account := AccountID
		if s.otherAccount != "" {
			account = s.otherAccount
		}
		writeJSON(w, http.StatusOK, exness.AccountDetails{AccountID: account, StreamID: "s1", AccountType: "standard",
			CreateDate: "2026-01-01T00:00:00Z", IsDemo: s.demo, Settings: &exness.AccountSettings{
				Currency: s.currency, Leverage: "1:100", TradeMode: exness.TradeEnabled,
				AccountStatus: exness.AccountActive, ExecutionMode: "market"}})
	case area == "configuration" && rest == "/limits":
		writeJSON(w, http.StatusOK, map[string]any{"limits": map[string]any{"rest": map[string]any{
			"global_account_rate": map[string]any{"limit": 1000, "window_seconds": 1},
			"methods": []any{map[string]any{"api_operation_id": "getCandleHistory", "http_method": "GET",
				"path": "/v1/market-data/accounts/{account_id}/candles", "rate_limit": map[string]any{"limit": 100,
					"window_seconds": 1}, "limits": map[string]any{"max_candles_per_request": 1000}}}}}})
	case area == "configuration" && rest == "/instruments":
		names := make([]string, 0, len(s.instruments))
		for name := range s.instruments {
			names = append(names, name)
		}
		sort.Strings(names)
		writeJSON(w, http.StatusOK, map[string]any{"instruments": names})
	case area == "configuration" && strings.HasPrefix(rest, "/instruments/") && strings.HasSuffix(rest, "/conditions"):
		name, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(rest, "/instruments/"), "/conditions"))
		in, ok := s.instruments[name]
		if !ok {
			apiError(w, http.StatusNotFound, exness.CodeInstrumentNotFound, "MARKET_INSTRUMENT_NOT_FOUND", name)
			return
		}
		writeJSON(w, http.StatusOK, exness.Conditions{Instrument: in.Name, PointDigits: in.Digits,
			ContractSize: &in.ContractSize, VolumeMin: &in.VolumeMin, VolumeMax: &in.VolumeMax,
			VolumeStep: &in.VolumeStep, QuoteCurrency: in.QuoteCurrency, TradeMode: in.TradeMode,
			OrderTypes: []string{"market", "limit", "stop"}})
	case area == "market-data" && rest == "/candles":
		s.serveCandles(w, r)
	case area == "trading" && rest == "/snapshot":
		writeJSON(w, http.StatusOK, s.snapshot())
	case area == "trading" && strings.HasPrefix(rest, "/operations/"):
		op, ok := s.operations[strings.TrimPrefix(rest, "/operations/")]
		if !ok {
			apiError(w, http.StatusNotFound, exness.CodeRequestOperationNotFound, "REQUEST_OPERATION_NOT_FOUND", "")
			return
		}
		writeJSON(w, http.StatusOK, op)
	case area == "history" && rest == "/deals":
		from, _ := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
		to, _ := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
		type item struct {
			EventTime string      `json:"event_time"`
			Deal      exness.Deal `json:"deal"`
		}
		items := []item{}
		for _, deal := range s.deals {
			at, _ := time.Parse(time.RFC3339Nano, deal.CreateTime)
			if (from.IsZero() || !at.Before(from)) && (to.IsZero() || at.Before(to)) {
				items = append(items, item{EventTime: deal.CreateTime, Deal: deal})
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "has_more": false})
	default:
		apiError(w, http.StatusNotFound, exness.CodeRequestInvalid, "REQUEST_INVALID", "unknown resource")
	}
}

func (s *Server) serveCandles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	instrument, timeframe := q.Get("instrument"), q.Get("timeframe")
	if _, ok := s.instruments[instrument]; !ok {
		apiError(w, http.StatusNotFound, exness.CodeInstrumentNotFound, "MARKET_INSTRUMENT_NOT_FOUND", instrument)
		return
	}
	from, err := time.Parse(time.RFC3339, q.Get("from"))
	if err != nil {
		apiError(w, http.StatusBadRequest, 3004, "REQUEST_INVALID_TIME_RANGE", "from")
		return
	}
	var to time.Time
	if text := q.Get("to"); text != "" {
		to, _ = time.Parse(time.RFC3339, text)
	}
	count, _ := strconv.Atoi(q.Get("count"))
	all := s.candles[instrument+" "+timeframe]
	var out []exness.Candle
	switch {
	case count < 0:
		for i := len(all) - 1; i >= 0 && len(out) < -count; i-- {
			if !all[i].Time.After(from) {
				out = append([]exness.Candle{all[i]}, out...)
			}
		}
	default:
		for _, candle := range all {
			if candle.Time.Before(from) || (!to.IsZero() && !candle.Time.Before(to)) {
				continue
			}
			out = append(out, candle)
			if count > 0 && len(out) == count {
				break
			}
		}
	}
	if out == nil {
		out = []exness.Candle{}
	}
	if q.Get("price_type") != "both" {
		writeJSON(w, http.StatusOK, map[string]any{"candles": out})
		return
	}
	spread := s.spreads[instrument]
	both := make([]map[string]any, 0, len(out))
	for _, c := range out {
		side := func(shift float64) map[string]any {
			return map[string]any{"open": c.Open + shift, "high": c.High + shift, "low": c.Low + shift, "close": c.Close + shift}
		}
		both = append(both, map[string]any{"time": c.Time, "bid": side(0), "ask": side(spread), "volume": c.Volume})
	}
	writeJSON(w, http.StatusOK, map[string]any{"candles": both})
}

// SetSpread sets the spread of the ask candles of an instrument over its bid.
func (s *Server) SetSpread(instrument string, spread float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spreads[instrument] = spread
}

func (s *Server) snapshot() exness.Snapshot {
	return exness.Snapshot{Orders: s.activeOrders(), Positions: s.openPositions(), AccountState: s.state()}
}

func (s *Server) openPositions() []exness.Position {
	out := []exness.Position{}
	for _, p := range s.positions {
		if p.State == exness.PositionOpen {
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PositionID < out[j].PositionID })
	return out
}

func (s *Server) activeOrders() []exness.Order {
	out := []exness.Order{}
	for _, o := range s.orders {
		if o.State == exness.OrderPlaced {
			out = append(out, *o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OrderID < out[j].OrderID })
	return out
}

// state is the money of the account: the open profit at the quotes.
func (s *Server) state() exness.AccountState {
	equity := s.balance
	for _, p := range s.positions {
		if p.State != exness.PositionOpen {
			continue
		}
		equity = equity.Add(s.profit(p, s.closePrice(p)))
	}
	return exness.AccountState{Balance: s.balance.StringFixed(2), Equity: equity.StringFixed(2), UsedMargin: "0.00"}
}

func (s *Server) closePrice(p *exness.Position) decimal.Decimal {
	quote := s.quotes[p.Instrument]
	if p.Direction == exness.SideBuy {
		return decimal.NewFromFloat(quote.Bid)
	}
	return decimal.NewFromFloat(quote.Ask)
}

func (s *Server) profit(p *exness.Position, price decimal.Decimal) decimal.Decimal {
	open, _ := decimal.NewFromString(p.OpenPrice)
	volume, _ := decimal.NewFromString(p.Volume)
	contract, _ := decimal.NewFromString(s.instruments[p.Instrument].ContractSize)
	diff := price.Sub(open)
	if p.Direction == exness.SideSell {
		diff = diff.Neg()
	}
	return diff.Mul(volume).Mul(contract)
}

func (s *Server) id() string {
	s.nextID++
	return strconv.FormatInt(s.nextID, 10)
}

// open opens a position at the quote, with its sltp order when asked.
func (s *Server) open(instrument, side, volume, stop, profit string) (*exness.Position, []exness.Order) {
	quote := s.quotes[instrument]
	price := decimal.NewFromFloat(quote.Ask)
	if side == exness.SideSell {
		price = decimal.NewFromFloat(quote.Bid)
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	position := &exness.Position{PositionID: s.id(), Direction: side, Instrument: instrument, Volume: volume,
		InitialVolume: volume, OpenPrice: price.StringFixed(int32(s.instruments[instrument].Digits)),
		State: exness.PositionOpen, CreateTime: now}
	s.positions[position.PositionID] = position
	orders := []exness.Order{{OrderID: s.id(), PositionID: position.PositionID, OrderType: exness.OrderMarket,
		State: exness.OrderFilled, Direction: side, Instrument: instrument, Price: position.OpenPrice,
		Volume: volume, CreateTime: now}}
	s.deals = append(s.deals, exness.Deal{DealID: s.id(), OrderID: orders[0].OrderID, PositionID: position.PositionID,
		Type: "open", Direction: side, Instrument: instrument, Volume: volume, Price: position.OpenPrice, CreateTime: now})
	if stop != "" || profit != "" {
		sltp := &exness.Order{OrderID: s.id(), PositionID: position.PositionID, OrderType: exness.OrderSLTP,
			State: exness.OrderPlaced, CreateTime: now, StopLossPrice: ptr(stop), TakeProfitPrice: ptr(profit)}
		s.orders[sltp.OrderID] = sltp
		orders = append(orders, *sltp)
	}
	return position, orders
}

func ptr(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// sltpOf returns the active sltp order of a position.
func (s *Server) sltpOf(positionID string) *exness.Order {
	for _, o := range s.orders {
		if o.OrderType == exness.OrderSLTP && o.PositionID == positionID && o.State == exness.OrderPlaced {
			return o
		}
	}
	return nil
}

// mutate accepts a mutating request: its idempotency key checked, applied,
// acknowledged, its transaction_event sent.
func (s *Server) mutate(w http.ResponseWriter, r *http.Request, rest, key string, body []byte) {
	s.mu.Lock()
	if failure := s.rejectNext; failure != nil {
		s.rejectNext = nil
		s.mu.Unlock()
		apiError(w, failure.Status, failure.Code, failure.Name, failure.Description)
		return
	}
	digest := r.Method + " " + rest + " " + string(body)
	if used, ok := s.keys[key]; ok {
		s.mu.Unlock()
		if used.digest != digest {
			apiError(w, http.StatusConflict, exness.CodeRequestInvalid, "REQUEST_INVALID", "duplicate idempotency key")
			return
		}
		writeJSON(w, http.StatusAccepted, exness.Ack{Status: "accepted", OperationID: used.operationID,
			ClientRequestID: key})
		return
	}
	opID := s.id()
	s.keys[key] = keyed{digest: digest, operationID: opID}
	now := s.now().UTC().Format(time.RFC3339Nano)
	op := &exness.OperationStatus{OperationID: opID, Status: exness.OperationPending, ClientRequestID: key,
		CreatedAt: now, UpdatedAt: now}
	s.operations[opID] = op
	payload, failure := s.apply(r.Method, rest, r.URL.Query(), body, op)
	event := exness.Event{Type: exness.EventTransaction, OperationID: opID, ClientRequestID: &key, EventTime: now}
	if failure != nil {
		op.Status, op.ErrorCode, op.ErrorMessage = exness.OperationRejected, failure.Code, failure.Name
		event.Status, event.ErrorCode, event.ErrorMessage = exness.EventRejected, failure.Code, failure.Name
	} else {
		op.Status = exness.OperationConfirmed
		event.Status = exness.EventSuccess
		state := s.state()
		payload.AccountState = &state
		data, _ := json.Marshal(payload)
		event.Payload = data
	}
	drop, first, hold := s.dropAck > 0, s.eventFirst, s.holdEvents
	if drop {
		s.dropAck--
	}
	if hold {
		s.heldEvents = append(s.heldEvents, event)
	}
	s.mu.Unlock()

	if first && !hold {
		s.broadcast(event)
	}
	if drop { // applied, its answer lost
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
				if !first && !hold {
					s.broadcast(event)
				}
				return
			}
		}
	}
	writeJSON(w, http.StatusAccepted, exness.Ack{Status: "accepted", OperationID: opID, ClientRequestID: key})
	if !first && !hold {
		go s.broadcast(event)
	}
}

// apply executes a mutating request on the state, under the lock.
func (s *Server) apply(method, rest string, query url.Values, body []byte,
	op *exness.OperationStatus) (exness.TransactionPayload, *exness.APIError) {
	reject := func(code int, name string) (exness.TransactionPayload, *exness.APIError) {
		return exness.TransactionPayload{}, &exness.APIError{Status: 422, Code: code, Name: name}
	}
	switch {
	case method == "POST" && rest == "/positions":
		op.RequestType = "open_position"
		var req exness.OpenPositionRequest
		if json.Unmarshal(body, &req) != nil {
			return reject(exness.CodeRequestInvalid, "REQUEST_INVALID")
		}
		if failure := s.checkVolume(req.Instrument, req.Volume); failure != nil {
			return exness.TransactionPayload{}, failure
		}
		position, orders := s.open(req.Instrument, req.Side, req.Volume, req.StopLossPrice, req.TakeProfitPrice)
		return exness.TransactionPayload{Positions: []exness.Position{*position}, Orders: orders,
			Deals: s.deals[len(s.deals)-1:]}, nil
	case method == "POST" && rest == "/orders":
		op.RequestType = "create_order"
		var probe struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(body, &probe)
		if probe.Type == exness.OrderSLTP {
			var req exness.SLTPOrderRequest
			_ = json.Unmarshal(body, &req)
			position, ok := s.positions[req.PositionID]
			if !ok || position.State != exness.PositionOpen {
				return reject(exness.CodeRequestPositionNotFound, "REQUEST_POSITION_NOT_FOUND")
			}
			if old := s.sltpOf(req.PositionID); old != nil {
				old.State = exness.OrderCancelled
			}
			sltp := &exness.Order{OrderID: s.id(), PositionID: req.PositionID, OrderType: exness.OrderSLTP,
				State: exness.OrderPlaced, CreateTime: op.CreatedAt, StopLossPrice: ptr(req.StopLossPrice),
				TakeProfitPrice: ptr(req.TakeProfitPrice)}
			s.orders[sltp.OrderID] = sltp
			return exness.TransactionPayload{Orders: []exness.Order{*sltp}}, nil
		}
		var req exness.PendingOrderRequest
		if json.Unmarshal(body, &req) != nil {
			return reject(exness.CodeRequestInvalid, "REQUEST_INVALID")
		}
		if failure := s.checkVolume(req.Instrument, req.Volume); failure != nil {
			return exness.TransactionPayload{}, failure
		}
		order := &exness.Order{OrderID: s.id(), OrderType: req.Type, State: exness.OrderPlaced, Direction: req.Side,
			Instrument: req.Instrument, Price: req.Price, Volume: req.Volume, CreateTime: op.CreatedAt,
			StopLossPrice: ptr(req.StopLossPrice), TakeProfitPrice: ptr(req.TakeProfitPrice)}
		s.orders[order.OrderID] = order
		return exness.TransactionPayload{Orders: []exness.Order{*order}}, nil
	case method == "PATCH" && strings.HasPrefix(rest, "/orders/"):
		op.RequestType = "modify_order"
		order, ok := s.orders[strings.TrimPrefix(rest, "/orders/")]
		if !ok || order.State != exness.OrderPlaced {
			return reject(exness.CodeRequestOrderNotFound, "REQUEST_ORDER_NOT_FOUND")
		}
		var fields map[string]*string
		_ = json.Unmarshal(body, &fields)
		for name, value := range fields {
			switch name {
			case "price":
				if value != nil {
					order.Price = *value
				}
			case "stop_loss_price":
				order.StopLossPrice = value
			case "take_profit_price":
				order.TakeProfitPrice = value
			}
		}
		order.UpdateTime = op.CreatedAt
		return exness.TransactionPayload{Orders: []exness.Order{*order}}, nil
	case method == "DELETE" && strings.HasPrefix(rest, "/orders/"):
		op.RequestType = "cancel_order"
		order, ok := s.orders[strings.TrimPrefix(rest, "/orders/")]
		if !ok || order.State != exness.OrderPlaced {
			return reject(exness.CodeRequestOrderNotFound, "REQUEST_ORDER_NOT_FOUND")
		}
		order.State = exness.OrderCancelled
		return exness.TransactionPayload{Orders: []exness.Order{*order}}, nil
	case method == "DELETE" && strings.HasPrefix(rest, "/positions/"):
		op.RequestType = "close_position"
		position, ok := s.positions[strings.TrimPrefix(rest, "/positions/")]
		if !ok || position.State != exness.PositionOpen {
			return reject(exness.CodeRequestPositionNotFound, "REQUEST_POSITION_NOT_FOUND")
		}
		return s.close(position, query.Get("volume"), op.CreatedAt), nil
	}
	return reject(exness.CodeRequestInvalid, "REQUEST_INVALID")
}

func (s *Server) checkVolume(instrument, volume string) *exness.APIError {
	in, ok := s.instruments[instrument]
	if !ok {
		return &exness.APIError{Status: 404, Code: exness.CodeInstrumentNotFound, Name: "MARKET_INSTRUMENT_NOT_FOUND"}
	}
	v, err := decimal.NewFromString(volume)
	minimum, _ := decimal.NewFromString(in.VolumeMin)
	step, _ := decimal.NewFromString(in.VolumeStep)
	if err != nil || v.LessThan(minimum) || !v.Sub(minimum).Mod(step).IsZero() {
		return &exness.APIError{Status: 422, Code: exness.CodeTradingInvalidVolume, Name: "TRADING_RULE_INVALID_VOLUME"}
	}
	if _, ok := s.quotes[instrument]; !ok {
		return &exness.APIError{Status: 503, Code: exness.CodeMarketNoQuotes, Name: "MARKET_NO_QUOTES"}
	}
	return nil
}

// close closes a position, partly with volume, at the quote.
func (s *Server) close(position *exness.Position, volume, at string) exness.TransactionPayload {
	held, _ := decimal.NewFromString(position.Volume)
	closed := held
	if volume != "" {
		closed, _ = decimal.NewFromString(volume)
	}
	price := s.closePrice(position)
	part := *position
	part.Volume = closed.String()
	profit := s.profit(&part, price)
	s.balance = s.balance.Add(profit)
	side := exness.SideSell
	if position.Direction == exness.SideSell {
		side = exness.SideBuy
	}
	remaining := held.Sub(closed)
	payload := exness.TransactionPayload{}
	if remaining.IsPositive() {
		position.Volume = remaining.String()
	} else {
		position.State = exness.PositionClosed
		if sltp := s.sltpOf(position.PositionID); sltp != nil {
			sltp.State = exness.OrderCancelled
			payload.Orders = append(payload.Orders, *sltp)
		}
	}
	deal := exness.Deal{DealID: s.id(), PositionID: position.PositionID, Type: "close", Direction: side,
		Instrument: position.Instrument, Volume: closed.String(),
		Price:  price.StringFixed(int32(s.instruments[position.Instrument].Digits)),
		Profit: &exness.Money{Amount: profit.StringFixed(2), Currency: s.currency}, CreateTime: at}
	s.deals = append(s.deals, deal)
	payload.Positions = []exness.Position{*position}
	payload.Deals = []exness.Deal{deal}
	return payload
}

// TriggerStop closes a position by its stop loss, as the server does: a
// transaction_event without an operation.
func (s *Server) TriggerStop(positionID string) {
	s.mu.Lock()
	position, ok := s.positions[positionID]
	if !ok || position.State != exness.PositionOpen {
		s.mu.Unlock()
		return
	}
	payload := s.close(position, "", s.now().UTC().Format(time.RFC3339Nano))
	state := s.state()
	payload.AccountState = &state
	data, _ := json.Marshal(payload)
	event := exness.Event{Type: exness.EventTransaction, Status: exness.EventSuccess,
		EventTime: s.now().UTC().Format(time.RFC3339Nano), Payload: data}
	s.mu.Unlock()
	s.broadcast(event)
}

// broadcast sends an event to the events streams.
func (s *Server) broadcast(event exness.Event) {
	data, _ := json.Marshal(event)
	s.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(s.eventConns))
	for conn := range s.eventConns {
		conns = append(conns, conn)
	}
	s.mu.Unlock()
	for _, conn := range conns {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = conn.Write(ctx, websocket.MessageText, data)
		cancel()
	}
}

// stream serves a WebSocket stream: ticks or events.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, rest string) {
	s.mu.Lock()
	down := s.streamsDown
	s.mu.Unlock()
	if down {
		apiError(w, http.StatusServiceUnavailable, exness.CodeSystemUnavailable, "SYSTEM_TEMPORARY_UNAVAILABLE", "")
		return
	}
	if rest != "/ws/ticks" && rest != "/ws/events" {
		apiError(w, http.StatusNotFound, exness.CodeRequestInvalid, "REQUEST_INVALID", "unknown stream")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{exness.Subprotocol}})
	if err != nil {
		return
	}
	ctx := r.Context()
	defer func() {
		s.mu.Lock()
		delete(s.tickConns, conn)
		delete(s.eventConns, conn)
		s.mu.Unlock()
		_ = conn.CloseNow()
	}()
	if rest == "/ws/ticks" {
		s.mu.Lock()
		s.tickConns[conn] = map[string]bool{}
		s.mu.Unlock()
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var command struct {
			ID        string `json:"id"`
			Subscribe *struct {
				Event       string   `json:"event"`
				Instruments []string `json:"instruments"`
				LastTicks   bool     `json:"send-last-ticks-on-subscribe"`
			} `json:"subscribe"`
		}
		if json.Unmarshal(data, &command) != nil || command.Subscribe == nil {
			continue
		}
		switch command.Subscribe.Event {
		case "ticks":
			s.mu.Lock()
			unknown := ""
			for _, name := range command.Subscribe.Instruments {
				if _, ok := s.instruments[name]; !ok {
					unknown = name
				}
			}
			if unknown == "" {
				for _, name := range command.Subscribe.Instruments {
					s.tickConns[conn][name] = true
				}
			}
			var last []exness.Tick
			if command.Subscribe.LastTicks {
				for _, name := range command.Subscribe.Instruments {
					if tick, ok := s.quotes[name]; ok {
						last = append(last, tick)
					}
				}
			}
			s.mu.Unlock()
			if unknown != "" {
				reply, _ := json.Marshal(map[string]any{"id": command.ID, "code": exness.CodeInstrumentNotFound,
					"error_message": "MARKET_INSTRUMENT_NOT_FOUND"})
				_ = conn.Write(ctx, websocket.MessageText, reply)
				continue
			}
			for _, tick := range last {
				reply, _ := json.Marshal(tick)
				_ = conn.Write(ctx, websocket.MessageText, reply)
			}
		case "transactions":
			s.mu.Lock()
			s.eventConns[conn] = true
			snapshot := s.snapshot()
			s.mu.Unlock()
			payload, _ := json.Marshal(snapshot)
			reply, _ := json.Marshal(exness.Event{Type: exness.EventTradingSnapshot, Payload: payload})
			_ = conn.Write(ctx, websocket.MessageText, reply)
		case "account_state":
			s.mu.Lock()
			state := s.state()
			s.mu.Unlock()
			payload, _ := json.Marshal(map[string]any{"account_state": state})
			reply, _ := json.Marshal(exness.Event{Type: exness.EventAccountState, Payload: payload,
				EventTime: s.Now().UTC().Format(time.RFC3339Nano)})
			_ = conn.Write(ctx, websocket.MessageText, reply)
		}
	}
}

// Compact is a JSON body without spaces, eg: to compare a mutation's body.
func Compact(data []byte) string {
	var buffer bytes.Buffer
	if json.Compact(&buffer, data) != nil {
		return string(data)
	}
	return buffer.String()
}
