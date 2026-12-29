package exchange

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/model"
	"github.com/raykavin/xtrader/service"
	"github.com/raykavin/xtrader/tools/log"
)

// This file owns the account and the orders of the Exness adapter.
//
// The book is the state of the account: its open positions, its active
// orders and its money, rebuilt from the trading_state_snapshot of the events
// stream after every connection (the baseline: the stream has no replay), then
// changed by its transaction_events, and reconciled with the REST snapshot
// every poll interval. Until the baseline of a connection is applied the
// entries are refused (ErrExnessStale).
//
// Ownership. Neither a position nor an order of the API carries a magic
// number or a comment, so the agent's positions are the ones its own requests
// opened, as their transaction_events tell by the idempotency key of the
// request (client_request_id), and the ones its pending orders opened: kept
// in the journal on disk (and sent to the controller, see ExnessOwnership).
// Closing, cancelling and moving the stops only ever touch them: a manual
// position or another agent's is never acted on. A position of a request of
// the agent that turns out to be one held before (a netting account merging
// it with a position not the agent's) can't be told apart: the pair is
// isolated (ErrExnessIsolation), no entry until flat.
//
// The requests. Each mutating request is an intent written to the journal
// with its idempotency key before it is sent. Its acceptance (202) only means
// it is being processed: its result is the transaction_event of its key (it
// may arrive before the acceptance), or the status of its operation, polled
// meanwhile. A request whose answer is lost is sent again with the same key
// and body (the API answers the first operation, never executing it twice);
// still unknown after the confirmation timeout, the pair is unsettled: no
// request exposing it until the reconciliation tells the outcome. After a
// restart, an intent never acknowledged isn't sent again: its outcome is read
// from the snapshot and the history.
//
// Netting, over the agent's positions of a pair: a market order against the
// agent's net closes its opposite positions first in, first out, the last one
// partly, and only the rest opens a position; a protected entry (and an OCO)
// must open or add to the net, as its levels would protect nothing.
//
// ExchangeIDs: an entry is the position it opened (a market order) or its
// pending order, by their IDs when under 60 bits, else a surrogate kept in
// the journal; a leg is derived from its entry and generation, so the legs
// stored by a bot are found after it restarts.

const (
	exnessSurrogateBit = int64(1) << 60
	exnessLegBit       = int64(1) << 61
	exnessLegTP        = "tp"
	exnessLegSL        = "sl"
)

// exnessKnown is an order of the bot as the adapter knows it.
type exnessKnown struct {
	order     model.Order
	leg       string   // "", tp or sl
	entry     int64    // a leg: the ExchangeID of its entry
	orderID   string   // an entry: its pending order at the API
	positions []string // an entry: the positions it opened; a leg: the ones it protects
	closed    []string // a market order: the positions it closed
	gen       int
}

// exnessBook is the state of the account and of the agent's orders.
type exnessBook struct {
	journal *exnessJournal

	mu          sync.RWMutex
	connected   bool
	synced      bool
	syncedAt    time.Time
	state       *exness.AccountState
	positions   map[string]exness.Position
	orders      map[string]exness.Order
	owned       map[string]*exnessOwned
	ownedOrders map[string]*exnessOwnedOrder
	intents     map[string]*exnessIntent
	known       map[int64]*exnessKnown
	results     map[string]exness.Event
	waiters     map[string]chan struct{}
	deals       map[string][]exness.Deal // by position
	unsettled   map[string]string        // pair: the key of an intent of unknown outcome
	isolated    map[string]string        // pair: why
	awaited     map[string]time.Time     // position closed without its exits known: since
	pairLocks   map[string]*sync.Mutex
}

func newExnessBook(journal *exnessJournal) *exnessBook {
	return &exnessBook{journal: journal, positions: map[string]exness.Position{}, orders: map[string]exness.Order{},
		owned: map[string]*exnessOwned{}, ownedOrders: map[string]*exnessOwnedOrder{},
		intents: map[string]*exnessIntent{}, known: map[int64]*exnessKnown{}, results: map[string]exness.Event{},
		waiters: map[string]chan struct{}{}, deals: map[string][]exness.Deal{}, unsettled: map[string]string{},
		isolated: map[string]string{}, awaited: map[string]time.Time{}, pairLocks: map[string]*sync.Mutex{}}
}

