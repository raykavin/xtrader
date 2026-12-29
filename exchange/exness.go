package exchange

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/service"
	"github.com/raykavin/xtrader/tools/log"
)

// This file owns the Exness adapter: a venue over the Exness Trader API, the
// account and its instruments read at the start, the quotes of its ticks
// stream, the state of its data (a quote older than the staleness, or a
// stream down, suspends the entries), and the conversions between the units
// of the bot (the base asset, as with MT5) and the volumes of the API
// (decimal strings in lots, never through a float on the way out). The
// candles are in exness_market.go, the orders in exness_trading.go.

var (
	_ service.Exchange           = (*Exness)(nil)
	_ service.ProtectionBroker   = (*Exness)(nil)
	_ service.OrderHistory       = (*Exness)(nil)
	_ service.ProtectedCloser    = (*Exness)(nil)
	_ service.PositionReporter   = (*Exness)(nil)
	_ service.ReduceOnlyBroker   = (*Exness)(nil)
	_ service.AccountReporter    = (*Exness)(nil)
	_ service.PointValuer        = (*Exness)(nil)
	_ service.ProtectionReader   = (*Exness)(nil)
	_ service.StopSetter         = (*Exness)(nil)
	_ service.PositionCostReader = (*Exness)(nil)
)

var (
	// ErrOutcomeUnknown is a trade request whose outcome a venue couldn't
	// tell in time: the pair is settled before any request exposing it.
	ErrOutcomeUnknown = errors.New("the outcome of the trade request is unknown")
	// ErrExnessStale refuses an entry while the data of the venue is stale or
	// being reconciled: a stream down, a quote too old, the book rebuilding.
	ErrExnessStale = errors.New("exness: the data is stale or being reconciled: no entry")
	// ErrExnessRealRefused is a real account without the double
	// authorization (the agent and the account).
	ErrExnessRealRefused = errors.New("exness: a real account, its trading not allowed")
	// ErrExnessIsolation is a position that can't be told apart from another
	// one of the account (a netting account merging it with a position not
	// the agent's): the pair refused until it's flat.
	ErrExnessIsolation = errors.New("exness: the position can't be told apart from the account's others")
)

const (
	exnessStaleAfter     = 90 * time.Second
	exnessConfirmTimeout = 20 * time.Second
	exnessPollInterval   = 30 * time.Second
	exnessCloseGrace     = 2 * time.Second
	exnessBaselineWait   = 15 * time.Second
)

// exnessTimeframes maps the timeframes of the bot to the ones of the API.
var exnessTimeframes = map[string]string{
	"1m": "M1", "3m": "M3", "5m": "M5", "10m": "M10", "15m": "M15", "30m": "M30",
	"1h": "H1", "2h": "H2", "4h": "H4", "1d": "D1", "1w": "W1",
}

// ExnessOwnership is the record of a position of the account the agent
// opened or saw closed, for the controller to tell its positions apart from
// the manual ones and the other agents' (eg: to close them with the agent
// stopped).
type ExnessOwnership struct {
	AccountID  string     `json:"account_id"`
	PositionID string     `json:"position_id"`
	Pair       string     `json:"pair"`
	Side       string     `json:"side"`
	OrderID    string     `json:"order_id,omitempty"`
	Key        string     `json:"key"`
	Opened     time.Time  `json:"opened"`
	Closed     *time.Time `json:"closed,omitempty"`
}

// ExnessOption configures an Exness adapter.
type ExnessOption func(*Exness)

// WithExnessClient sets the client of the account (required).
func WithExnessClient(client *exness.Client) ExnessOption {
	return func(e *Exness) { e.client = client }
}

// WithExnessSymbols sets the instruments of the bot.
func WithExnessSymbols(symbols ...string) ExnessOption {
	return func(e *Exness) { e.symbols = append(e.symbols, symbols...) }
}

// WithExnessReal allows a real account: the double authorization of the agent
// and of the account, both checked by the caller.
func WithExnessReal() ExnessOption { return func(e *Exness) { e.real = true } }

