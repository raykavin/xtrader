package exchange

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/model"
)

// This file checks, with simulated quotes and a controlled clock, that the
// Exness venue gives what a trigger on the touch of an EMA needs: closed
// candles only for the EMA, the bid and the ask of each tick, refused when
// stale, and a market order executed at the side's price. The trigger is the
// test's own (emaTouch), no strategy of the agents: nothing here is enabled
// on any account.

// tickReader is the optional contract of a venue telling its last bid and
// ask: declared in the test, never in the service interfaces.
type tickReader interface {
	LastTick(pair string) (bid, ask float64, at time.Time, err error)
}

var _ tickReader = (*Exness)(nil)

// testClock is the clock of the simulator and of the venue, moved by the
// test only.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// emaOf returns the EMA of period of closes, seeded with their first simple
// average.
func emaOf(closes []float64, period int) float64 {
	if len(closes) < period {
		return 0
	}
	ema := 0.0
	for _, c := range closes[:period] {
		ema += c / float64(period)
	}
	alpha := 2 / float64(period+1)
	for _, c := range closes[period:] {
		ema += alpha * (c - ema)
	}
	return ema
}

// emaTouch is a trigger of the tests on the touch of a reference: a buy when
// the ask reaches it from above, a sell when the bid reaches it from below,
// between two samples (crossed between them included); once per candle; none
// while an execution is pending.
type emaTouch struct {
	ema     float64 // of the closed candles, fixed during the candle
	side    model.SideType
	prev    float64 // the last price of its side sampled
	fired   bool
	pending bool
}

// arm sets the reference of a new candle, its side, its trigger again.
func (t *emaTouch) arm(ema float64, side model.SideType) {
	t.ema, t.side, t.prev, t.fired = ema, side, 0, false
}

// sample takes a tick: whether it triggers, and the price it was observed at
// (the ask of a buy, the bid of a sell).
func (t *emaTouch) sample(bid, ask float64) (bool, float64) {
	price := ask
	if t.side == model.SideTypeSell {
		price = bid
	}
	prev := t.prev
	t.prev = price
	if t.fired || t.pending || prev == 0 {
		return false, 0
	}
	touched := (t.side == model.SideTypeBuy && prev > t.ema && price <= t.ema) ||
		(t.side == model.SideTypeSell && prev < t.ema && price >= t.ema)
	if touched {
		t.fired = true
	}
	return touched, price
}

