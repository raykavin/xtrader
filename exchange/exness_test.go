package exchange

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/exchange/exness/exnesstest"
	"github.com/raykavin/xtrader/model"
)

// exnessFixture is a venue on the simulator: its journal on disk, its
// ownership records captured.
type exnessFixture struct {
	t       *testing.T
	server  *exnesstest.Server
	journal string
	mu      sync.Mutex
	reports []ExnessOwnership
}

func newExnessFixture(t *testing.T) *exnessFixture {
	t.Helper()
	s := exnesstest.New()
	t.Cleanup(s.Close)
	return &exnessFixture{t: t, server: s, journal: filepath.Join(t.TempDir(), "exness.db")}
}

func (f *exnessFixture) open(options ...ExnessOption) (*Exness, error) {
	f.t.Helper()
	client, err := exness.New(f.server.Options())
	require.NoError(f.t, err)
	base := []ExnessOption{WithExnessClient(client), WithExnessSymbols("XAUUSD"), WithExnessJournal(f.journal),
		WithExnessClock(f.server.Now), WithExnessStreamBackoff(func(int) time.Duration { return 10 * time.Millisecond }),
		WithExnessConfirmTimeout(2 * time.Second), WithExnessPollInterval(time.Hour), WithExnessAgent("7"),
		WithExnessOwnership(func(o ExnessOwnership) { f.mu.Lock(); f.reports = append(f.reports, o); f.mu.Unlock() })}
	return NewExness(context.Background(), append(base, options...)...)
}

func (f *exnessFixture) venue(options ...ExnessOption) *Exness {
	f.t.Helper()
	e, err := f.open(options...)
	require.NoError(f.t, err)
	f.t.Cleanup(e.Close)
	return e
}

// awaitQuote waits for the venue to hold a fresh quote of XAUUSD.
func awaitQuote(t *testing.T, e *Exness) {
	t.Helper()
	require.Eventually(t, func() bool { _, fresh := e.quote("XAUUSD"); return fresh }, 5*time.Second,
		10*time.Millisecond)
}

// Paper: the data of the selected venue, no request mutating anything ever
// sent, no events stream, the trading calls refused; the sizes in units of the
// asset, the candles complete with their ask and spread.
func TestExness_DataOnly(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000.1, 2000.35)
	s.SetSpread("XAUUSD", 0.25)
	now := s.Now().UTC().Truncate(5 * time.Minute)
	s.SetCandles("XAUUSD", "M5", []exness.Candle{
		{Time: now.Add(-10 * time.Minute), Open: 1999, High: 2001, Low: 1998, Close: 2000, Volume: 10},
		{Time: now.Add(-5 * time.Minute), Open: 2000, High: 2002, Low: 1999.5, Close: 2001.5, Volume: 12},
		{Time: now, Open: 2001.5, High: 2001.6, Low: 2001, Close: 2001.2, Volume: 3}, // in progress
	})
	e := f.venue(WithExnessDataOnly())

	info := e.AssetsInfo("XAUUSD")
	assert.Equal(t, 1.0, info.MinQuantity, "0.01 lot × 100")
	assert.Equal(t, 1.0, info.StepSize)
	assert.Equal(t, 0.01, info.TickSize)
	assert.Equal(t, 100.0, e.ContractSize("XAUUSD"))

	awaitQuote(t, e)
	bid, err := e.LastQuote(context.Background(), "XAUUSD")
	require.NoError(t, err)
	assert.Equal(t, 2000.1, bid)

	candles, err := e.CandlesByLimit(context.Background(), "XAUUSD", "5m", 5)
	require.NoError(t, err)
	require.Len(t, candles, 2, "the candle in progress left out")
	assert.True(t, candles[1].Complete)
	assert.Equal(t, 2001.5, candles[1].Close)
	assert.Equal(t, 2001.75, candles[1].Metadata["ask"])
	assert.Equal(t, 0.25, candles[1].Metadata["spread"])

	_, err = e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 1)
	require.ErrorIs(t, err, ErrNotSupported)
	_, err = e.Account()
	require.ErrorIs(t, err, ErrNotSupported)
	assert.Empty(t, s.Mutations(), "no trading call reaches the API")
	_, events := s.Streams()
	assert.Zero(t, events)
}