// WithExnessDataOnly makes a venue of data only, eg: paper, read-only: every
// trading call refused, no request mutating anything ever sent.
func WithExnessDataOnly() ExnessOption { return func(e *Exness) { e.dataOnly = true } }

// WithExnessJournal sets the file of the journal of the intents and the
// positions owned (required to trade).
func WithExnessJournal(path string) ExnessOption { return func(e *Exness) { e.journalPath = path } }

// WithExnessOwnership sets the receiver of the records of the positions
// owned, eg: the outbox of the agent to the controller.
func WithExnessOwnership(fn func(ExnessOwnership)) ExnessOption {
	return func(e *Exness) { e.onOwnership = fn }
}

// WithExnessAgent names the agent in its idempotency keys, eg: its ID.
func WithExnessAgent(name string) ExnessOption { return func(e *Exness) { e.agent = name } }

// WithExnessStaleAfter sets the age of a quote that suspends the entries.
func WithExnessStaleAfter(d time.Duration) ExnessOption { return func(e *Exness) { e.staleAfter = d } }

// WithExnessConfirmTimeout sets how long a request's result is awaited.
func WithExnessConfirmTimeout(d time.Duration) ExnessOption {
	return func(e *Exness) { e.confirmTimeout = d }
}

// WithExnessPollInterval sets the reconciliation of the book with the
// snapshot of the account.
func WithExnessPollInterval(d time.Duration) ExnessOption {
	return func(e *Exness) { e.pollInterval = d }
}

// WithExnessClock sets the clock, eg: of a simulator.
func WithExnessClock(now func() time.Time) ExnessOption { return func(e *Exness) { e.now = now } }

// WithExnessStreamBackoff sets the wait before a stream reconnects (tests).
func WithExnessStreamBackoff(fn func(n int) time.Duration) ExnessOption {
	return func(e *Exness) { e.streamBackoff = fn }
}

// exnessSymbol is an instrument of the bot: its conditions, exact.
type exnessSymbol struct {
	name      string
	asset     string
	quote     string
	digits    int
	contract  decimal.Decimal
	volumeMin decimal.Decimal
	volumeMax decimal.Decimal
	step      decimal.Decimal
	trading   bool
}

// Exness is the venue of the Exness Trader API. Create it with NewExness.
type Exness struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         *exness.Client
	symbols        []string
	real           bool
	dataOnly       bool
	journalPath    string
	onOwnership    func(ExnessOwnership)
	agent          string
	staleAfter     time.Duration
	confirmTimeout time.Duration
	pollInterval   time.Duration
	streamBackoff  func(n int) time.Duration
	now            func() time.Time

	demo      bool
	currency  string
	leverage  float64
	closeOnly bool
	catalog   map[string]exnessSymbol
	assets    map[string]model.AssetInfo
	maxCandle int

	mu             sync.RWMutex
	quotes         map[string]exness.Tick
	ticksConnected bool
	ticksError     error
	subscriptions  map[string][]*exnessSubscription

	book *exnessBook
	wg   sync.WaitGroup
}

// NewExness connects the account of the client: its identity and its
// environment checked (a real account needs WithExnessReal, an unknown one
// trades nothing), its instruments read and registered, its streams started
// and, to trade, the book rebuilt from the snapshot and the journal, the
// intents of a run before reconciled, before it returns.
func NewExness(ctx context.Context, options ...ExnessOption) (*Exness, error) {
	e := &Exness{staleAfter: exnessStaleAfter, confirmTimeout: exnessConfirmTimeout,
		pollInterval: exnessPollInterval, now: time.Now, quotes: map[string]exness.Tick{},
		catalog: map[string]exnessSymbol{}, assets: map[string]model.AssetInfo{}, agent: "xt"}
	for _, option := range options {
		option(e)
	}
	if e.client == nil {
		return nil, fmt.Errorf("exness: no client")
	}
	if len(e.symbols) == 0 {
		return nil, fmt.Errorf("exness: no instrument")
	}
	if !e.dataOnly && e.journalPath == "" {
		return nil, fmt.Errorf("exness: no journal to trade")
	}
	e.ctx, e.cancel = context.WithCancel(ctx)
	if err := e.connect(); err != nil {
		e.cancel()
		return nil, err
	}
	e.wg.Add(1)
	go func() { defer e.wg.Done(); e.runTicks() }()
	if !e.dataOnly {
		if err := e.startTrading(); err != nil {
			e.Close()
			return nil, err
		}
	}
	return e, nil
}