// lockPair serializes the requests of a pair.
func (e *Exness) lockPair(pair string) func() {
	b := e.book
	b.mu.Lock()
	lock, ok := b.pairLocks[pair]
	if !ok {
		lock = &sync.Mutex{}
		b.pairLocks[pair] = lock
	}
	b.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// startTrading opens the journal, starts the events stream and waits for its
// baseline (or reads the snapshot), then reconciles the intents of a run
// before.
func (e *Exness) startTrading() error {
	journal, err := openExnessJournal(e.journalPath)
	if err != nil {
		return err
	}
	e.book = newExnessBook(journal)
	b := e.book
	if err := each(journal, journalOwned, func(o exnessOwned) {
		owned := o
		b.owned[o.PositionID] = &owned
	}); err != nil {
		return err
	}
	if err := each(journal, journalOrder, func(o exnessOwnedOrder) {
		order := o
		b.ownedOrders[o.OrderID] = &order
	}); err != nil {
		return err
	}
	if err := each(journal, journalIntent, func(i exnessIntent) {
		intent := i
		b.intents[i.Key] = &intent
	}); err != nil {
		return err
	}
	e.restoreKnown()
	e.wg.Add(2)
	go func() { defer e.wg.Done(); e.runEvents() }()
	go func() { defer e.wg.Done(); e.pollLoop() }()
	deadline := time.Now().Add(exnessBaselineWait)
	for time.Now().Before(deadline) {
		b.mu.RLock()
		synced := b.synced
		b.mu.RUnlock()
		if synced {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := e.reconcileSnapshot(); err != nil {
		return fmt.Errorf("exness: the snapshot of the account %s: %w", e.client.AccountID(), err)
	}
	e.reconcileIntents(true)
	return nil
}

// restoreKnown rebuilds the entries and legs of the positions owned still
// open, so that the orders stored by the bot are found after a restart.
func (e *Exness) restoreKnown() {
	b := e.book
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, owned := range b.owned {
		if owned.Closed != nil {
			continue
		}
		entry := &exnessKnown{order: model.Order{ExchangeID: owned.Entry, Pair: owned.Pair,
			Side: exnessSide(owned.Side), Type: model.OrderTypeMarket, Status: model.OrderStatusTypeFilled,
			CreatedAt: owned.Opened}, positions: []string{owned.PositionID}, orderID: owned.OrderID, gen: owned.Generation}
		if owned.OrderID != "" {
			entry.order.Type = model.OrderTypeLimit
		}
		b.known[owned.Entry] = entry
		for _, leg := range []string{exnessLegTP, exnessLegSL} {
			order := exnessLegOrder(leg, owned.Entry, owned.Generation, owned.Pair)
			b.known[order.ExchangeID] = &exnessKnown{order: order, leg: leg, entry: owned.Entry,
				positions: []string{owned.PositionID}, gen: owned.Generation}
		}
	}
	for _, order := range b.ownedOrders {
		b.known[order.Entry] = &exnessKnown{order: model.Order{ExchangeID: order.Entry, Pair: order.Pair,
			Type: model.OrderTypeLimit, Status: model.OrderStatusTypeNew, CreatedAt: order.Placed}, orderID: order.OrderID}
	}
}

// runEvents keeps the events of the account flowing into the book.
func (e *Exness) runEvents() {
	err := e.client.RunEvents(e.ctx, exness.StreamHandler{
		OnEvent: e.onEvent,
		OnState: func(state exness.StreamState) {
			b := e.book
			b.mu.Lock()
			b.connected = state.Connected
			if !state.Connected {
				b.synced = false // the next baseline first
			}
			b.mu.Unlock()
			if state.Err != nil && e.ctx.Err() == nil {
				log.Warnf("exness: the events stream of %s: %v", e.client.AccountID(), state.Err)
			}
		},
	}, exness.StreamOptions{Backoff: e.streamBackoff})
	if err != nil && e.ctx.Err() == nil {
		log.Errorf("exness: the events stream of %s stopped: %v", e.client.AccountID(), err)
	}
}

// pollLoop reconciles the book with the snapshot, and the intents of unknown
// outcome, every poll interval.
func (e *Exness) pollLoop() {
	ticker := time.NewTicker(e.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
		}
		if err := e.reconcileSnapshot(); err != nil {
			log.Warnf("exness: the snapshot of %s: %v", e.client.AccountID(), err)
			continue
		}
		e.reconcileIntents(false)
	}
}

// onEvent applies an event of the stream.
func (e *Exness) onEvent(event exness.Event) {
	switch event.Type {
	case exness.EventTradingSnapshot:
		if event.Snapshot != nil {
			e.applySnapshot(*event.Snapshot, true)
		}
	case exness.EventTransaction:
		e.applyTransaction(event)
	case exness.EventAccountState:
		if event.AccountState != nil {
			b := e.book
			b.mu.Lock()
			state := *event.AccountState
			b.state = &state
			b.mu.Unlock()
		}
	}
}

// reconcileSnapshot reads the snapshot of the account and applies it.
func (e *Exness) reconcileSnapshot() error {
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	snapshot, err := e.client.Snapshot(ctx)
	if err != nil {
		return err
	}
	e.applySnapshot(snapshot, false)
	return nil
}

// applySnapshot replaces the state of the account: the positions owned gone
// closed (their exits read from the history), the pending orders owned gone
// filled or cancelled. A baseline of the stream marks the book synced.
func (e *Exness) applySnapshot(snapshot exness.Snapshot, baseline bool) {
	b := e.book
	b.mu.Lock()
	positions := make(map[string]exness.Position, len(snapshot.Positions))
	for _, p := range snapshot.Positions {
		if p.State == "" || p.State == exness.PositionOpen {
			positions[p.PositionID] = p
		}
	}
	orders := make(map[string]exness.Order, len(snapshot.Orders))
	for _, o := range snapshot.Orders {
		orders[o.OrderID] = o
	}
	b.positions, b.orders = positions, orders
	state := snapshot.AccountState
	b.state = &state
	if baseline {
		b.synced, b.syncedAt = true, e.now()
	}
	var gone []*exnessOwned
	for _, owned := range b.owned {
		if _, open := positions[owned.PositionID]; !open && owned.Closed == nil {
			gone = append(gone, owned)
		}
	}
	var left []*exnessOwnedOrder
	for _, order := range b.ownedOrders {
		if _, active := orders[order.OrderID]; !active {
			left = append(left, order)
		}
	}
	for pair, reason := range b.isolated {
		if e.netLocked(pair) == 0 {
			log.Infof("exness: %s flat again: no longer isolated (%s)", pair, reason)
			delete(b.isolated, pair)
		}
	}
	b.mu.Unlock()
	for _, owned := range gone {
		e.closedOutside(owned)
	}
	for _, order := range left {
		e.pendingLeft(order)
	}
}

// netLocked returns the agent's net units of pair, under the lock.
func (e *Exness) netLocked(pair string) float64 {
	b := e.book
	symbol := e.catalog[pair]
	var net float64
	for id, owned := range b.owned {
		p, open := b.positions[id]
		if !open || owned.Pair != pair {
			continue
		}
		units := symbol.units(p.Volume)
		if p.Direction == exness.SideSell {
			units = -units
		}
		net += units
	}
	return net
}

// applyTransaction applies a transaction_event: the positions, orders and
// deals it changed, its result to its request (by its key).
func (e *Exness) applyTransaction(event exness.Event) {
	b := e.book
	key := event.RequestID()
	b.mu.Lock()
	intent := b.intents[key]
	if payload := event.Transaction; payload != nil {
		if payload.AccountState != nil {
			state := *payload.AccountState
			b.state = &state
		}
		for _, deal := range payload.Deals {
			if deal.PositionID != "" && !slices.ContainsFunc(b.deals[deal.PositionID],
				func(d exness.Deal) bool { return d.DealID == deal.DealID }) {
				b.deals[deal.PositionID] = append(b.deals[deal.PositionID], deal)
			}
		}
		for _, order := range payload.Orders {
			if order.State == exness.OrderPlaced {
				b.orders[order.OrderID] = order
			} else {
				delete(b.orders, order.OrderID)
			}
		}
		for _, p := range payload.Positions {
			_, held := b.positions[p.PositionID]
			_, ours := b.owned[p.PositionID]
			if intent != nil && event.Status == exness.EventSuccess && intent.Kind == intentOpen && !ours &&
				p.State != exness.PositionClosed {
				if held { // a position held before, not the agent's: merged by a netting account
					b.isolated[intent.Pair] = fmt.Sprintf("the position %s of the request %s was held before",
						p.PositionID, key)
					log.Errorf("exness: %v: %s", ErrExnessIsolation, b.isolated[intent.Pair])
				} else {
					e.ownLocked(p, key, "", intent.Pair)
				}
			}
			if p.State == exness.PositionClosed {
				delete(b.positions, p.PositionID)
			} else {
				b.positions[p.PositionID] = p
			}
		}
		// a pending order of the agent filled: its position is the agent's
		for _, order := range payload.Orders {
			owned, ok := b.ownedOrders[order.OrderID]
			if !ok || order.State != exness.OrderFilled || order.PositionID == "" {
				continue
			}
			if p, open := b.positions[order.PositionID]; open {
				if _, already := b.owned[order.PositionID]; !already {
					e.ownLocked(p, owned.Key, order.OrderID, owned.Pair)
				}
			}
		}
	}
	late := false
	if key != "" {
		b.results[key] = event
		if waiter, ok := b.waiters[key]; ok {
			close(waiter)
			delete(b.waiters, key)
		} else {
			delete(b.results, key) // nobody awaits it: its intent settled here
			late = intent != nil && intent.State == intentUnknown
		}
	}
	var gone []*exnessOwned
	if payload := event.Transaction; payload != nil {
		for _, p := range payload.Positions {
			if owned, ok := b.owned[p.PositionID]; ok && p.State == exness.PositionClosed && owned.Closed == nil {
				gone = append(gone, owned)
			}
		}
	}
	var left []*exnessOwnedOrder
	if payload := event.Transaction; payload != nil {
		for _, order := range payload.Orders {
			if owned, ok := b.ownedOrders[order.OrderID]; ok && order.State != exness.OrderPlaced &&
				order.State != exness.OrderPendingNew {
				left = append(left, owned)
			}
		}
	}
	b.mu.Unlock()
	if late { // the result of an intent of unknown outcome, late
		state := intentConfirmed
		if event.Status != exness.EventSuccess {
			state = intentRejected
		}
		e.settle(key, state, event.OperationID, "")
		log.Warnf("exness: %s settled late by its transaction_event: %s", key, state)
	}
	for _, owned := range gone {
		e.positionClosed(owned, event.Transaction)
	}
	for _, order := range left {
		e.pendingLeft(order)
	}
}

// ownLocked records a position as the agent's, under the lock: in the
// journal and to the controller.
func (e *Exness) ownLocked(p exness.Position, key, orderID, pair string) {
	b := e.book
	entry, err := e.idOf(p.PositionID)
	if err != nil {
		log.Errorf("exness: the position %s: %v", p.PositionID, err)
		return
	}
	if orderID != "" {
		if order, ok := b.ownedOrders[orderID]; ok {
			entry = order.Entry
		}
	}
	opened := e.now().UTC()
	if t, err := time.Parse(time.RFC3339Nano, p.CreateTime); err == nil {
		opened = t.UTC()
	}
	owned := &exnessOwned{PositionID: p.PositionID, Pair: pair, Side: p.Direction, Key: key, OrderID: orderID,
		Entry: entry, Opened: opened}
	b.owned[p.PositionID] = owned
	if err := b.journal.putOwned(*owned); err != nil {
		log.Errorf("exness: the journal: the position %s: %v", p.PositionID, err)
	}
	e.report(*owned)
}

// report sends the record of a position owned to the controller.
func (e *Exness) report(owned exnessOwned) {
	if e.onOwnership == nil {
		return
	}
	e.onOwnership(ExnessOwnership{AccountID: e.client.AccountID(), PositionID: owned.PositionID, Pair: owned.Pair,
		Side: owned.Side, OrderID: owned.OrderID, Key: owned.Key, Opened: owned.Opened, Closed: owned.Closed})
}

// positionClosed records a position owned closed by a transaction (its
// stop loss, its take profit, a close of the agent or of another hand): its
// legs resolved by the reason of its orders, else by the price of its exit.
func (e *Exness) positionClosed(owned *exnessOwned, payload *exness.TransactionPayload) {
	b := e.book
	b.mu.Lock()
	now := e.now().UTC()
	owned.Closed = &now
	if err := b.journal.putOwned(*owned); err != nil {
		log.Errorf("exness: the journal: the position %s: %v", owned.PositionID, err)
	}
	reason, exit := "", 0.0
	if payload != nil {
		for _, order := range payload.Orders {
			if order.PositionID == owned.PositionID && (order.Reason == exnessLegSL || order.Reason == exnessLegTP) {
				reason = order.Reason
			}
		}
		for _, deal := range payload.Deals {
			if deal.PositionID == owned.PositionID && deal.Type == "close" {
				exit, _ = strconv.ParseFloat(deal.Price, 64)
			}
		}
	}
	e.resolveLegsLocked(owned, reason, exit)
	b.mu.Unlock()
	e.report(*owned)
}

// closedOutside records a position owned found closed by a snapshot (its
// transaction missed, eg: the stream down): its exits read from the history.
func (e *Exness) closedOutside(owned *exnessOwned) {
	b := e.book
	b.mu.Lock()
	if owned.Closed != nil {
		b.mu.Unlock()
		return
	}
	now := e.now().UTC()
	owned.Closed = &now
	b.awaited[owned.PositionID] = now
	if err := b.journal.putOwned(*owned); err != nil {
		log.Errorf("exness: the journal: the position %s: %v", owned.PositionID, err)
	}
	b.mu.Unlock()
	e.report(*owned)
	go e.readExits(owned)
}

// readExits reads the exits of a position closed outside the bot from the
// history, then resolves its legs.
func (e *Exness) readExits(owned *exnessOwned) {
	ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
	defer cancel()
	deals, err := e.client.Deals(ctx, owned.Opened.Add(-time.Minute), e.now().Add(time.Minute))
	b := e.book
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		log.Warnf("exness: the exits of the position %s: %v", owned.PositionID, err)
		return
	}
	exit := 0.0
	for _, deal := range deals {
		if deal.PositionID != owned.PositionID {
			continue
		}
		if !slices.ContainsFunc(b.deals[deal.PositionID], func(d exness.Deal) bool { return d.DealID == deal.DealID }) {
			b.deals[deal.PositionID] = append(b.deals[deal.PositionID], deal)
		}
		if deal.Type == "close" {
			exit, _ = strconv.ParseFloat(deal.Price, 64)
		}
	}
	delete(b.awaited, owned.PositionID)
	e.resolveLegsLocked(owned, "", exit)
}

// resolveLegsLocked ends the legs of a position closed: the one of reason (or
// the one nearer the exit) FILLED, the other CANCELED; both CANCELED when the
// position was closed by the bot (its close order recorded it) or unknown.
func (e *Exness) resolveLegsLocked(owned *exnessOwned, reason string, exit float64) {
	b := e.book
	tp := b.known[exnessLegID(exnessLegTP, owned.Entry, owned.Generation)]
	sl := b.known[exnessLegID(exnessLegSL, owned.Entry, owned.Generation)]
	if tp == nil || sl == nil {
		return
	}
	if tp.order.Status != model.OrderStatusTypeNew || sl.order.Status != model.OrderStatusTypeNew {
		return // ended already
	}
	if reason == "" && exit > 0 && (tp.order.Price > 0 || sl.order.Price > 0) {
		dTP, dSL := math.Inf(1), math.Inf(1)
		if tp.order.Price > 0 {
			dTP = math.Abs(exit - tp.order.Price)
		}
		if sl.order.Price > 0 {
			dSL = math.Abs(exit - sl.order.Price)
		}
		if dTP < dSL {
			reason = exnessLegTP
		} else {
			reason = exnessLegSL
		}
	}
	now := e.now().UTC()
	for _, leg := range []*exnessKnown{tp, sl} {
		leg.order.UpdatedAt = now
		if leg.leg == reason && reason != "" {
			leg.order.Status = model.OrderStatusTypeFilled
			if exit > 0 {
				leg.order.Price = exit
			}
		} else {
			leg.order.Status = model.OrderStatusTypeCanceled
		}
	}
}

// pendingLeft records a pending order of the agent no longer active: filled
// (its position owned) or cancelled, from the book or the history.
func (e *Exness) pendingLeft(order *exnessOwnedOrder) {
	b := e.book
	b.mu.Lock()
	filled := false
	for id, owned := range b.owned {
		if owned.OrderID == order.OrderID {
			filled = true
			if known, ok := b.known[order.Entry]; ok {
				known.order.Status = model.OrderStatusTypeFilled
				known.positions = []string{id}
				known.order.UpdatedAt = e.now().UTC()
				if p, open := b.positions[id]; open {
					known.order.Price, _ = strconv.ParseFloat(p.OpenPrice, 64)
					known.order.Quantity = e.catalog[order.Pair].units(p.Volume)
				}
			}
			e.armLegsLocked(order.Entry, id, order.Pair)
		}
	}
	if !filled {
		if known, ok := b.known[order.Entry]; ok && known.order.Status == model.OrderStatusTypeNew {
			known.order.Status = model.OrderStatusTypeCanceled
			known.order.UpdatedAt = e.now().UTC()
			for _, leg := range []string{exnessLegTP, exnessLegSL} {
				if l, ok := b.known[exnessLegID(leg, order.Entry, known.gen)]; ok && l.order.Status == model.OrderStatusTypeNew {
					l.order.Status = model.OrderStatusTypeCanceled
					l.order.UpdatedAt = known.order.UpdatedAt
				}
			}
		}
	}
	delete(b.ownedOrders, order.OrderID)
	if err := b.journal.deleteOrder(order.OrderID); err != nil {
		log.Errorf("exness: the journal: the order %s: %v", order.OrderID, err)
	}
	b.mu.Unlock()
	now := e.now().UTC()
	e.reportMarker("order:"+order.OrderID, order.Pair, "", order.Key, order.Placed, &now)
}

// armLegsLocked points the legs of an entry at the position it opened.
func (e *Exness) armLegsLocked(entry int64, positionID, pair string) {
	b := e.book
	known, ok := b.known[entry]
	if !ok {
		return
	}
	for _, leg := range []string{exnessLegTP, exnessLegSL} {
		if l, ok := b.known[exnessLegID(leg, entry, known.gen)]; ok {
			l.positions = []string{positionID}
		}
	}
	if owned, ok := b.owned[positionID]; ok {
		owned.Entry, owned.Generation = entry, known.gen
		_ = b.journal.putOwned(*owned)
	}
}

// --- IDs ---

func exnessHash(key string, bit int64) int64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(key))
	return int64(hash.Sum64()&uint64(bit-1)) | bit
}