// A protected entry: one request opening the position with its levels, the
// position owned (journal and controller), its legs NEW; closing it touches
// only the agent's position, never a manual one on the same instrument.
func TestExness_ProtectedEntryAndClose(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue()
	awaitQuote(t, e)

	orders, err := e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 1, 1990, 2020)
	require.NoError(t, err)
	require.Len(t, orders, 3)
	entry := orders[0]
	assert.Equal(t, model.OrderStatusTypeFilled, entry.Status)
	assert.Equal(t, 1.0, entry.Quantity)
	assert.Equal(t, 2000.2, entry.Price, "the ask of a buy")
	assert.Equal(t, model.OrderTypeLimitMaker, orders[1].Type)
	assert.Equal(t, 2020.0, orders[1].Price)
	assert.Equal(t, model.OrderTypeStopLoss, orders[2].Type)
	assert.Equal(t, 1990.0, orders[2].Price)
	require.Len(t, s.Mutations(), 1, "one request: the position with its levels")
	assert.JSONEq(t, `{"instrument":"XAUUSD","side":"buy","volume":"0.01","stop_loss_price":"1990.00",`+
		`"take_profit_price":"2020.00"}`, string(s.Mutations()[0].Body))

	require.Len(t, e.Owned(), 1)
	f.mu.Lock()
	require.Len(t, f.reports, 1)
	assert.Equal(t, exnesstest.AccountID, f.reports[0].AccountID)
	f.mu.Unlock()
	side, held, ok := e.HeldPosition("XAUUSD")
	assert.True(t, ok)
	assert.Equal(t, model.SideTypeBuy, side)
	assert.Equal(t, 1.0, held)

	manual := s.OpenManual("XAUUSD", exness.SideSell, "0.05")
	require.Eventually(t, func() bool {
		e.book.mu.RLock()
		defer e.book.mu.RUnlock()
		_, ok := e.book.positions[manual]
		return ok
	}, 5*time.Second, 10*time.Millisecond)
	side, held, _ = e.HeldPosition("XAUUSD")
	assert.Equal(t, model.SideTypeBuy, side, "the manual position isn't the agent's")
	assert.Equal(t, 1.0, held)

	s.Quote("XAUUSD", 2010, 2010.2)
	closing, err := e.CreateOrderMarket(model.SideTypeSell, "XAUUSD", 1)
	require.NoError(t, err)
	assert.Equal(t, 2010.0, closing.Price, "the bid of the exit")
	open := s.Positions()
	require.Len(t, open, 1)
	assert.Equal(t, manual, open[0].PositionID, "the manual position untouched")
	profit, known := e.ClosedProfit(closing, entry)
	assert.True(t, known)
	assert.InDelta(t, (2010-2000.2)*100*0.01, profit, 1e-9)
	_, held, _ = e.HeldPosition("XAUUSD")
	assert.Zero(t, held)
}

// An acceptance lost after the request took effect: sent again with the same
// key, the API answers the first operation: one position, never two.
func TestExness_LostAckNoDuplicate(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue()
	awaitQuote(t, e)
	s.DropAcks(1)

	order, err := e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 2)
	require.NoError(t, err)
	assert.Equal(t, 2.0, order.Quantity)
	assert.Len(t, s.Positions(), 1, "executed once")
	mutations := s.Mutations()
	require.Len(t, mutations, 2, "sent again")
	assert.Equal(t, mutations[0].IdempotencyKey, mutations[1].IdempotencyKey, "with the same key")
	assert.Equal(t, mutations[0].Body, mutations[1].Body, "and the same body")
}

// A transaction_event arriving before the acceptance settles its request all
// the same.
func TestExness_EventBeforeAck(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue()
	awaitQuote(t, e)
	s.EventsBeforeAck(true)

	orders, err := e.CreateOrderMarketProtected(model.SideTypeSell, "XAUUSD", 1, 2010, 1990)
	require.NoError(t, err)
	assert.Equal(t, model.OrderStatusTypeFilled, orders[0].Status)
	assert.Equal(t, 2000.0, orders[0].Price, "the bid of a sell")
	require.Len(t, e.Owned(), 1)
}