// Close stops the streams and closes the journal.
func (e *Exness) Close() {
	e.cancel()
	e.wg.Wait()
	if e.book != nil && e.book.journal != nil {
		_ = e.book.journal.close()
	}
}

// connect reads the account and the instruments.
func (e *Exness) connect() error {
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	details, err := e.client.Account(ctx)
	if err != nil {
		return fmt.Errorf("exness: the account %s: %w", e.client.AccountID(), err)
	}
	e.demo = details.IsDemo
	if settings := details.Settings; settings != nil {
		e.currency = settings.Currency
		e.closeOnly = settings.AccountStatus == exness.AccountCloseOnly
		e.leverage = parseLeverage(settings.Leverage)
	}
	if !e.dataOnly {
		switch {
		case details.Settings == nil || e.currency == "":
			return fmt.Errorf("exness: the account %s didn't tell its settings (currency, status): its environment "+
				"unknown, no trading", e.client.AccountID())
		case !e.demo && !e.real:
			return fmt.Errorf("%w: the account %s", ErrExnessRealRefused, e.client.AccountID())
		case details.Settings.TradeMode == exness.TradeDisabled:
			return fmt.Errorf("exness: the account %s has trading disabled", e.client.AccountID())
		}
	}
	if limits, err := e.client.LoadLimits(ctx); err != nil {
		if apiErr, ok := exness.AsAPIError(err); ok && apiErr.Auth() {
			return err
		}
		log.Warnf("exness: the limits of the account %s: %v (no local rate accounting)", e.client.AccountID(), err)
	} else {
		e.maxCandle = limits.MaxCandles()
	}
	if e.maxCandle <= 0 {
		e.maxCandle = 1000
	}
	for _, name := range e.symbols {
		conditions, err := e.client.Conditions(ctx, name)
		if err != nil {
			return fmt.Errorf("exness: the instrument %s: %w", name, err)
		}
		symbol, err := exnessSymbolOf(conditions)
		if err != nil {
			return err
		}
		if !e.dataOnly && !symbol.trading {
			return fmt.Errorf("exness: the instrument %s has trading disabled", name)
		}
		e.catalog[name] = symbol
		RegisterPair(name, symbol.asset, symbol.quote)
		e.assets[name] = symbol.assetInfo()
	}
	return nil
}

// parseLeverage reads "1:100" (or "100") as 100, 0 when unknown.
func parseLeverage(text string) float64 {
	if i := strings.LastIndex(text, ":"); i >= 0 {
		text = text[i+1:]
	}
	value, err := decimal.NewFromString(strings.TrimSpace(text))
	if err != nil {
		return 0
	}
	return value.InexactFloat64()
}