// idOf returns the ExchangeID of an external ID: itself under 60 bits, else
// its surrogate, kept in the journal.
func (e *Exness) idOf(external string) (int64, error) {
	value, err := strconv.ParseUint(external, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("exness: the ID %q isn't a number", external)
	}
	if value > 0 && value < uint64(exnessSurrogateBit) {
		return int64(value), nil
	}
	return e.book.journal.surrogate(external, exnessHash("exness:id:"+external, exnessSurrogateBit))
}

func exnessLegID(leg string, entry int64, gen int) int64 {
	key := "exness:" + leg + ":" + strconv.FormatInt(entry, 10)
	if gen > 0 {
		key += ":" + strconv.Itoa(gen)
	}
	return exnessHash(key, exnessLegBit)
}

func exnessGroupID(entry int64, gen int) int64 {
	return exnessHash("exness:group:"+strconv.FormatInt(entry, 10)+":"+strconv.Itoa(gen), exnessLegBit)
}

// exnessLegOrder returns a leg of the protection of entry, pending: its type
// LIMIT_MAKER for the take profit, STOP_LOSS for the stop loss.
func exnessLegOrder(leg string, entry int64, gen int, pair string) model.Order {
	group := exnessGroupID(entry, gen)
	order := model.Order{ExchangeID: exnessLegID(leg, entry, gen), Pair: pair, Type: model.OrderTypeLimitMaker,
		Status: model.OrderStatusTypeNew, GroupID: &group}
	if leg == exnessLegSL {
		order.Type = model.OrderTypeStopLoss
	}
	return order
}

func exnessSide(side string) model.SideType {
	if side == exness.SideSell {
		return model.SideTypeSell
	}
	return model.SideTypeBuy
}

func apiSide(side model.SideType) string {
	if side == model.SideTypeSell {
		return exness.SideSell
	}
	return exness.SideBuy
}

func oppositeSide(side string) string {
	if side == exness.SideBuy {
		return exness.SideSell
	}
	return exness.SideBuy
}

// --- requests ---

// newKey returns a new idempotency key of the agent.
func (e *Exness) newKey(kind string) string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	key := "xt-" + e.agent + "-" + kind + "-" + hex.EncodeToString(buf)
	if len(key) > 128 {
		key = key[:128]
	}
	return key
}

// exnessError maps an error of the API to the errors of the exchanges, its
// description kept.
func exnessError(err error) error {
	apiErr, ok := exness.AsAPIError(err)
	if !ok {
		return err
	}
	switch apiErr.Code {
	case exness.CodeTradingInvalidVolume, exness.CodeTradingVolumeTooSmall, exness.CodeTradingVolumeTooLarge,
		exness.CodeTradingInvalidVolumeStep, 5004:
		return fmt.Errorf("%w: %w", ErrInvalidQuantity, err)
	case exness.CodeTradingInvalidPriceLevels, exness.CodeRequestInvalidPrice:
		return fmt.Errorf("%w: %w", ErrInvalidProtection, err)
	case exness.CodeTradingInsufficientMargin, 5007:
		return fmt.Errorf("%w: %w", ErrInsufficientFunds, err)
	case exness.CodeRequestOrderNotFound, exness.CodeRequestPositionNotFound:
		return fmt.Errorf("%w: %w", ErrOrderNotFound, err)
	case exness.CodePermissionDenied, exness.CodeAccountDisabled, exness.CodeAccountCloseOnly,
		exness.CodeMarketTradeDisabled, exness.CodeMarketCloseOnly, 5008:
		return fmt.Errorf("%w: %w", ErrNotSupported, err)
	}
	return err
}

// eventError returns the error of a transaction_event not successful.
func eventError(event exness.Event) error {
	code := event.ErrorCode
	err := &exness.APIError{Status: 422, Code: code, Name: event.ErrorMessage, Description: event.Description,
		Operation: "operation " + event.OperationID}
	return exnessError(err)
}

// send sends a mutating request as an intent: written to the journal first,
// sent (again with the same key and body only while its answer is lost),
// then its result awaited from its transaction_event or its operation. It
// returns the event of its result; a refusal; or ErrOutcomeUnknown, the pair
// unsettled.
func (e *Exness) send(intent exnessIntent, do func(ctx context.Context, key string) (exness.Ack, error)) (exness.Event, error) {
	b := e.book
	now := e.now().UTC()
	intent.State, intent.Created, intent.Updated = intentSending, now, now
	waiter := make(chan struct{})
	b.mu.Lock()
	stored := intent
	b.intents[intent.Key] = &stored
	b.waiters[intent.Key] = waiter
	b.mu.Unlock()
	if err := b.journal.putIntent(intent); err != nil {
		e.forget(intent.Key)
		return exness.Event{}, fmt.Errorf("exness: the journal: the intent not written, nothing sent: %w", err)
	}
	var ack exness.Ack
	var err error
	ctx, cancel := context.WithTimeout(e.ctx, e.confirmTimeout)
	defer cancel()
	for attempt := 1; attempt <= 3; attempt++ {
		ack, err = do(ctx, intent.Key)
		if err == nil {
			break
		}
		apiErr, isAPI := exness.AsAPIError(err)
		if isAPI && !apiErr.Transient() {
			e.settle(intent.Key, intentRejected, "", err.Error())
			return exness.Event{}, exnessError(err)
		}
		if ctx.Err() != nil {
			break
		}
		time.Sleep(time.Duration(attempt) * 300 * time.Millisecond) // the same key: never executed twice
	}
	if err != nil {
		e.unknown(intent, err)
		return exness.Event{}, fmt.Errorf("%w: exness: %s %s: %v", ErrOutcomeUnknown, intent.Kind, intent.Pair, err)
	}
	e.settle(intent.Key, intentAccepted, ack.OperationID, "")
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	for {
		select {
		case <-waiter:
			b.mu.Lock()
			event := b.results[intent.Key]
			delete(b.results, intent.Key)
			b.mu.Unlock()
			if event.Status == exness.EventSuccess {
				e.settle(intent.Key, intentConfirmed, ack.OperationID, "")
				return event, nil
			}
			err := eventError(event)
			e.settle(intent.Key, intentRejected, ack.OperationID, err.Error())
			return event, err
		case <-poll.C:
			status, err := e.client.Operation(ctx, ack.OperationID)
			if err != nil || status.Status == exness.OperationPending {
				continue
			}
			if status.Status == exness.OperationRejected || status.Status == exness.OperationFailed {
				event := exness.Event{Type: exness.EventTransaction, OperationID: status.OperationID,
					Status: exness.EventRejected, ErrorCode: status.ErrorCode, ErrorMessage: status.ErrorMessage,
					Description: status.Description}
				err := eventError(event)
				e.settle(intent.Key, intentRejected, ack.OperationID, err.Error())
				e.forget(intent.Key)
				return event, err
			}
			// confirmed: its transaction_event awaited a little more for its payload
		case <-ctx.Done():
			e.forget(intent.Key)
			e.unknown(intent, ctx.Err())
			return exness.Event{}, fmt.Errorf("%w: exness: %s %s: no result in %s", ErrOutcomeUnknown, intent.Kind,
				intent.Pair, e.confirmTimeout)
		}
	}
}