// The touch of an EMA on the Exness venue with simulated quotes: the EMA of
// the closed candles only, fixed during the candle; the ask for a buy (a bid
// under the EMA with the ask above it doesn't trigger), the bid for a sell; a
// cross between two samples triggering; once per signal; nothing while the
// execution is pending; the price observed and the price executed both told;
// a stale quote never sampled; the reference of the next candle from the
// candle closed.
func TestExness_EMATouchWithSimulatedQuotes(t *testing.T) {
	f := newExnessFixture(t)
	s := f.server
	clock := &testClock{now: time.Date(2026, 12, 29, 14, 0, 30, 0, time.UTC)}
	s.SetClock(clock.Now)
	start := clock.Now().Truncate(time.Minute)
	closed := []exness.Candle{}
	for i := range 10 { // closes 2000 … 2009: EMA(5) = 2007
		price := 2000 + float64(i)
		closed = append(closed, exness.Candle{Time: start.Add(time.Duration(i-10) * time.Minute), Open: price - 0.5,
			High: price + 0.5, Low: price - 1, Close: price})
	}
	forming := exness.Candle{Time: start, Open: 2009, High: 5000, Low: 2000, Close: 5000} // never in the EMA
	s.SetCandles("XAUUSD", "M1", append(append([]exness.Candle{}, closed...), forming))
	s.Quote("XAUUSD", 2009, 2009.2)
	e := f.venue(WithExnessStaleAfter(5 * time.Second))
	awaitQuote(t, e)
	var reader tickReader = e

	reference := func() float64 {
		t.Helper()
		candles, err := e.CandlesByLimit(context.Background(), "XAUUSD", "1m", 20)
		require.NoError(t, err)
		closes := make([]float64, 0, len(candles))
		for _, c := range candles {
			require.True(t, c.Complete, "closed candles only")
			closes = append(closes, c.Close)
		}
		return emaOf(closes, 5)
	}
	ema := reference()
	require.InDelta(t, 2007.0, ema, 1e-9, "the forming candle left out")

	// tick sends a quote and waits for the venue to hold it, a tenth of a
	// second later than the last one
	tick := func(bid, ask float64) {
		t.Helper()
		clock.Add(100 * time.Millisecond)
		s.Quote("XAUUSD", bid, ask)
		require.Eventually(t, func() bool {
			b, a, _, err := reader.LastTick("XAUUSD")
			return err == nil && b == bid && a == ask
		}, 5*time.Second, 5*time.Millisecond)
	}
	trigger := &emaTouch{}
	trigger.arm(ema, model.SideTypeBuy)
	sample := func(bid, ask float64) (bool, float64) {
		t.Helper()
		tick(bid, ask)
		b, a, _, err := reader.LastTick("XAUUSD")
		require.NoError(t, err)
		return trigger.sample(b, a)
	}

	fired, _ := sample(2009, 2009.2)
	assert.False(t, fired, "above")
	fired, _ = sample(2006.9, 2007.1)
	assert.False(t, fired, "the bid under the EMA, the ask above it: a buy takes the ask")
	fired, _ = sample(2008, 2008.2)
	assert.False(t, fired)
	assert.InDelta(t, 2007.0, reference(), 1e-9, "fixed during the candle, whatever the ticks")

	fired, observed := sample(2005, 2005.2) // from 2008.2 to 2005.2: crossed between the samples
	require.True(t, fired)
	assert.Equal(t, 2005.2, observed, "the ask of a buy")

	// the execution pending: no trigger, whatever crosses meanwhile
	trigger.pending = true
	release := make(chan struct{})
	type execution struct {
		order model.Order
		err   error
	}
	done := make(chan execution, 1)
	go func() {
		<-release
		order, err := e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 1)
		done <- execution{order, err}
	}()
	for _, q := range [][2]float64{{2008, 2008.2}, {2006, 2006.2}, {2009, 2009.2}, {2004, 2004.2}} {
		fired, _ = sample(q[0], q[1])
		assert.False(t, fired, "pending: %v", q)
	}
	tick(2005.5, 2005.7) // the market moved before the order reached it
	before := len(s.Mutations())
	close(release)
	var result execution
	select {
	case result = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the order never answered")
	}
	trigger.pending = false
	require.NoError(t, result.err)
	assert.Equal(t, model.OrderStatusTypeFilled, result.order.Status)
	assert.Equal(t, 2005.7, result.order.Price, "executed at the ask of the market then")
	assert.InDelta(t, 0.5, result.order.Price-observed, 1e-9, "observed 2005.2, executed 2005.7: told apart")
	assert.Len(t, s.Mutations(), before+1, "one order for one signal")
	fired, _ = sample(2008, 2008.2)
	assert.False(t, fired)
	fired, _ = sample(2006, 2006.2)
	assert.False(t, fired, "once per signal: the candle's trigger spent")

	// the next candle: its reference from the candle closed, its trigger armed again
	clock.Add(time.Minute)
	closed = append(closed, exness.Candle{Time: start, Open: 2009, High: 2009.5, Low: 2000.5, Close: 2001})
	s.SetCandles("XAUUSD", "M1", append(append([]exness.Candle{}, closed...),
		exness.Candle{Time: start.Add(time.Minute), Open: 2001, High: 2001, Low: 2001, Close: 2001}))
	ema = reference()
	require.InDelta(t, 2005.0, ema, 1e-9, "2007 + (2001 − 2007) / 3")
	trigger.arm(ema, model.SideTypeSell)
	fired, _ = sample(2004, 2004.2)
	assert.False(t, fired, "under the EMA")
	fired, _ = sample(2004.9, 2005.1)
	assert.False(t, fired, "the ask over the EMA, the bid under it: a sell takes the bid")
	fired, observed = sample(2005.3, 2005.5)
	require.True(t, fired)
	assert.Equal(t, 2005.3, observed, "the bid of a sell")
	order, err := e.CreateOrderMarket(model.SideTypeSell, "XAUUSD", 1)
	require.NoError(t, err)
	assert.Equal(t, 2005.3, order.Price, "executed at the bid")

	// stale: never sampled, never an old price as current
	clock.Add(10 * time.Second)
	_, _, _, err = reader.LastTick("XAUUSD")
	assert.True(t, errors.Is(err, ErrExnessStale), "%v", err)
	_, err = e.CreateOrderMarket(model.SideTypeBuy, "XAUUSD", 1)
	assert.Error(t, err, "no entry on a stale quote")
}