// exnessSymbolOf reads the conditions of an instrument: the ones the
// conversions need are required.
func exnessSymbolOf(c exness.Conditions) (exnessSymbol, error) {
	parse := func(name string, value *string) (decimal.Decimal, error) {
		if value == nil || *value == "" {
			return decimal.Zero, fmt.Errorf("exness: the instrument %s has no %s", c.Instrument, name)
		}
		d, err := decimal.NewFromString(*value)
		if err != nil || !d.IsPositive() {
			return decimal.Zero, fmt.Errorf("exness: the instrument %s: the %s %q", c.Instrument, name, *value)
		}
		return d, nil
	}
	contract, err := parse("contract_size", c.ContractSize)
	if err != nil {
		return exnessSymbol{}, err
	}
	minimum, err := parse("volume_min", c.VolumeMin)
	if err != nil {
		return exnessSymbol{}, err
	}
	maximum, err := parse("volume_max", c.VolumeMax)
	if err != nil {
		return exnessSymbol{}, err
	}
	step, err := parse("volume_step", c.VolumeStep)
	if err != nil {
		return exnessSymbol{}, err
	}
	if c.PointDigits < 0 || c.PointDigits > 10 {
		return exnessSymbol{}, fmt.Errorf("exness: the instrument %s: point_digits %d", c.Instrument, c.PointDigits)
	}
	quote := c.QuoteCurrency
	if quote == "" {
		return exnessSymbol{}, fmt.Errorf("exness: the instrument %s has no quote currency", c.Instrument)
	}
	asset := c.BaseCurrency
	if asset == "" || asset == quote {
		asset = strings.TrimSuffix(c.Instrument, quote)
		if asset == "" || asset == c.Instrument && !strings.HasSuffix(c.Instrument, quote) {
			asset = c.Instrument
		}
	}
	return exnessSymbol{name: c.Instrument, asset: asset, quote: quote, digits: c.PointDigits, contract: contract,
		volumeMin: minimum, volumeMax: maximum, step: step, trading: c.TradeMode != exness.TradeDisabled}, nil
}

// tick returns the price increment of the instrument.
func (s exnessSymbol) tick() decimal.Decimal { return decimal.New(1, int32(-s.digits)) }

// assetInfo returns the limits in units of the asset (lots × contract).
func (s exnessSymbol) assetInfo() model.AssetInfo {
	return model.AssetInfo{BaseAsset: s.asset, QuoteAsset: s.quote,
		MinQuantity: s.volumeMin.Mul(s.contract).InexactFloat64(), MaxQuantity: s.volumeMax.Mul(s.contract).InexactFloat64(),
		StepSize: s.step.Mul(s.contract).InexactFloat64(), TickSize: s.tick().InexactFloat64(),
		QuotePrecision: s.digits, BaseAssetPrecision: max(0, -int(s.step.Mul(s.contract).Exponent()))}
}

// volume returns the volume in lots of a size in units, floored to the step:
// an exact decimal string, refused out of the limits of the instrument.
func (s exnessSymbol) volume(units float64) (string, decimal.Decimal, error) {
	if math.IsNaN(units) || math.IsInf(units, 0) || units <= 0 {
		return "", decimal.Zero, fmt.Errorf("%w: %v", ErrInvalidQuantity, units)
	}
	lots := decimal.NewFromFloat(units).Div(s.contract)
	steps := lots.Sub(s.volumeMin).Div(s.step).Floor()
	if steps.IsNegative() {
		return "", decimal.Zero, fmt.Errorf("%w: %v units of %s, under the minimum of %s lots", ErrInvalidQuantity,
			units, s.name, s.volumeMin)
	}
	volume := s.volumeMin.Add(steps.Mul(s.step))
	if volume.GreaterThan(s.volumeMax) {
		return "", decimal.Zero, fmt.Errorf("%w: %v units of %s, over the maximum of %s lots", ErrInvalidQuantity,
			units, s.name, s.volumeMax)
	}
	places := max(int32(0), -s.step.Exponent(), -s.volumeMin.Exponent())
	return volume.StringFixed(places), volume, nil
}

// units returns the size in units of a volume in lots.
func (s exnessSymbol) units(volume string) float64 {
	lots, err := decimal.NewFromString(volume)
	if err != nil {
		return 0
	}
	return lots.Mul(s.contract).InexactFloat64()
}

// price returns a price rounded to the increment of the instrument, as an
// exact decimal string: "" for 0 (no level).
func (s exnessSymbol) price(value float64) string {
	if value == 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return decimal.NewFromFloat(value).Round(int32(s.digits)).StringFixed(int32(s.digits))
}

func (e *Exness) symbol(pair string) (exnessSymbol, error) {
	symbol, ok := e.catalog[pair]
	if !ok {
		return exnessSymbol{}, fmt.Errorf("%w: %s, not an instrument of the bot", ErrInvalidAsset, pair)
	}
	return symbol, nil
}