// forget drops the waiter of a key.
func (e *Exness) forget(key string) {
	b := e.book
	b.mu.Lock()
	delete(b.waiters, key)
	b.mu.Unlock()
}

// settle records the state of an intent; an intent of unknown outcome
// settled closes its marker at the controller (see unknown).
func (e *Exness) settle(key, state, operationID, failure string) {
	b := e.book
	b.mu.Lock()
	intent, ok := b.intents[key]
	if !ok {
		b.mu.Unlock()
		return
	}
	previous := intent.State
	intent.State, intent.Updated = state, e.now().UTC()
	if operationID != "" {
		intent.OperationID = operationID
	}
	if failure != "" {
		intent.Error = failure
	}
	copied := *intent
	if state == intentConfirmed || state == intentRejected {
		if b.unsettled[intent.Pair] == key {
			delete(b.unsettled, intent.Pair)
		}
	}
	b.mu.Unlock()
	if err := b.journal.putIntent(copied); err != nil {
		log.Errorf("exness: the journal: the intent %s: %v", key, err)
	}
	if previous == intentUnknown && (state == intentConfirmed || state == intentRejected) {
		now := e.now().UTC()
		e.reportMarker("intent:"+key, copied.Pair, copied.Side, key, copied.Created, &now)
	}
}

// reportMarker tells the controller of a pending order (order:<id>) or an
// intent of unknown outcome (intent:<key>) of the agent, closed when it ends:
// what blocks a switch of its account while the controller can't see it.
func (e *Exness) reportMarker(id, pair, side, key string, opened time.Time, closed *time.Time) {
	if e.onOwnership == nil {
		return
	}
	if side == "" {
		side = exness.SideBuy
	}
	e.onOwnership(ExnessOwnership{AccountID: e.client.AccountID(), PositionID: id, Pair: pair, Side: side, Key: key,
		Opened: opened, Closed: closed})
}

// unknown records an intent of unknown outcome: its pair unsettled.
func (e *Exness) unknown(intent exnessIntent, cause error) {
	e.settle(intent.Key, intentUnknown, "", fmt.Sprint(cause))
	b := e.book
	b.mu.Lock()
	b.unsettled[intent.Pair] = intent.Key
	b.mu.Unlock()
	// told to the controller: no switch of the account of the agent while it's unknown
	e.reportMarker("intent:"+intent.Key, intent.Pair, intent.Side, intent.Key, intent.Created, nil)
	log.Errorf("exness: %s %s (%s): outcome unknown, the pair settles it first: %v", intent.Kind, intent.Pair,
		intent.Key, cause)
}

// reconcileIntents settles the intents of unknown outcome: by their
// operation while it's kept, else by the snapshot and the history; an intent
// never acknowledged isn't sent again. At the start, the ones pending
// acceptance too.
func (e *Exness) reconcileIntents(start bool) {
	b := e.book
	b.mu.RLock()
	var open []exnessIntent
	for _, intent := range b.intents {
		if intent.State == intentUnknown || (start && (intent.State == intentSending || intent.State == intentAccepted)) {
			open = append(open, *intent)
		}
	}
	b.mu.RUnlock()
	for _, intent := range open {
		e.reconcileIntent(intent)
	}
}

func (e *Exness) reconcileIntent(intent exnessIntent) {
	ctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
	defer cancel()
	if intent.OperationID != "" {
		status, err := e.client.Operation(ctx, intent.OperationID)
		switch {
		case err == nil && (status.Status == exness.OperationRejected || status.Status == exness.OperationFailed):
			e.settle(intent.Key, intentRejected, "", status.ErrorMessage)
			return
		case err == nil && status.Status == exness.OperationPending:
			return // still processing: read again on the next poll
		case err == nil && status.Status == exness.OperationConfirmed && intent.Kind != intentOpen &&
			intent.Kind != intentPending:
			e.settle(intent.Key, intentConfirmed, "", "")
			return
		}
	}
	switch intent.Kind {
	case intentOpen, intentPending:
		e.reconcileEntry(ctx, intent)
	case intentClose:
		b := e.book
		b.mu.RLock()
		p, open := b.positions[intent.Target]
		b.mu.RUnlock()
		if !open || volumeBelow(p.Volume, intent.Held) {
			e.settle(intent.Key, intentConfirmed, "", "")
		} else {
			e.settle(intent.Key, intentRejected, "", "not executed: the position is held as before")
		}
	default: // sltp, modify, cancel: read from the book by the order controller
		e.settle(intent.Key, intentRejected, "", "not acknowledged: the book holds the state")
	}
}

// volumeBelow reports whether the volume held now is under the one held
// when the close was asked: a part closed.
func volumeBelow(now, held string) bool {
	n, err1 := decimal.NewFromString(now)
	h, err2 := decimal.NewFromString(held)
	return err1 == nil && err2 == nil && n.LessThan(h)
}

// reconcileEntry settles an entry of unknown outcome from the history: the
// one deal opening a position not owned, of its instrument, side and volume,
// after it was asked, is its; none is no execution; several can't be told
// apart (the pair isolated).
func (e *Exness) reconcileEntry(ctx context.Context, intent exnessIntent) {
	b := e.book
	b.mu.RLock()
	settled := false
	for _, owned := range b.owned {
		settled = settled || owned.Key == intent.Key
	}
	for _, order := range b.ownedOrders {
		settled = settled || order.Key == intent.Key
	}
	b.mu.RUnlock()
	if settled { // its transaction_event told it, late
		e.settle(intent.Key, intentConfirmed, "", "")
		return
	}
	deals, err := e.client.Deals(ctx, intent.Created.Add(-time.Minute), e.now().Add(time.Minute))
	if err != nil {
		log.Warnf("exness: the reconciliation of %s: %v", intent.Key, err)
		return
	}
	b.mu.Lock()
	var candidates []exness.Deal
	for _, deal := range deals {
		at, _ := time.Parse(time.RFC3339Nano, deal.CreateTime)
		_, ours := b.owned[deal.PositionID]
		if deal.Type == "open" && !ours && deal.Instrument == intent.Pair && deal.Direction == intent.Side &&
			deal.Volume == intent.Volume && !at.Before(intent.Created.Add(-2*time.Second)) {
			candidates = append(candidates, deal)
		}
	}
	switch len(candidates) {
	case 0:
		b.mu.Unlock()
		e.settle(intent.Key, intentRejected, "", "no position opened by it in the history")
		return
	case 1:
		deal := candidates[0]
		p, open := b.positions[deal.PositionID]
		if !open {
			p = exness.Position{PositionID: deal.PositionID, Direction: deal.Direction, Instrument: deal.Instrument,
				Volume: deal.Volume, OpenPrice: deal.Price, CreateTime: deal.CreateTime}
		}
		e.ownLocked(p, intent.Key, "", intent.Pair)
		if !open {
			now := e.now().UTC()
			b.owned[deal.PositionID].Closed = &now
			_ = b.journal.putOwned(*b.owned[deal.PositionID])
		}
		b.mu.Unlock()
		log.Warnf("exness: %s settled from the history: the position %s", intent.Key, deal.PositionID)
		e.settle(intent.Key, intentConfirmed, "", "")
	default:
		b.isolated[intent.Pair] = fmt.Sprintf("the request %s matches %d positions", intent.Key, len(candidates))
		b.mu.Unlock()
		log.Errorf("exness: %v: %s", ErrExnessIsolation, b.isolated[intent.Pair])
		e.settle(intent.Key, intentRejected, "", "can't be told apart")
	}
}

// checkTrading refuses a trading call of a venue of data only.
func (e *Exness) checkTrading(call string) error {
	if e.dataOnly || e.book == nil {
		return e.errDataOnly(call)
	}
	return nil
}

// checkEntry refuses a request exposing pair (an entry, a pending order)
// while the data is stale, the book being rebuilt, the pair unsettled or
// isolated, the account close only.
func (e *Exness) checkEntry(pair string) error {
	b := e.book
	b.mu.RLock()
	synced, connected := b.synced, b.connected
	unsettled, isolated := b.unsettled[pair], b.isolated[pair]
	b.mu.RUnlock()
	switch {
	case e.closeOnly:
		return fmt.Errorf("%w: exness: the account is close only", ErrNotSupported)
	case isolated != "":
		return fmt.Errorf("%w: %s", ErrExnessIsolation, isolated)
	case unsettled != "":
		return fmt.Errorf("%w: exness: %s settles the request %s first", ErrOutcomeUnknown, pair, unsettled)
	case !connected || !synced:
		return fmt.Errorf("%w: the events stream down or its baseline not applied", ErrExnessStale)
	}
	if _, fresh := e.quote(pair); !fresh {
		return fmt.Errorf("%w: no fresh quote of %s", ErrExnessStale, pair)
	}
	return nil
}

