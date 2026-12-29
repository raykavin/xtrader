package exchange

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/tools/log"
)

// This file owns the candles of the Exness adapter. The closed candles are
// the ones of the history of the API (price_type=both): the bid prices, timed
// at their open in UTC, each carrying the ask and the spread of its close in
// Metadata["ask"] and Metadata["spread"], as the MT5 adapter does. The ticks
// stream may leave ticks out, so a candle built from the ticks is only the
// candle in progress: once it closes (its end plus exnessCloseGrace on the
// clock of the venue) the subscription reads it from the history and sends
// that one, complete, then the ones missed while a stream was down. A closed
// candle is sent once, in order, never sent again changed.

// exnessPeriod returns the timeframe of the API and the duration of a
// timeframe of the bot.
func exnessPeriod(timeframe string) (string, time.Duration, error) {
	api, ok := exnessTimeframes[timeframe]
	if !ok {
		return "", 0, fmt.Errorf("exness: the timeframe %q isn't supported", timeframe)
	}
	period, err := timeframeDuration(timeframe)
	if err != nil {
		return "", 0, err
	}
	return api, period, nil
}

// timeframeDuration returns the duration of a timeframe of the bot.
func timeframeDuration(timeframe string) (time.Duration, error) {
	switch timeframe {
	case "1d":
		return 24 * time.Hour, nil
	case "1w":
		return 7 * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(timeframe)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("exness: the timeframe %q", timeframe)
	}
	return d, nil
}

// candleOf converts a candle of both sides, complete when its end is past
// the grace.
func (e *Exness) candleOf(pair string, symbol exnessSymbol, c exness.CandleSides, period time.Duration,
	now time.Time) model.Candle {
	round := func(v float64) float64 {
		f, _ := decimal.NewFromFloat(v).Round(int32(symbol.digits)).Float64()
		return f
	}
	candle := model.Candle{Pair: pair, Time: c.Time.UTC(), UpdatedAt: c.Time.UTC().Add(period),
		Open: round(c.Bid.Open), High: round(c.Bid.High), Low: round(c.Bid.Low), Close: round(c.Bid.Close),
		Volume: c.Volume, Complete: !c.Time.Add(period).After(now.Add(-exnessCloseGrace))}
	ask := round(c.Ask.Close)
	if ask <= 0 {
		ask = candle.Close
	}
	candle.Metadata = map[string]float64{"ask": ask, "spread": round(ask - candle.Close)}
	if !candle.Complete {
		candle.UpdatedAt = now.UTC()
	}
	return candle
}

// CandlesByLimit returns the last limit complete candles of pair, oldest
// first, read from the history in pages of the most a request may ask.
func (e *Exness) CandlesByLimit(ctx context.Context, pair, timeframe string, limit int) ([]model.Candle, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return nil, err
	}
	api, period, err := exnessPeriod(timeframe)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, nil
	}
	now := e.now()
	var candles []model.Candle
	from := now
	for len(candles) < limit {
		count := min(limit-len(candles)+1, e.maxCandle)
		page, err := e.client.CandlesBoth(ctx, exness.CandlesQuery{Instrument: pair, Timeframe: api, From: from,
			Count: -count})
		if err != nil {
			return nil, fmt.Errorf("exness: the candles of %s: %w", pair, err)
		}
		var complete []model.Candle
		for _, c := range page {
			candle := e.candleOf(pair, symbol, c, period, now)
			if candle.Complete && (len(candles) == 0 || candle.Time.Before(candles[0].Time)) {
				complete = append(complete, candle)
			}
		}
		candles = append(complete, candles...)
		if len(page) < count || len(page) == 0 {
			break // the start of the history
		}
		from = page[0].Time.Add(-time.Second)
	}
	if len(candles) > limit {
		candles = candles[len(candles)-limit:]
	}
	return candles, nil
}