// AssetsInfo returns the limits of an instrument in units of its asset.
func (e *Exness) AssetsInfo(pair string) model.AssetInfo { return e.assets[pair] }

// ContractSize returns the units of the asset of one lot of pair, 0 for an
// instrument not of the bot.
func (e *Exness) ContractSize(pair string) float64 {
	if symbol, ok := e.catalog[pair]; ok {
		return symbol.contract.InexactFloat64()
	}
	return 0
}

// Leverage returns the leverage of the account, 0 when unknown.
func (e *Exness) Leverage(string) float64 { return e.leverage }

// AccountCurrency returns the currency of the account.
func (e *Exness) AccountCurrency() string { return e.currency }

// AccountID returns the number of the trading account.
func (e *Exness) AccountID() string { return e.client.AccountID() }

// Demo reports whether the account is a demo.
func (e *Exness) Demo() bool { return e.demo }

// DataOnly reports whether the venue only reads data.
func (e *Exness) DataOnly() bool { return e.dataOnly }

// runTicks keeps the ticks of the instruments flowing into the quotes.
func (e *Exness) runTicks() {
	err := e.client.RunTicks(e.ctx, e.symbols, exness.StreamHandler{
		OnTick: func(tick exness.Tick) {
			if _, ok := e.catalog[tick.Instrument]; !ok || tick.Bid <= 0 || tick.Ask <= 0 {
				return
			}
			e.mu.Lock()
			if last, ok := e.quotes[tick.Instrument]; !ok || !tick.Time.Before(last.Time) {
				e.quotes[tick.Instrument] = tick
			}
			e.mu.Unlock()
			e.onTick(tick)
		},
		OnState: func(state exness.StreamState) {
			e.mu.Lock()
			e.ticksConnected, e.ticksError = state.Connected, state.Err
			e.mu.Unlock()
			if state.Err != nil && e.ctx.Err() == nil {
				log.Warnf("exness: the ticks stream of %s: %v", e.client.AccountID(), state.Err)
			}
		},
	}, exness.StreamOptions{LastTicks: true, Backoff: e.streamBackoff})
	if err != nil && e.ctx.Err() == nil {
		log.Errorf("exness: the ticks stream of %s stopped: %v", e.client.AccountID(), err)
	}
}

// quote returns the last tick of an instrument and whether it's fresh: the
// stream up and the tick younger than the staleness.
func (e *Exness) quote(pair string) (exness.Tick, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	tick, ok := e.quotes[pair]
	return tick, ok && e.ticksConnected && e.now().Sub(tick.Time) <= e.staleAfter
}

// LastQuote returns the bid of the last fresh tick of pair: a stale or
// missing quote is an error, never an old price taken as current.
func (e *Exness) LastQuote(_ context.Context, pair string) (float64, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return 0, err
	}
	tick, fresh := e.quote(pair)
	if !fresh {
		return 0, fmt.Errorf("%w: no fresh quote of %s", ErrExnessStale, pair)
	}
	value, _ := decimal.NewFromFloat(tick.Bid).Round(int32(symbol.digits)).Float64()
	return value, nil
}

// LastTick returns the bid and the ask of the last fresh tick of pair, as
// sent by the API, and its time: a stale or missing quote is an error
// (ErrExnessStale), never an old price taken as current. An optional
// contract: no strategy needs it, a reader of ticks may assert it.
func (e *Exness) LastTick(pair string) (bid, ask float64, at time.Time, err error) {
	if _, err := e.symbol(pair); err != nil {
		return 0, 0, time.Time{}, err
	}
	tick, fresh := e.quote(pair)
	if !fresh {
		return 0, 0, time.Time{}, fmt.Errorf("%w: no fresh quote of %s", ErrExnessStale, pair)
	}
	return tick.Bid, tick.Ask, tick.Time, nil
}

// errDataOnly refuses a trading call of a venue of data only.
func (e *Exness) errDataOnly(call string) error {
	return fmt.Errorf("%w: exness: %s on a venue of data only (paper or read-only)", ErrNotSupported, call)
}