// ownedOf returns the agent's open positions of pair on side ("" for both),
// oldest first.
func (e *Exness) ownedOf(pair, side string) []exness.Position {
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	var out []exness.Position
	for id, owned := range b.owned {
		p, open := b.positions[id]
		if !open || owned.Pair != pair || (side != "" && p.Direction != side) {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreateTime != out[j].CreateTime {
			return out[i].CreateTime < out[j].CreateTime
		}
		return out[i].PositionID < out[j].PositionID
	})
	return out
}

// --- Broker ---

// Account returns the cash of the account (equity less the margin used) and
// the agent's net units per asset; an account state not read is an error,
// never a zero balance.
func (e *Exness) Account() (model.Account, error) {
	if err := e.checkTrading("Account"); err != nil {
		return model.Account{}, err
	}
	free, used, err := e.cash()
	if err != nil {
		return model.Account{}, err
	}
	balances := []model.Balance{{Asset: e.currency, Free: free, Lock: used}}
	for _, name := range e.symbols {
		net := e.net(name)
		if net == 0 {
			continue
		}
		balances = append(balances, model.Balance{Asset: e.assets[name].BaseAsset, Free: net, Leverage: e.leverage})
	}
	return model.Account{Balances: balances}, nil
}

// cash returns the free cash and the margin used of the account.
func (e *Exness) cash() (free, used float64, err error) {
	b := e.book
	b.mu.RLock()
	state := b.state
	b.mu.RUnlock()
	if state == nil {
		return 0, 0, fmt.Errorf("%w: the state of the account not read", ErrExnessStale)
	}
	equity, err1 := decimal.NewFromString(state.Equity)
	margin, err2 := decimal.NewFromString(state.UsedMargin)
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("exness: the state of the account unreadable: %+v", *state)
	}
	return equity.Sub(margin).InexactFloat64(), margin.InexactFloat64(), nil
}

// net returns the agent's net units of pair.
func (e *Exness) net(pair string) float64 {
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	return e.netLocked(pair)
}

// Position returns the agent's net units of pair (negative when short) and
// the free cash in the account currency.
func (e *Exness) Position(pair string) (asset, quote float64, err error) {
	if err := e.checkTrading("Position"); err != nil {
		return 0, 0, err
	}
	free, _, err := e.cash()
	if err != nil {
		return 0, 0, err
	}
	return e.net(pair), free, nil
}

// HeldPosition returns the agent's net position of pair, from the book.
func (e *Exness) HeldPosition(pair string) (model.SideType, float64, bool) {
	if e.book == nil {
		return "", 0, false
	}
	if _, ok := e.catalog[pair]; !ok {
		return "", 0, false
	}
	b := e.book
	b.mu.RLock()
	synced := b.state != nil
	b.mu.RUnlock()
	if !synced {
		return "", 0, false
	}
	net := e.net(pair)
	switch {
	case net > 0:
		return model.SideTypeBuy, net, true
	case net < 0:
		return model.SideTypeSell, -net, true
	}
	return "", 0, true
}

// Order returns an order of the bot as the book knows it.
func (e *Exness) Order(pair string, id int64) (model.Order, error) {
	if err := e.checkTrading("Order"); err != nil {
		return model.Order{}, err
	}
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	known, ok := b.known[id]
	if !ok || known.order.Pair != pair {
		return model.Order{}, fmt.Errorf("%w: %d of %s", ErrOrderNotFound, id, pair)
	}
	return known.order, nil
}

// OrderSince returns an order of the bot: from the book, the journal kept the
// positions and orders of the runs before.
func (e *Exness) OrderSince(pair string, id int64, _ time.Time) (model.Order, error) {
	return e.Order(pair, id)
}

// remember records an order of the bot.
func (e *Exness) remember(known *exnessKnown) {
	b := e.book
	b.mu.Lock()
	b.known[known.order.ExchangeID] = known
	b.mu.Unlock()
}

// marketNet sends a market order against the agent's net: its opposite
// positions closed first in, first out, then the rest opened (unless reduce),
// with stop and profit when protected. It returns the order and the legs.
func (e *Exness) marketNet(side model.SideType, pair string, size float64, reduce bool, stop, profit float64) (model.Order, []model.Order, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return model.Order{}, nil, err
	}
	unlock := e.lockPair(pair)
	defer unlock()
	if _, _, err := symbol.volume(size); err != nil && !reduce {
		return model.Order{}, nil, err
	}
	want := decimal.NewFromFloat(size).Div(symbol.contract)
	now := e.now().UTC()
	order := model.Order{Pair: pair, Side: side, Type: model.OrderTypeMarket, Status: model.OrderStatusTypeFilled,
		CreatedAt: now, UpdatedAt: now}
	var closed []string
	var notional, filled decimal.Decimal
	for _, p := range e.ownedOf(pair, oppositeSide(apiSide(side))) {
		if !want.IsPositive() {
			break
		}
		held, _ := decimal.NewFromString(p.Volume)
		volume := ""
		closing := held
		if want.LessThan(held) {
			steps := want.Div(symbol.step).Floor()
			closing = steps.Mul(symbol.step)
			if !closing.IsPositive() {
				break
			}
			volume = closing.StringFixed(max(int32(0), -symbol.step.Exponent()))
		}
		event, err := e.send(exnessIntent{Key: e.newKey("close"), Kind: intentClose, Pair: pair, Side: apiSide(side),
			Volume: volume, Target: p.PositionID, Held: p.Volume, Method: "DELETE"}, func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.ClosePosition(ctx, p.PositionID, volume, key)
		})
		if err != nil {
			if len(closed) == 0 {
				return model.Order{}, nil, err
			}
			log.Errorf("exness: %s: closed %v, then: %v", pair, closed, err)
			break
		}
		price := exitPrice(event, p.PositionID)
		closed = append(closed, p.PositionID)
		notional = notional.Add(price.Mul(closing))
		filled = filled.Add(closing)
		want = want.Sub(closing)
	}
	var legs []model.Order
	if want.IsPositive() && !reduce {
		volume, lots, err := symbol.volume(want.Mul(symbol.contract).InexactFloat64())
		if err != nil {
			if filled.IsZero() {
				return model.Order{}, nil, err
			}
		} else if err := e.checkEntry(pair); err != nil {
			if filled.IsZero() {
				return model.Order{}, nil, err
			}
			log.Warnf("exness: %s: the rest not opened: %v", pair, err)
		} else {
			key := e.newKey("open")
			request := exness.OpenPositionRequest{Instrument: pair, Side: apiSide(side), Volume: volume,
				StopLossPrice: symbol.price(stop), TakeProfitPrice: symbol.price(profit)}
			event, err := e.send(exnessIntent{Key: key, Kind: intentOpen, Pair: pair, Side: apiSide(side), Volume: volume,
				Stop: request.StopLossPrice, Profit: request.TakeProfitPrice, Method: "POST"},
				func(ctx context.Context, key string) (exness.Ack, error) {
					return e.client.OpenPosition(ctx, request, key)
				})
			if err != nil {
				if filled.IsZero() {
					return model.Order{}, nil, err
				}
				log.Errorf("exness: %s: closed %v, the rest not opened: %v", pair, closed, err)
			} else if positionID, price, opened := e.openedBy(event, key); positionID != "" {
				entry, _ := e.idOf(positionID)
				order.ExchangeID = entry
				notional = notional.Add(price.Mul(opened))
				filled = filled.Add(opened)
				if !opened.Equal(lots) {
					log.Warnf("exness: %s: asked %s lots, filled %s", pair, lots, opened)
				}
				legs = e.legsOf(entry, 0, pair, side, opened.Mul(symbol.contract).InexactFloat64(), stop, profit,
					[]string{positionID})
			} else {
				return model.Order{}, nil, fmt.Errorf("%w: exness: the position opened by %s not in its result",
					ErrOutcomeUnknown, key)
			}
		}
	}
	if filled.IsZero() {
		if reduce {
			return model.Order{}, nil, ErrNothingToReduce
		}
		return model.Order{}, nil, fmt.Errorf("%w: nothing filled", ErrInvalidQuantity)
	}
	if order.ExchangeID == 0 {
		order.ExchangeID, _ = e.idOf(closed[0])
	}
	order.Quantity = filled.Mul(symbol.contract).InexactFloat64()
	order.Price = notional.Div(filled).Round(int32(symbol.digits)).InexactFloat64()
	e.remember(&exnessKnown{order: order, closed: closed})
	return order, legs, nil
}

// exitPrice returns the price of the close deal of a position in a result.
func exitPrice(event exness.Event, positionID string) decimal.Decimal {
	if event.Transaction != nil {
		for _, deal := range event.Transaction.Deals {
			if deal.PositionID == positionID && deal.Type == "close" {
				price, _ := decimal.NewFromString(deal.Price)
				return price
			}
		}
	}
	return decimal.Zero
}

// openedBy returns the position a result of an open opened, its price and
// its volume.
func (e *Exness) openedBy(event exness.Event, key string) (string, decimal.Decimal, decimal.Decimal) {
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	if event.Transaction == nil {
		return "", decimal.Zero, decimal.Zero
	}
	for _, p := range event.Transaction.Positions {
		if owned, ok := b.owned[p.PositionID]; ok && owned.Key == key {
			price, _ := decimal.NewFromString(p.OpenPrice)
			volume, _ := decimal.NewFromString(p.Volume)
			return p.PositionID, price, volume
		}
	}
	return "", decimal.Zero, decimal.Zero
}