// No result in time: the outcome unknown, never taken as done or failed; the
// pair refuses any entry (no request sent) until the late event settles it;
// one position, owned.
func TestExness_UnknownOutcomeBlocksPair(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue(WithExnessConfirmTimeout(500 * time.Millisecond))
	awaitQuote(t, e)
	s.HoldEvents(true)

	_, err := e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 1)
	require.ErrorIs(t, err, ErrOutcomeUnknown)
	_, err = e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 1, 1990, 2020)
	require.ErrorIs(t, err, ErrOutcomeUnknown)
	assert.Len(t, s.Mutations(), 1, "no new request while unsettled")

	s.ReleaseEvents()
	require.Eventually(t, func() bool { return e.checkEntry("XAUUSD") == nil }, 5*time.Second, 10*time.Millisecond)
	require.Len(t, e.Owned(), 1, "its position owned by the late event")
	assert.Len(t, s.Positions(), 1)
}

// The stop loss hit at the server: the stop loss leg FILLED at the exit, the
// take profit CANCELED, the agent flat.
func TestExness_StopHit(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue()
	awaitQuote(t, e)
	orders, err := e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 1, 1990, 2020)
	require.NoError(t, err)

	s.Quote("XAUUSD", 1990, 1990.2)
	s.TriggerStop(s.Positions()[0].PositionID)
	require.Eventually(t, func() bool {
		sl, err := e.Order("XAUUSD", orders[2].ExchangeID)
		return err == nil && sl.Status == model.OrderStatusTypeFilled
	}, 5*time.Second, 10*time.Millisecond)
	tp, err := e.Order("XAUUSD", orders[1].ExchangeID)
	require.NoError(t, err)
	assert.Equal(t, model.OrderStatusTypeCanceled, tp.Status)
	sl, _ := e.Order("XAUUSD", orders[2].ExchangeID)
	assert.Equal(t, 1990.0, sl.Price)
	_, held, _ := e.HeldPosition("XAUUSD")
	assert.Zero(t, held)
}

// After a restart, the journal keeps what is the agent's: its position, its
// entry and legs found by their ExchangeIDs.
func TestExness_RestartKeepsOwnership(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e, err := f.open()
	require.NoError(t, err)
	awaitQuote(t, e)
	orders, err := e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 3, 1990, 2020)
	require.NoError(t, err)
	e.Close()

	again := f.venue()
	require.Len(t, again.Owned(), 1)
	side, held, ok := again.HeldPosition("XAUUSD")
	assert.True(t, ok)
	assert.Equal(t, model.SideTypeBuy, side)
	assert.Equal(t, 3.0, held)
	for _, order := range orders {
		found, err := again.Order("XAUUSD", order.ExchangeID)
		require.NoError(t, err, order.Type)
		assert.Equal(t, order.Type, found.Type)
	}
	live, protects, err := again.LiveProtection(orders[2])
	require.NoError(t, err)
	assert.True(t, protects)
	assert.Equal(t, 1990.0, live.Price)
}

// Without a fresh quote no entry is sent: a stale price is never taken as
// current.
func TestExness_StaleRefusesEntry(t *testing.T) {
	f := newExnessFixture(t)
	e := f.venue()
	_, err := e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 1, 1990, 2020)
	require.ErrorIs(t, err, ErrExnessStale)
	_, err = e.LastQuote(context.Background(), "XAUUSD")
	require.ErrorIs(t, err, ErrExnessStale)
	assert.Empty(t, f.server.Mutations())
}

// A real account trades only with the double authorization; its data is
// read without it.
func TestExness_RealAccount(t *testing.T) {
	f := newExnessFixture(t)
	f.server.SetDemo(false)
	_, err := f.open()
	require.ErrorIs(t, err, ErrExnessRealRefused)
	data := f.venue(WithExnessDataOnly())
	assert.False(t, data.Demo())
	f.venue(WithExnessReal())
}

// A read-only key reads everything; its first trade is refused (1002) as not
// supported, nothing opened: a read that succeeds proves no write permission.
func TestExness_ReadOnlyScope(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	s.SetScope(exnesstest.ScopeReadOnly)
	e := f.venue()
	awaitQuote(t, e)
	_, err := e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 1)
	require.ErrorIs(t, err, ErrNotSupported)
	apiErr, ok := exness.AsAPIError(err)
	require.True(t, ok)
	assert.True(t, apiErr.PermissionDenied())
	assert.Empty(t, s.Positions())
	assert.Empty(t, e.Owned())
}