// CandlesByPeriod returns the complete candles of pair opened in [start,
// end), oldest first.
func (e *Exness) CandlesByPeriod(ctx context.Context, pair, timeframe string, start, end time.Time) ([]model.Candle, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return nil, err
	}
	api, period, err := exnessPeriod(timeframe)
	if err != nil {
		return nil, err
	}
	now := e.now()
	var candles []model.Candle
	span := time.Duration(e.maxCandle) * period
	for from := start; from.Before(end); from = from.Add(span) {
		to := from.Add(span)
		if to.After(end) {
			to = end
		}
		page, err := e.client.CandlesBoth(ctx, exness.CandlesQuery{Instrument: pair, Timeframe: api, From: from,
			To: to})
		if err != nil {
			return nil, fmt.Errorf("exness: the candles of %s: %w", pair, err)
		}
		for _, c := range page {
			if candle := e.candleOf(pair, symbol, c, period, now); candle.Complete {
				candles = append(candles, candle)
			}
		}
	}
	sort.SliceStable(candles, func(i, j int) bool { return candles[i].Time.Before(candles[j].Time) })
	return candles, nil
}

// exnessSubscription is a subscription to the candles of a pair: the candle
// in progress built from the ticks, the closed ones from the history.
type exnessSubscription struct {
	pair      string
	timeframe string
	api       string
	period    time.Duration
	symbol    exnessSymbol

	mu         sync.Mutex
	current    *model.Candle // in progress, from the ticks
	dirty      bool
	lastClosed time.Time // the open of the last candle sent complete
	checkAfter time.Time // the history read again after it, none closed (eg: the market closed)
}

// onTick updates the candles in progress of the subscriptions of the tick's
// instrument.
func (e *Exness) onTick(tick exness.Tick) {
	e.mu.RLock()
	subs := e.subscriptions[tick.Instrument]
	e.mu.RUnlock()
	for _, sub := range subs {
		sub.add(tick)
	}
}

// add folds a tick into the candle in progress: a tick of an older candle
// is left to the history.
func (s *exnessSubscription) add(tick exness.Tick) {
	open := s.openOf(tick.Time)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !open.After(s.lastClosed) {
		return // a candle closed already: the history tells it
	}
	round := func(v float64) float64 {
		f, _ := decimal.NewFromFloat(v).Round(int32(s.symbol.digits)).Float64()
		return f
	}
	bid, ask := round(tick.Bid), round(tick.Ask)
	switch {
	case s.current == nil || open.After(s.current.Time):
		s.current = &model.Candle{Pair: s.pair, Time: open, Open: bid, High: bid, Low: bid, Close: bid}
	case open.Before(s.current.Time):
		return
	}
	c := s.current
	c.High, c.Low, c.Close = max(c.High, bid), min(c.Low, bid), bid
	c.Volume++
	c.UpdatedAt = tick.Time.UTC()
	c.Metadata = map[string]float64{"ask": ask, "spread": round(ask - bid)}
	s.dirty = true
}

// openOf returns the open of the candle of an instant: aligned to the period
// in UTC (a day or a week by the history's own open, see aligned).
func (s *exnessSubscription) openOf(t time.Time) time.Time {
	return t.UTC().Truncate(s.period)
}

// CandlesSubscription sends the candles of pair: the candle in progress each
// time it changes (Complete false), then each candle complete once, read
// from the history after it closes, the ones missed meanwhile included.
func (e *Exness) CandlesSubscription(ctx context.Context, pair, timeframe string) (chan model.Candle, chan error) {
	out := make(chan model.Candle)
	errs := make(chan error, 1)
	symbol, err := e.symbol(pair)
	if err == nil {
		_, _, err = exnessPeriod(timeframe)
	}
	if err != nil {
		errs <- err
		close(out)
		close(errs)
		return out, errs
	}
	api, period, _ := exnessPeriod(timeframe)
	sub := &exnessSubscription{pair: pair, timeframe: timeframe, api: api, period: period, symbol: symbol}
	e.mu.Lock()
	if e.subscriptions == nil {
		e.subscriptions = map[string][]*exnessSubscription{}
	}
	e.subscriptions[pair] = append(e.subscriptions[pair], sub)
	e.mu.Unlock()
	go func() {
		defer close(out)
		defer close(errs)
		defer e.unsubscribe(sub)
		e.subscribe(ctx, sub, out)
	}()
	return out, errs
}