// legsOf records and returns the legs of the protection of an entry.
func (e *Exness) legsOf(entry int64, gen int, pair string, side model.SideType, size, stop, profit float64,
	positions []string) []model.Order {
	exit := model.SideTypeSell
	if side == model.SideTypeSell {
		exit = model.SideTypeBuy
	}
	var legs []model.Order
	symbol := e.catalog[pair]
	now := e.now().UTC()
	for _, leg := range []struct {
		name  string
		level float64
	}{{exnessLegTP, profit}, {exnessLegSL, stop}} {
		order := exnessLegOrder(leg.name, entry, gen, pair)
		order.Side, order.Quantity, order.CreatedAt, order.UpdatedAt = exit, size, now, now
		if leg.level > 0 {
			order.Price, _ = strconv.ParseFloat(symbol.price(leg.level), 64)
		}
		known := &exnessKnown{order: order, leg: leg.name, entry: entry, positions: positions, gen: gen}
		if leg.level == 0 {
			known.order.Status = model.OrderStatusTypeCanceled // no level: no leg
		}
		if leg.name == exnessLegSL && stop > 0 {
			price := order.Price
			known.order.Stop = &price
		}
		e.remember(known)
		if leg.level > 0 {
			legs = append(legs, known.order)
		}
	}
	return legs
}

// CreateOrderMarket sends a market order against the agent's net.
func (e *Exness) CreateOrderMarket(side model.SideType, pair string, size float64) (model.Order, error) {
	if err := e.checkTrading("CreateOrderMarket"); err != nil {
		return model.Order{}, err
	}
	order, _, err := e.marketNet(side, pair, size, false, 0, 0)
	return order, err
}

// CreateOrderMarketReduce only reduces the agent's net: ErrNothingToReduce
// when it holds nothing opposite.
func (e *Exness) CreateOrderMarketReduce(side model.SideType, pair string, size float64) (model.Order, error) {
	if err := e.checkTrading("CreateOrderMarketReduce"); err != nil {
		return model.Order{}, err
	}
	order, _, err := e.marketNet(side, pair, size, true, 0, 0)
	return order, err
}

// CreateOrderMarketQuote sends a market order of an amount in the account
// currency, sized by the price and the point value.
func (e *Exness) CreateOrderMarketQuote(side model.SideType, pair string, quote float64) (model.Order, error) {
	if err := e.checkTrading("CreateOrderMarketQuote"); err != nil {
		return model.Order{}, err
	}
	tick, fresh := e.quote(pair)
	if !fresh {
		return model.Order{}, fmt.Errorf("%w: no fresh quote of %s", ErrExnessStale, pair)
	}
	value, err := e.PointValue(pair)
	if err != nil {
		return model.Order{}, err
	}
	price := tick.Ask
	if side == model.SideTypeSell {
		price = tick.Bid
	}
	return e.CreateOrderMarket(side, pair, quote/(price*value))
}

// checkProtectedEntry refuses a protected entry against the agent's net:
// its levels would protect nothing.
func (e *Exness) checkProtectedEntry(side model.SideType, pair string) error {
	net := e.net(pair)
	if (side == model.SideTypeBuy && net < 0) || (side == model.SideTypeSell && net > 0) {
		return fmt.Errorf("%w: exness: a protected entry against the net of %s", ErrNotSupported, pair)
	}
	return nil
}

// CreateOrderMarketProtected opens a position with its stop loss and take
// profit in the same request.
func (e *Exness) CreateOrderMarketProtected(side model.SideType, pair string, size, stop, profit float64) ([]model.Order, error) {
	if err := e.checkTrading("CreateOrderMarketProtected"); err != nil {
		return nil, err
	}
	if err := e.checkProtectedEntry(side, pair); err != nil {
		return nil, err
	}
	if err := e.checkEntry(pair); err != nil {
		return nil, err
	}
	order, legs, err := e.marketNet(side, pair, size, false, stop, profit)
	if err != nil {
		return nil, err
	}
	return append([]model.Order{order}, legs...), nil
}

// placePending places a limit or stop order, with its levels.
func (e *Exness) placePending(kind string, side model.SideType, pair string, size, price, stop, profit float64) ([]model.Order, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return nil, err
	}
	volume, lots, err := symbol.volume(size)
	if err != nil {
		return nil, err
	}
	if err := e.checkEntry(pair); err != nil {
		return nil, err
	}
	unlock := e.lockPair(pair)
	defer unlock()
	key := e.newKey(kind)
	request := exness.PendingOrderRequest{Instrument: pair, Side: apiSide(side), Type: kind, Volume: volume,
		Price: symbol.price(price), StopLossPrice: symbol.price(stop), TakeProfitPrice: symbol.price(profit)}
	event, err := e.send(exnessIntent{Key: key, Kind: intentPending, Pair: pair, Side: request.Side, Volume: volume,
		Price: request.Price, Stop: request.StopLossPrice, Profit: request.TakeProfitPrice, Method: "POST"},
		func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.PlaceOrder(ctx, request, key)
		})
	if err != nil {
		return nil, err
	}
	var orderID string
	if event.Transaction != nil {
		for _, o := range event.Transaction.Orders {
			if o.OrderType == kind && o.Instrument == pair {
				orderID = o.OrderID
			}
		}
	}
	if orderID == "" {
		return nil, fmt.Errorf("%w: exness: the order placed by %s not in its result", ErrOutcomeUnknown, key)
	}
	entry, err := e.idOf(orderID)
	if err != nil {
		return nil, err
	}
	now := e.now().UTC()
	b := e.book
	owned := &exnessOwnedOrder{OrderID: orderID, Pair: pair, Key: key, Entry: entry, Placed: now}
	b.mu.Lock()
	b.ownedOrders[orderID] = owned
	b.mu.Unlock()
	if err := b.journal.putOrder(*owned); err != nil {
		log.Errorf("exness: the journal: the order %s: %v", orderID, err)
	}
	e.reportMarker("order:"+orderID, pair, request.Side, key, now, nil)
	priced, _ := strconv.ParseFloat(request.Price, 64)
	order := model.Order{ExchangeID: entry, Pair: pair, Side: side, Type: model.OrderTypeLimit,
		Status: model.OrderStatusTypeNew, Price: priced, Quantity: lots.Mul(symbol.contract).InexactFloat64(),
		CreatedAt: now, UpdatedAt: now}
	if kind == exness.OrderStop {
		order.Type = model.OrderTypeStopLoss
		order.Stop = &priced
	}
	e.remember(&exnessKnown{order: order, orderID: orderID})
	legs := e.legsOf(entry, 0, pair, side, order.Quantity, stop, profit, nil)
	return append([]model.Order{order}, legs...), nil
}

// CreateOrderLimitProtected places a limit order with its levels.
func (e *Exness) CreateOrderLimitProtected(side model.SideType, pair string, size, limit, stop, profit float64) ([]model.Order, error) {
	if err := e.checkTrading("CreateOrderLimitProtected"); err != nil {
		return nil, err
	}
	if err := e.checkProtectedEntry(side, pair); err != nil {
		return nil, err
	}
	return e.placePending(exness.OrderLimit, side, pair, size, limit, stop, profit)
}

// CreateOrderStopProtected places a stop order with its levels.
func (e *Exness) CreateOrderStopProtected(side model.SideType, pair string, size, level, stop, profit float64) ([]model.Order, error) {
	if err := e.checkTrading("CreateOrderStopProtected"); err != nil {
		return nil, err
	}
	if err := e.checkProtectedEntry(side, pair); err != nil {
		return nil, err
	}
	return e.placePending(exness.OrderStop, side, pair, size, level, stop, profit)
}

// CreateOrderLimit places a limit order.
func (e *Exness) CreateOrderLimit(side model.SideType, pair string, size, limit float64) (model.Order, error) {
	if err := e.checkTrading("CreateOrderLimit"); err != nil {
		return model.Order{}, err
	}
	orders, err := e.placePending(exness.OrderLimit, side, pair, size, limit, 0, 0)
	if err != nil {
		return model.Order{}, err
	}
	return orders[0], nil
}

// CreateOrderStop places a sell stop order, as the MT5 adapter does.
func (e *Exness) CreateOrderStop(pair string, size, limit float64) (model.Order, error) {
	if err := e.checkTrading("CreateOrderStop"); err != nil {
		return model.Order{}, err
	}
	orders, err := e.placePending(exness.OrderStop, model.SideTypeSell, pair, size, limit, 0, 0)
	if err != nil {
		return model.Order{}, err
	}
	return orders[0], nil
}

// sltpOrderOf returns the sltp order of a position in the book.
func (e *Exness) sltpOrderOf(positionID string) (exness.Order, bool) {
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, o := range b.orders {
		if o.OrderType == exness.OrderSLTP && o.PositionID == positionID {
			return o, true
		}
	}
	return exness.Order{}, false
}

// setLevels sets the levels of a position: its sltp order changed, or one
// placed. "" removes a level.
func (e *Exness) setLevels(pair, positionID string, stop, profit *string) error {
	if order, ok := e.sltpOrderOf(positionID); ok {
		_, err := e.send(exnessIntent{Key: e.newKey("modify"), Kind: intentModify, Pair: pair, Target: order.OrderID,
			Method: "PATCH"}, func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.ModifyOrder(ctx, order.OrderID, exness.ModifyOrderRequest{StopLossPrice: stop,
				TakeProfitPrice: profit}, key)
		})
		return err
	}
	request := exness.SLTPOrderRequest{PositionID: positionID, Type: exness.OrderSLTP}
	if stop != nil {
		request.StopLossPrice = *stop
	}
	if profit != nil {
		request.TakeProfitPrice = *profit
	}
	if request.StopLossPrice == "" && request.TakeProfitPrice == "" {
		return nil // nothing to remove
	}
	_, err := e.send(exnessIntent{Key: e.newKey("sltp"), Kind: intentSLTP, Pair: pair, Target: positionID,
		Stop: request.StopLossPrice, Profit: request.TakeProfitPrice, Method: "POST"},
		func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.PlaceOrder(ctx, request, key)
		})
	return err
}