// The streams cut, the position closed by its stop meanwhile (its event
// missed): the baseline after the reconnection finds it closed, its exits
// read from the history; no entry while the baseline isn't applied.
func TestExness_ReconnectFindsClosed(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	s.Quote("XAUUSD", 2000, 2000.2)
	e := f.venue()
	awaitQuote(t, e)
	orders, err := e.CreateOrderMarketProtected(model.SideTypeBuy, "XAUUSD", 1, 1990, 2020)
	require.NoError(t, err)
	position := s.Positions()[0].PositionID

	s.BlockStreams(true) // the streams can't reconnect meanwhile
	s.CutStreams()
	require.Eventually(t, func() bool {
		e.book.mu.RLock()
		defer e.book.mu.RUnlock()
		return !e.book.connected
	}, 5*time.Second, 10*time.Millisecond)
	require.ErrorIs(t, e.checkEntry("XAUUSD"), ErrExnessStale, "no entry without the stream")
	s.Quote("XAUUSD", 2020, 2020.2)
	s.TriggerStop(position) // by its take profit, the event unseen
	s.BlockStreams(false)

	require.Eventually(t, func() bool {
		tp, err := e.Order("XAUUSD", orders[1].ExchangeID)
		return err == nil && tp.Status == model.OrderStatusTypeFilled
	}, 10*time.Second, 20*time.Millisecond, "found closed by the baseline, its exit read from the history")
	sl, _ := e.Order("XAUUSD", orders[2].ExchangeID)
	assert.Equal(t, model.OrderStatusTypeCanceled, sl.Status)
	_, awaited := e.ExitsAwaited("XAUUSD")
	assert.False(t, awaited)
	require.Eventually(t, func() bool { return e.checkEntry("XAUUSD") == nil }, 10*time.Second, 20*time.Millisecond,
		"entries again once the baseline is applied")
}

// The candles of a subscription: the one in progress built from the ticks
// (Complete false), then, once it closes, the one of the history, sent
// complete even when the ticks missed some (the history wins), once.
func TestExness_CandlesSubscription(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	var mu sync.Mutex
	clock := time.Date(2026, 12, 29, 12, 3, 0, 0, time.UTC)
	s.SetClock(func() time.Time { mu.Lock(); defer mu.Unlock(); return clock })
	setClock := func(at time.Time) { mu.Lock(); clock = at; mu.Unlock() }
	open := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	s.SetCandles("XAUUSD", "M5", []exness.Candle{
		{Time: open.Add(-5 * time.Minute), Open: 1998, High: 2000, Low: 1997, Close: 1999, Volume: 9},
		{Time: open, Open: 1999, High: 2001, Low: 1999, Close: 2001, Volume: 2},
	})
	e := f.venue(WithExnessDataOnly())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	candles, _ := e.CandlesSubscription(ctx, "XAUUSD", "5m")

	s.Quote("XAUUSD", 2001, 2001.2)
	var partial model.Candle
	require.Eventually(t, func() bool {
		select {
		case partial = <-candles:
			return true
		default:
			s.Quote("XAUUSD", 2001, 2001.2)
			return false
		}
	}, 5*time.Second, 50*time.Millisecond)
	assert.False(t, partial.Complete)
	assert.Equal(t, open, partial.Time)
	assert.Equal(t, 2001.0, partial.Close)
	assert.Equal(t, 2001.2, partial.Metadata["ask"])

	// the history of the closed candle: a high the ticks never showed
	s.SetCandles("XAUUSD", "M5", []exness.Candle{
		{Time: open.Add(-5 * time.Minute), Open: 1998, High: 2000, Low: 1997, Close: 1999, Volume: 9},
		{Time: open, Open: 1999, High: 2004, Low: 1998.5, Close: 2003, Volume: 40},
	})
	setClock(open.Add(5*time.Minute + 3*time.Second))
	var closed model.Candle
	require.Eventually(t, func() bool {
		for {
			select {
			case c := <-candles:
				if c.Complete {
					closed = c
					return true
				}
			default:
				return false
			}
		}
	}, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, open, closed.Time)
	assert.Equal(t, 2004.0, closed.High, "the history's, not the ticks'")
	assert.Equal(t, 2003.0, closed.Close)
	assert.Equal(t, 40.0, closed.Volume)
	select {
	case c := <-candles:
		assert.False(t, c.Complete && c.Time.Equal(open), "a closed candle sent once")
	case <-time.After(1500 * time.Millisecond):
	}
}