func (e *Exness) unsubscribe(sub *exnessSubscription) {
	e.mu.Lock()
	defer e.mu.Unlock()
	subs := e.subscriptions[sub.pair]
	for i, s := range subs {
		if s == sub {
			e.subscriptions[sub.pair] = append(subs[:i:i], subs[i+1:]...)
			return
		}
	}
}

// subscribe runs a subscription: the last closed candle read first, then
// every second the candle in progress sent when changed and the closed ones
// read from the history.
func (e *Exness) subscribe(ctx context.Context, sub *exnessSubscription, out chan<- model.Candle) {
	send := func(candle model.Candle) bool {
		select {
		case out <- candle:
			return true
		case <-ctx.Done():
			return false
		case <-e.ctx.Done():
			return false
		}
	}
	for {
		last, err := e.CandlesByLimit(ctx, sub.pair, sub.timeframe, 1)
		if err == nil {
			sub.mu.Lock()
			if len(last) > 0 {
				sub.lastClosed = last[len(last)-1].Time
			} else {
				sub.lastClosed = sub.openOf(e.now()).Add(-sub.period)
			}
			sub.mu.Unlock()
			break
		}
		log.Warnf("exness: the candles of %s: %v", sub.pair, err)
		select {
		case <-ctx.Done():
			return
		case <-e.ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.ctx.Done():
			return
		case <-ticker.C:
		}
		for _, candle := range e.closedSince(ctx, sub) {
			if !send(candle) {
				return
			}
		}
		sub.mu.Lock()
		var partial *model.Candle
		if sub.dirty && sub.current != nil && sub.current.Time.After(sub.lastClosed) {
			copied := *sub.current
			copied.Metadata = map[string]float64{"ask": sub.current.Metadata["ask"],
				"spread": sub.current.Metadata["spread"]}
			partial = &copied
			sub.dirty = false
		}
		sub.mu.Unlock()
		if partial != nil && !send(*partial) {
			return
		}
	}
}

// closedSince reads the candles closed after the last one sent, from the
// history, once their end is past the grace; nothing when none closed or the
// history doesn't answer (read again on the next second).
func (e *Exness) closedSince(ctx context.Context, sub *exnessSubscription) []model.Candle {
	now := e.now()
	sub.mu.Lock()
	last := sub.lastClosed
	sub.mu.Unlock()
	next := last.Add(sub.period)
	if next.Add(sub.period).After(now.Add(-exnessCloseGrace)) || now.Before(sub.checkAfter) {
		return nil // the candle after the last one sent hasn't closed
	}
	candles, err := e.CandlesByPeriod(ctx, sub.pair, sub.timeframe, next, now)
	if err != nil {
		log.Warnf("exness: the closed candles of %s: %v", sub.pair, err)
		return nil
	}
	var closed []model.Candle
	sub.mu.Lock()
	defer sub.mu.Unlock()
	for _, candle := range candles {
		if candle.Time.After(sub.lastClosed) {
			closed = append(closed, candle)
			sub.lastClosed = candle.Time
		}
	}
	if sub.current != nil && !sub.current.Time.After(sub.lastClosed) {
		sub.current, sub.dirty = nil, false // closed: the history's candle sent instead
	}
	if len(closed) == 0 { // none in the history yet, or the market closed: not every second
		sub.checkAfter = now.Add(min(sub.period, time.Minute) / 4)
	}
	return closed
}