// levelsOf returns the levels of a position from its sltp order.
func (e *Exness) levelsOf(positionID string) (stop, profit float64) {
	if order, ok := e.sltpOrderOf(positionID); ok {
		if order.StopLossPrice != nil {
			stop, _ = strconv.ParseFloat(*order.StopLossPrice, 64)
		}
		if order.TakeProfitPrice != nil {
			profit, _ = strconv.ParseFloat(*order.TakeProfitPrice, 64)
		}
	}
	return stop, profit
}

// CreateOrderOCO protects the agent's positions held on the side opposite to
// side: profit at price, stop at stop (stopLimit ignored), returning the legs.
func (e *Exness) CreateOrderOCO(side model.SideType, pair string, size, price, stop, stopLimit float64) ([]model.Order, error) {
	if err := e.checkTrading("CreateOrderOCO"); err != nil {
		return nil, err
	}
	symbol, err := e.symbol(pair)
	if err != nil {
		return nil, err
	}
	held := oppositeSide(apiSide(side))
	positions := e.ownedOf(pair, held)
	if len(positions) == 0 {
		return nil, fmt.Errorf("%w: exness: no position of %s to protect", ErrNotSupported, pair)
	}
	unlock := e.lockPair(pair)
	defer unlock()
	stopText, profitText := symbol.price(stop), symbol.price(price)
	var ids []string
	for _, p := range positions {
		if err := e.setLevels(pair, p.PositionID, &stopText, &profitText); err != nil {
			return nil, err
		}
		ids = append(ids, p.PositionID)
	}
	b := e.book
	b.mu.Lock()
	owned := b.owned[positions[0].PositionID]
	entry, gen := owned.Entry, owned.Generation+1
	for _, id := range ids {
		if o, ok := b.owned[id]; ok {
			o.Generation = gen
			_ = b.journal.putOwned(*o)
		}
	}
	b.mu.Unlock()
	return e.legsOf(entry, gen, pair, exnessSide(held), size, stop, price, ids), nil
}

// Cancel cancels a pending entry (its legs with it) or removes the
// protection of a leg, both its levels.
func (e *Exness) Cancel(order model.Order) error {
	if err := e.checkTrading("Cancel"); err != nil {
		return err
	}
	b := e.book
	b.mu.RLock()
	known, ok := b.known[order.ExchangeID]
	var copied exnessKnown
	if ok {
		copied = *known
	}
	b.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %d", ErrOrderNotFound, order.ExchangeID)
	}
	unlock := e.lockPair(order.Pair)
	defer unlock()
	if copied.order.Status != model.OrderStatusTypeNew {
		return fmt.Errorf("%w: %d is %s", ErrOrderNotOpen, order.ExchangeID, copied.order.Status)
	}
	if copied.leg == "" {
		if copied.orderID == "" {
			return fmt.Errorf("%w: %d isn't pending", ErrOrderNotOpen, order.ExchangeID)
		}
		_, err := e.send(exnessIntent{Key: e.newKey("cancel"), Kind: intentCancel, Pair: order.Pair,
			Target: copied.orderID, Method: "DELETE"}, func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.CancelOrder(ctx, copied.orderID, key)
		})
		return err
	}
	none := ""
	for _, positionID := range copied.positions {
		if err := e.setLevels(order.Pair, positionID, &none, &none); err != nil {
			return err
		}
	}
	if len(copied.positions) == 0 { // the legs of a pending entry: its levels removed
		pending := e.pendingOrderOf(copied.entry)
		if pending != "" {
			_, err := e.send(exnessIntent{Key: e.newKey("modify"), Kind: intentModify, Pair: order.Pair,
				Target: pending, Method: "PATCH"}, func(ctx context.Context, key string) (exness.Ack, error) {
				return e.client.ModifyOrder(ctx, pending, exness.ModifyOrderRequest{StopLossPrice: &none,
					TakeProfitPrice: &none}, key)
			})
			if err != nil {
				return err
			}
		}
	}
	b.mu.Lock()
	now := e.now().UTC()
	for _, leg := range []string{exnessLegTP, exnessLegSL} {
		if l, ok := b.known[exnessLegID(leg, copied.entry, copied.gen)]; ok && l.order.Status == model.OrderStatusTypeNew {
			l.order.Status, l.order.UpdatedAt = model.OrderStatusTypeCanceled, now
		}
	}
	b.mu.Unlock()
	return nil
}

// UpdateProtection moves a leg to level, the other kept.
func (e *Exness) UpdateProtection(leg model.Order, level float64) (model.Order, error) {
	if err := e.checkTrading("UpdateProtection"); err != nil {
		return model.Order{}, err
	}
	symbol, err := e.symbol(leg.Pair)
	if err != nil {
		return model.Order{}, err
	}
	b := e.book
	b.mu.RLock()
	known, ok := b.known[leg.ExchangeID]
	var copied exnessKnown
	if ok {
		copied = *known
	}
	b.mu.RUnlock()
	if !ok || copied.leg == "" {
		return model.Order{}, fmt.Errorf("%w: the leg %d", ErrOrderNotFound, leg.ExchangeID)
	}
	if copied.order.Status != model.OrderStatusTypeNew {
		return model.Order{}, fmt.Errorf("%w: the leg %d is %s", ErrOrderNotOpen, leg.ExchangeID, copied.order.Status)
	}
	unlock := e.lockPair(leg.Pair)
	defer unlock()
	text := symbol.price(level)
	var stop, profit *string
	if copied.leg == exnessLegSL {
		stop = &text
	} else {
		profit = &text
	}
	if len(copied.positions) > 0 {
		for _, positionID := range copied.positions {
			if err := e.setLevels(leg.Pair, positionID, stop, profit); err != nil {
				return model.Order{}, err
			}
		}
	} else if pending := e.pendingOrderOf(copied.entry); pending != "" {
		if _, err := e.send(exnessIntent{Key: e.newKey("modify"), Kind: intentModify, Pair: leg.Pair,
			Target: pending, Method: "PATCH"}, func(ctx context.Context, key string) (exness.Ack, error) {
			return e.client.ModifyOrder(ctx, pending, exness.ModifyOrderRequest{StopLossPrice: stop,
				TakeProfitPrice: profit}, key)
		}); err != nil {
			return model.Order{}, err
		}
	}
	b.mu.Lock()
	moved := b.known[leg.ExchangeID]
	moved.order.Price, _ = strconv.ParseFloat(text, 64)
	if moved.leg == exnessLegSL {
		price := moved.order.Price
		moved.order.Stop = &price
	}
	moved.order.UpdatedAt = e.now().UTC()
	result := moved.order
	b.mu.Unlock()
	return result, nil
}

// UpdateLimit moves a pending limit order to limit.
func (e *Exness) UpdateLimit(order model.Order, limit float64) (model.Order, error) {
	if err := e.checkTrading("UpdateLimit"); err != nil {
		return model.Order{}, err
	}
	symbol, err := e.symbol(order.Pair)
	if err != nil {
		return model.Order{}, err
	}
	b := e.book
	b.mu.RLock()
	known, ok := b.known[order.ExchangeID]
	var orderID string
	if ok {
		orderID = known.orderID
	}
	b.mu.RUnlock()
	if !ok || orderID == "" || known.order.Status != model.OrderStatusTypeNew {
		return model.Order{}, fmt.Errorf("%w: %d isn't a pending order", ErrOrderNotOpen, order.ExchangeID)
	}
	text := symbol.price(limit)
	if _, err := e.send(exnessIntent{Key: e.newKey("modify"), Kind: intentModify, Pair: order.Pair, Target: orderID,
		Price: text, Method: "PATCH"}, func(ctx context.Context, key string) (exness.Ack, error) {
		return e.client.ModifyOrder(ctx, orderID, exness.ModifyOrderRequest{Price: &text}, key)
	}); err != nil {
		return model.Order{}, err
	}
	b.mu.Lock()
	known.order.Price, _ = strconv.ParseFloat(text, 64)
	known.order.UpdatedAt = e.now().UTC()
	result := known.order
	b.mu.Unlock()
	return result, nil
}

// ClosesProtected tells that closing a position removes its protection with
// it (its sltp order cancelled).
func (e *Exness) ClosesProtected() bool { return true }

// LiveProtection returns a leg as the book holds it now: its level of the
// sltp order of its position, the most protective over several; true when it
// protects an open position.
func (e *Exness) LiveProtection(leg model.Order) (model.Order, bool, error) {
	if err := e.checkTrading("LiveProtection"); err != nil {
		return model.Order{}, false, err
	}
	b := e.book
	b.mu.RLock()
	known, ok := b.known[leg.ExchangeID]
	var copied exnessKnown
	if ok {
		copied = *known
	}
	b.mu.RUnlock()
	if !ok || copied.leg == "" {
		return model.Order{}, false, fmt.Errorf("%w: the leg %d", ErrOrderNotFound, leg.ExchangeID)
	}
	live := copied.order
	protects := false
	best := 0.0
	for _, positionID := range copied.positions {
		b.mu.RLock()
		p, open := b.positions[positionID]
		b.mu.RUnlock()
		if !open {
			continue
		}
		protects = true
		stop, profit := e.levelsOf(positionID)
		level := profit
		if copied.leg == exnessLegSL {
			level = stop
		}
		if level == 0 {
			continue
		}
		if best == 0 || (copied.leg == exnessLegSL && ((p.Direction == exness.SideBuy && level > best) ||
			(p.Direction == exness.SideSell && level < best))) {
			best = level
		}
	}
	if best > 0 {
		live.Price = best
		if copied.leg == exnessLegSL {
			live.Stop = &best
		}
	}
	return live, protects, nil
}

// SetStop puts a stop loss at stop on the agent's positions held on side of
// pair (their take profit kept), returning the legs.
func (e *Exness) SetStop(side model.SideType, pair string, size, stop float64) ([]model.Order, error) {
	if err := e.checkTrading("SetStop"); err != nil {
		return nil, err
	}
	symbol, err := e.symbol(pair)
	if err != nil {
		return nil, err
	}
	positions := e.ownedOf(pair, apiSide(side))
	if len(positions) == 0 {
		return nil, fmt.Errorf("%w: exness: no position of %s held on %s", ErrNotSupported, pair, side)
	}
	unlock := e.lockPair(pair)
	defer unlock()
	text := symbol.price(stop)
	var ids []string
	profit := 0.0
	for _, p := range positions {
		_, tp := e.levelsOf(p.PositionID)
		if tp > 0 {
			profit = tp
		}
		if err := e.setLevels(pair, p.PositionID, &text, nil); err != nil {
			return nil, err
		}
		ids = append(ids, p.PositionID)
	}
	b := e.book
	b.mu.Lock()
	owned := b.owned[positions[0].PositionID]
	entry, gen := owned.Entry, owned.Generation+1
	for _, id := range ids {
		if o, ok := b.owned[id]; ok {
			old := o.Generation
			o.Generation = gen
			_ = b.journal.putOwned(*o)
			for _, leg := range []string{exnessLegTP, exnessLegSL} { // the old legs end
				if l, ok := b.known[exnessLegID(leg, o.Entry, old)]; ok && l.order.Status == model.OrderStatusTypeNew {
					l.order.Status, l.order.UpdatedAt = model.OrderStatusTypeCanceled, e.now().UTC()
				}
			}
		}
	}
	b.mu.Unlock()
	return e.legsOf(entry, gen, pair, side, size, stop, profit, ids), nil
}

// PositionCosts returns the costs of the agent's position of pair as a
// distance of its price: its negative swap and twice its commission, over
// its units and the point value; unknown without the point value.
func (e *Exness) PositionCosts(pair string) service.PositionCosts {
	if e.book == nil {
		return service.PositionCosts{}
	}
	value, err := e.PointValue(pair)
	if err != nil || value <= 0 {
		return service.PositionCosts{}
	}
	symbol := e.catalog[pair]
	var cost decimal.Decimal
	var units float64
	for _, p := range e.ownedOf(pair, "") {
		swap, _ := decimal.NewFromString(orZero(p.Swap))
		commission, _ := decimal.NewFromString(orZero(p.Commission))
		if swap.IsNegative() {
			cost = cost.Add(swap.Neg())
		}
		cost = cost.Add(commission.Abs().Mul(decimal.NewFromInt(2)))
		units += symbol.units(p.Volume)
	}
	if units == 0 {
		return service.PositionCosts{}
	}
	return service.PositionCosts{Price: cost.InexactFloat64() / (units * value), Known: true}
}

func orZero(text string) string {
	if text == "" {
		return "0"
	}
	return text
}

// PointValue returns the value in the account currency of a move of 1 of the
// price of pair for 1 unit of its asset: 1 when quoted in the account
// currency. The API tells no tick value, and no rate of exchange is read by
// the bot: another currency is an error.
func (e *Exness) PointValue(pair string) (float64, error) {
	symbol, err := e.symbol(pair)
	if err != nil {
		return 0, err
	}
	if e.currency != "" && symbol.quote == e.currency {
		return 1, nil
	}
	return 0, fmt.Errorf("exness: the point value of %s (quoted in %s) in the account currency %q: the API tells "+
		"no tick value", pair, symbol.quote, e.currency)
}

// AccountSummary returns the account as the API reports it; false while its
// state isn't read.
func (e *Exness) AccountSummary() (service.AccountSummary, bool) {
	if e.book == nil {
		return service.AccountSummary{}, false
	}
	b := e.book
	b.mu.RLock()
	state := b.state
	b.mu.RUnlock()
	if state == nil {
		return service.AccountSummary{}, false
	}
	balance, err1 := decimal.NewFromString(state.Balance)
	equity, err2 := decimal.NewFromString(state.Equity)
	margin, err3 := decimal.NewFromString(state.UsedMargin)
	if err1 != nil || err2 != nil || err3 != nil {
		return service.AccountSummary{}, false
	}
	return service.AccountSummary{Currency: e.currency, Balance: balance.InexactFloat64(),
		Equity: equity.InexactFloat64(), Profit: equity.Sub(balance).InexactFloat64(),
		Margin: margin.InexactFloat64(), FreeMargin: equity.Sub(margin).InexactFloat64()}, true
}

// ClosedProfit returns the profit of the positions a close order closed, in
// the account currency, the commissions included: false while their exits
// aren't known.
func (e *Exness) ClosedProfit(close, _ model.Order) (float64, bool) {
	if e.book == nil {
		return 0, false
	}
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	known, ok := b.known[close.ExchangeID]
	if !ok {
		return 0, false
	}
	positions := known.closed
	if known.leg != "" {
		positions = known.positions
	}
	if len(positions) == 0 {
		return 0, false
	}
	var total decimal.Decimal
	for _, id := range positions {
		found := false
		for _, deal := range b.deals[id] {
			if deal.Type != "close" {
				continue
			}
			found = true
			if deal.Profit != nil {
				amount, _ := decimal.NewFromString(orZero(deal.Profit.Amount))
				total = total.Add(amount)
			}
			commission, _ := decimal.NewFromString(orZero(deal.Commission))
			total = total.Add(commission)
		}
		if !found {
			return 0, false
		}
	}
	return total.InexactFloat64(), true
}

// OpenPosition returns the agent's net position of pair: its side, units,
// average open price and open profit (at the quote it closes at), false when
// flat or unknown.
func (e *Exness) OpenPosition(pair string) (MT5OpenPosition, bool) {
	if e.book == nil {
		return MT5OpenPosition{}, false
	}
	symbol, ok := e.catalog[pair]
	if !ok {
		return MT5OpenPosition{}, false
	}
	positions := e.ownedOf(pair, "")
	if len(positions) == 0 {
		return MT5OpenPosition{}, false
	}
	net := e.net(pair)
	if net == 0 {
		return MT5OpenPosition{}, false
	}
	side := exness.SideBuy
	if net < 0 {
		side = exness.SideSell
	}
	tick, fresh := e.quote(pair)
	var units, notional, profit float64
	value, valueErr := e.PointValue(pair)
	for _, p := range positions {
		if p.Direction != side {
			continue
		}
		u := symbol.units(p.Volume)
		price, _ := strconv.ParseFloat(p.OpenPrice, 64)
		units += u
		notional += u * price
		if fresh && valueErr == nil {
			exit := tick.Bid
			move := exit - price
			if side == exness.SideSell {
				exit = tick.Ask
				move = price - exit
			}
			profit += move * u * value
		}
	}
	if units == 0 {
		return MT5OpenPosition{}, false
	}
	return MT5OpenPosition{Side: exnessSide(side), Quantity: units, Entry: notional / units, Profit: profit,
		Currency: e.currency}, true
}

// ExitsAwaited reports whether a position of the agent on pair closed
// without its exits known yet (eg: closed while the stream was down), since
// when.
func (e *Exness) ExitsAwaited(pair string) (time.Time, bool) {
	if e.book == nil {
		return time.Time{}, false
	}
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	var since time.Time
	var found bool
	for id, at := range b.awaited {
		if owned, ok := b.owned[id]; ok && owned.Pair == pair && (!found || at.Before(since)) {
			since, found = at, true
		}
	}
	return since, found
}

// FillPositions returns the position a fill opened and the ones it closed,
// as known to this run.
func (e *Exness) FillPositions(fill model.Order) (int64, []int64, bool) {
	if e.book == nil {
		return 0, nil, false
	}
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	known, ok := b.known[fill.ExchangeID]
	if !ok {
		return 0, nil, false
	}
	ids := func(external []string) []int64 {
		var out []int64
		for _, id := range external {
			if owned, ok := b.owned[id]; ok {
				out = append(out, owned.Entry)
			}
		}
		return out
	}
	if known.leg != "" {
		return 0, ids(known.positions), true
	}
	var opened int64
	if len(known.positions) > 0 || known.orderID == "" && fill.ExchangeID != 0 {
		for _, owned := range b.owned {
			if owned.Entry == fill.ExchangeID {
				opened = owned.Entry
			}
		}
	}
	return opened, ids(known.closed), true
}

// Owned returns the agent's positions kept by the journal, for the
// controller and the tests.
func (e *Exness) Owned() []ExnessOwnership {
	if e.book == nil {
		return nil
	}
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]ExnessOwnership, 0, len(b.owned))
	for _, owned := range b.owned {
		out = append(out, ExnessOwnership{AccountID: e.client.AccountID(), PositionID: owned.PositionID,
			Pair: owned.Pair, Side: owned.Side, OrderID: owned.OrderID, Key: owned.Key, Opened: owned.Opened,
			Closed: owned.Closed})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PositionID < out[j].PositionID })
	return out
}

// pendingOrderOf returns the pending order at the API of an entry, "" when
// it isn't pending.
func (e *Exness) pendingOrderOf(entry int64) string {
	b := e.book
	b.mu.RLock()
	defer b.mu.RUnlock()
	if known, ok := b.known[entry]; ok && known.order.Status == model.OrderStatusTypeNew {
		return known.orderID
	}
	return ""
}
