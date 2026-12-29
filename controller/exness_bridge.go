package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	log "github.com/sirupsen/logrus"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/store"
)

// This file serves the accounts of the Exness Trader API to the readers and
// the writers of the bridges of MT5 in the controller, in the process: the
// bridge of an account of Exness (agentapi.ExnessBridgeURL, a host that never
// resolves) is answered by exnessBridge, from the API, in the shapes of
// tools/mt5bridge, so the open profit, the daily limits and their stops, the
// exposure, the supervisor and its closes read and act on an account of
// Exness as on one of MT5, even with its agents stopped.
//
// Ownership: the positions of the API carry no magic number, so a position
// (or a pending order) gets the magic number of an agent (agentapi.ExnessMagic)
// only when the agent told the controller it owns it (exness_positions), the
// manual ones and the unknown ones none: never read as an agent's, never
// closed, cancelled or moved for one. A request to close, cancel or move a
// level is refused unless its position is the agent's of its magic, on an
// account that isn't read-only; sent once with its idempotency key, confirmed
// by the status of its operation, an outcome not told in time answered as
// unknown (never sent again).

const (
	exnessBridgeConditionsTTL = 10 * time.Minute
	exnessBridgeQuoteTTL      = 2 * time.Second
	exnessBridgeConfirm       = 15 * time.Second
	mt5DealTypeBalance        = 2 // DEAL_TYPE_BALANCE
	mt5DealEntryInOut         = 2 // DEAL_ENTRY_INOUT: read by no reader, eg: a swap not merged into its exit
	mt5RetcodeDone            = 10009
)

// exnessBridge answers the bridges of the accounts of Exness.
type exnessBridge struct {
	store *store.Store
	now   func() time.Time

	mu         sync.Mutex
	clients    map[int64]*exnessBridgeClient
	conditions map[string]exnessBridgeConditions
	quotes     map[string]exnessBridgeQuote
}

type exnessBridgeClient struct {
	client      *exness.Client
	fingerprint string
	details     *exness.AccountDetails
	detailsAt   time.Time
}

type exnessBridgeConditions struct {
	conditions exness.Conditions
	at         time.Time
}

type exnessBridgeQuote struct {
	bid, ask float64
	at       time.Time
}

func newExnessBridge(s *store.Store) *exnessBridge {
	return &exnessBridge{store: s, now: time.Now, clients: map[int64]*exnessBridgeClient{},
		conditions: map[string]exnessBridgeConditions{}, quotes: map[string]exnessBridgeQuote{}}
}

// bridgeTransport serves the bridges of the accounts of Exness from exness,
// the other bridges (MT5) over base.
type bridgeTransport struct {
	base   http.RoundTripper
	exness *exnessBridge
}

func newBridgeTransport(exness *exnessBridge) http.RoundTripper {
	return &bridgeTransport{base: http.DefaultTransport, exness: exness}
}

func (t *bridgeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if number, ok := agentapi.ExnessNumberOfBridge(req.URL.Scheme + "://" + req.URL.Host); ok {
		if t.exness == nil {
			return nil, fmt.Errorf("exness: no bridge of the accounts of Exness in this process")
		}
		return t.exness.serve(req, number)
	}
	return t.base.RoundTrip(req)
}

// reply returns an answer of the bridge.
func reply(req *http.Request, status int, value any) (*http.Response, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1,
		ProtoMinor: 1, Header: http.Header{"Content-Type": {"application/json"}}, Request: req,
		Body: io.NopCloser(bytes.NewReader(data)), ContentLength: int64(len(data))}, nil
}

// failure answers an error of the bridge: 502 for the API out of reach or
// refusing (a gap of data, never zero), with what to check.
func failure(req *http.Request, status int, err error, sent bool) (*http.Response, error) {
	text := err.Error()
	if guidance := exness.Guidance(err); guidance != "" {
		text += " — " + guidance
	}
	return reply(req, status, map[string]any{"error": text, "sent": sent})
}

// client returns the client and the account of number, built again when the
// account changed (its Gateway, key or private key).
func (b *exnessBridge) client(ctx context.Context, number string) (store.ExnessAccount, *exnessBridgeClient, error) {
	account, ok, err := b.store.ExnessAccountByNumber(ctx, number)
	if err != nil {
		return store.ExnessAccount{}, nil, err
	}
	if !ok {
		return store.ExnessAccount{}, nil, fmt.Errorf("exness: no account %s", number)
	}
	fingerprint := account.Gateway + "|" + account.APIKey + "|" + account.UpdatedAt.String()
	b.mu.Lock()
	cached, ok := b.clients[account.ID]
	b.mu.Unlock()
	if ok && cached.fingerprint == fingerprint {
		return account, cached, nil
	}
	key, err := b.store.ExnessPrivateKey(account)
	if err != nil {
		return store.ExnessAccount{}, nil, err
	}
	signer, err := exness.NewSigner(account.APIKey, key)
	if err != nil {
		return store.ExnessAccount{}, nil, err
	}
	client, err := newExnessClient(account, signer)
	if err != nil {
		return store.ExnessAccount{}, nil, err
	}
	entry := &exnessBridgeClient{client: client, fingerprint: fingerprint}
	b.mu.Lock()
	b.clients[account.ID] = entry
	b.mu.Unlock()
	return account, entry, nil
}

// newExnessClient returns the client of an account; a variable for the tests,
// which serve the API on loopback.
var newExnessClient = func(account store.ExnessAccount, signer *exness.Signer) (*exness.Client, error) {
	return exness.New(exness.Options{Gateway: account.Gateway, AccountID: account.AccountNumber, Signer: signer,
		UserAgent: "xtrader-controller", ReadRetries: 1})
}

// details returns the account as the API tells it, read at most every ten
// minutes.
func (b *exnessBridge) details(ctx context.Context, c *exnessBridgeClient) (exness.AccountDetails, error) {
	b.mu.Lock()
	if c.details != nil && b.now().Sub(c.detailsAt) < exnessBridgeConditionsTTL {
		details := *c.details
		b.mu.Unlock()
		return details, nil
	}
	b.mu.Unlock()
	details, err := c.client.Account(ctx)
	if err != nil {
		return exness.AccountDetails{}, err
	}
	b.mu.Lock()
	c.details, c.detailsAt = &details, b.now()
	b.mu.Unlock()
	return details, nil
}

// conditionsOf returns the conditions of an instrument of an account.
func (b *exnessBridge) conditionsOf(ctx context.Context, number string, c *exnessBridgeClient,
	instrument string) (exness.Conditions, error) {
	key := number + " " + instrument
	b.mu.Lock()
	cached, ok := b.conditions[key]
	b.mu.Unlock()
	if ok && b.now().Sub(cached.at) < exnessBridgeConditionsTTL {
		return cached.conditions, nil
	}
	conditions, err := c.client.Conditions(ctx, instrument)
	if err != nil {
		return exness.Conditions{}, err
	}
	b.mu.Lock()
	b.conditions[key] = exnessBridgeConditions{conditions: conditions, at: b.now()}
	b.mu.Unlock()
	return conditions, nil
}

// quoteOf returns the bid and the ask of an instrument: the close of its last
// candle of a minute, both sides, read at most every two seconds.
func (b *exnessBridge) quoteOf(ctx context.Context, number string, c *exnessBridgeClient,
	instrument string) (float64, float64, error) {
	key := number + " " + instrument
	b.mu.Lock()
	cached, ok := b.quotes[key]
	b.mu.Unlock()
	if ok && b.now().Sub(cached.at) < exnessBridgeQuoteTTL {
		return cached.bid, cached.ask, nil
	}
	candles, err := c.client.CandlesBoth(ctx, exness.CandlesQuery{Instrument: instrument, Timeframe: "M1",
		From: b.now(), Count: -1})
	if err != nil {
		return 0, 0, err
	}
	if len(candles) == 0 || candles[len(candles)-1].Bid.Close <= 0 || candles[len(candles)-1].Ask.Close <= 0 {
		return 0, 0, fmt.Errorf("exness: no quote of %s", instrument)
	}
	last := candles[len(candles)-1]
	b.mu.Lock()
	b.quotes[key] = exnessBridgeQuote{bid: last.Bid.Close, ask: last.Ask.Close, at: b.now()}
	b.mu.Unlock()
	return last.Bid.Close, last.Ask.Close, nil
}

func decimalOf(text string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil {
		return 0
	}
	return value
}

func timeMsc(text string) int64 {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// ticket returns the ticket of an ID of the API: its number, refused over 63
// bits rather than truncated.
func ticket(id string) (int64, error) {
	value, err := strconv.ParseInt(id, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("exness: the ID %q doesn't fit a ticket of 63 bits", id)
	}
	return value, nil
}

// serve answers a request of the bridge of the account of number.
func (b *exnessBridge) serve(req *http.Request, number string) (*http.Response, error) {
	ctx := req.Context()
	account, c, err := b.client(ctx, number)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	q := req.URL.Query()
	switch req.Method + " " + req.URL.Path {
	case "GET /health":
		details, err := b.details(ctx, c)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		login, _ := strconv.ParseInt(details.AccountID, 10, 64)
		return reply(req, http.StatusOK, map[string]any{"connected": true, "trade_allowed": !account.ReadOnly,
			"read_only": account.ReadOnly, "login": login})
	case "GET /account":
		return b.account(req, account, c)
	case "GET /positions":
		return b.positions(req, number, c)
	case "GET /orders":
		return b.orders(req, number, c)
	case "GET /deals":
		return b.deals(req, number, c)
	case "GET /symbol":
		return b.symbol(req, number, c, q.Get("symbol"))
	case "GET /tick":
		bid, ask, err := b.quoteOf(ctx, number, c, q.Get("symbol"))
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		return reply(req, http.StatusOK, map[string]any{"bid": bid, "ask": ask, "time": b.now().Unix(),
			"time_msc": b.now().UnixMilli()})
	case "GET /rates":
		return b.rates(req, number, c)
	case "POST /order":
		return b.order(req, number, account, c)
	}
	return reply(req, http.StatusNotImplemented, map[string]any{"error": fmt.Sprintf(
		"exness: %s %s não é suportado numa conta da Exness API", req.Method, req.URL.Path), "sent": false})
}

func (b *exnessBridge) account(req *http.Request, account store.ExnessAccount, c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	details, err := b.details(ctx, c)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	snapshot, err := c.client.Snapshot(ctx)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	state := snapshot.AccountState
	balance, equity, margin := decimalOf(state.Balance), decimalOf(state.Equity), decimalOf(state.UsedMargin)
	login, _ := strconv.ParseInt(details.AccountID, 10, 64)
	mode := 0 // ACCOUNT_TRADE_MODE_DEMO
	if !details.IsDemo {
		mode = mt5TradeModeReal
	}
	currency := ""
	leverage := 0.0
	if details.Settings != nil {
		currency = details.Settings.Currency
		text := details.Settings.Leverage
		leverage = decimalOf(text[strings.LastIndex(text, ":")+1:])
	}
	return reply(req, http.StatusOK, map[string]any{"login": login, "currency": currency, "balance": balance,
		"equity": equity, "profit": equity - balance, "margin": margin, "margin_free": equity - margin,
		"trade_mode": mode, "leverage": leverage, "company": "Exness", "read_only": account.ReadOnly})
}

// owners returns the magic numbers of the positions and the pending orders of
// the account, of the agents owning them.
func (b *exnessBridge) owners(ctx context.Context, number string) (map[string]int64, error) {
	agents, err := b.store.ExnessPositionOwners(ctx, number)
	if err != nil {
		return nil, err
	}
	magics := make(map[string]int64, len(agents))
	for id, agent := range agents {
		magics[id] = agentapi.ExnessMagic(agent)
	}
	return magics, nil
}

func (b *exnessBridge) positions(req *http.Request, number string, c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	snapshot, err := c.client.Snapshot(ctx)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	owners, err := b.owners(ctx, number)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	details, err := b.details(ctx, c)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	currency := ""
	if details.Settings != nil {
		currency = details.Settings.Currency
	}
	levels := map[string][2]float64{}
	for _, order := range snapshot.Orders {
		if order.OrderType == exness.OrderSLTP && order.PositionID != "" {
			var sl, tp float64
			if order.StopLossPrice != nil {
				sl = decimalOf(*order.StopLossPrice)
			}
			if order.TakeProfitPrice != nil {
				tp = decimalOf(*order.TakeProfitPrice)
			}
			levels[order.PositionID] = [2]float64{sl, tp}
		}
	}
	positions := make([]bridgePosition, 0, len(snapshot.Positions))
	for _, p := range snapshot.Positions {
		if p.State == exness.PositionClosed {
			continue
		}
		id, err := ticket(p.PositionID)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		magic := owners[p.PositionID]
		position := bridgePosition{Ticket: id, Magic: magic, Volume: decimalOf(p.Volume), PriceOpen: decimalOf(p.OpenPrice),
			SL: levels[p.PositionID][0], TP: levels[p.PositionID][1], Swap: decimalOf(p.Swap), Symbol: p.Instrument,
			TimeMsc: timeMsc(p.CreateTime)}
		if p.Direction == exness.SideSell {
			position.Type = 1
		}
		profit, current, err := b.profitOf(ctx, number, c, currency, p)
		switch {
		case err != nil && magic != 0: // an agent's: its profit unknown is a gap, never zero
			return failure(req, http.StatusBadGateway, err, false)
		case err == nil:
			position.Profit, position.PriceCurrent = profit, current
		}
		positions = append(positions, position)
	}
	return reply(req, http.StatusOK, positions)
}

// profitOf returns the profit of a position in the account currency at the
// price it closes at (the bid of a long, the ask of a short): known only
// when the instrument is quoted in the account currency, the API telling no
// tick value and the controller reading no rate of exchange.
func (b *exnessBridge) profitOf(ctx context.Context, number string, c *exnessBridgeClient, currency string,
	p exness.Position) (float64, float64, error) {
	conditions, err := b.conditionsOf(ctx, number, c, p.Instrument)
	if err != nil {
		return 0, 0, err
	}
	if currency == "" || conditions.QuoteCurrency != currency {
		return 0, 0, fmt.Errorf("exness: o lucro de %s (cotado em %s) na moeda da conta %s não é conhecido: a API "+
			"não informa o valor do ponto", p.Instrument, conditions.QuoteCurrency, currency)
	}
	if conditions.ContractSize == nil {
		return 0, 0, fmt.Errorf("exness: %s sem tamanho de contrato", p.Instrument)
	}
	bid, ask, err := b.quoteOf(ctx, number, c, p.Instrument)
	if err != nil {
		return 0, 0, err
	}
	contract := decimalOf(*conditions.ContractSize)
	open, volume := decimalOf(p.OpenPrice), decimalOf(p.Volume)
	if p.Direction == exness.SideSell {
		return (open - ask) * volume * contract, ask, nil
	}
	return (bid - open) * volume * contract, bid, nil
}

func (b *exnessBridge) orders(req *http.Request, number string, c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	snapshot, err := c.client.Snapshot(ctx)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	owners, err := b.owners(ctx, number)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	orders := make([]bridgeOrder, 0, len(snapshot.Orders))
	for _, o := range snapshot.Orders {
		if o.OrderType != exness.OrderLimit && o.OrderType != exness.OrderStop {
			continue // an sltp order is the levels of its position
		}
		id, err := ticket(o.OrderID)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		kind := 2 // ORDER_TYPE_BUY_LIMIT
		if o.OrderType == exness.OrderStop {
			kind = 4 // ORDER_TYPE_BUY_STOP
		}
		if o.Direction == exness.SideSell {
			kind++
		}
		order := bridgeOrder{Ticket: id, Type: kind, Magic: owners["order:"+o.OrderID], Symbol: o.Instrument,
			PriceOpen: decimalOf(o.Price), VolumeCurrent: decimalOf(o.Volume), TimeSetupMsc: timeMsc(o.CreateTime)}
		if o.StopLossPrice != nil {
			order.SL = decimalOf(*o.StopLossPrice)
		}
		if o.TakeProfitPrice != nil {
			order.TP = decimalOf(*o.TakeProfitPrice)
		}
		orders = append(orders, order)
	}
	return reply(req, http.StatusOK, orders)
}

func (b *exnessBridge) deals(req *http.Request, number string, c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	q := req.URL.Query()
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if err1 != nil || err2 != nil || to <= from {
		return reply(req, http.StatusBadRequest, map[string]any{"error": "from and to, in Unix seconds"})
	}
	deals, err := c.client.Deals(ctx, time.Unix(from, 0), time.Unix(to, 0))
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	owners, err := b.owners(ctx, number)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	var out []bridgeDeal
	exits := map[string]int{} // position: the index of its exit in out
	var fees []exness.Deal
	for _, d := range deals {
		at := timeMsc(d.CreateTime)
		dealTicket, err := ticket(d.DealID)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		deal := bridgeDeal{Ticket: dealTicket, Time: at / 1000, TimeMsc: at, Symbol: d.Instrument,
			Volume: decimalOf(d.Volume), Price: decimalOf(d.Price), Commission: decimalOf(d.Commission)}
		if d.Profit != nil {
			deal.Profit = decimalOf(d.Profit.Amount)
		}
		if d.PositionID != "" {
			if deal.PositionID, err = ticket(d.PositionID); err != nil {
				return failure(req, http.StatusBadGateway, err, false)
			}
			deal.Magic = owners[d.PositionID]
		}
		switch d.Type {
		case "open", "close":
			deal.Type = dealTypeBuy
			if d.Direction == exness.SideSell {
				deal.Type = dealTypeSell
			}
			deal.Entry = dealEntryIn
			if d.Type == "close" {
				deal.Entry = dealEntryOut
				exits[d.PositionID] = len(out)
			}
		case "balance":
			deal.Type, deal.Entry = mt5DealTypeBalance, dealEntryIn
		default: // swap, fees, dividends: merged into the exit of their position below
			fees = append(fees, d)
			continue
		}
		out = append(out, deal)
	}
	for _, fee := range fees {
		amount := 0.0
		if fee.Profit != nil {
			amount = decimalOf(fee.Profit.Amount)
		}
		if i, ok := exits[fee.PositionID]; ok && fee.PositionID != "" {
			out[i].Swap += amount
			continue
		}
		at := timeMsc(fee.CreateTime)
		dealTicket, _ := ticket(fee.DealID)
		out = append(out, bridgeDeal{Ticket: dealTicket, Time: at / 1000, TimeMsc: at, Type: mt5DealTypeBalance,
			Entry: mt5DealEntryInOut, Profit: amount, Symbol: fee.Instrument})
	}
	if out == nil {
		out = []bridgeDeal{}
	}
	return reply(req, http.StatusOK, out)
}

// exnessRatePeriods are the timeframes of GET /rates the API serves, by their
// names in MT5 (the same in the API), and their lengths.
var exnessRatePeriods = map[string]time.Duration{"M1": time.Minute, "M5": 5 * time.Minute,
	"M15": 15 * time.Minute, "M30": 30 * time.Minute, "H1": time.Hour, "H4": 4 * time.Hour, "D1": 24 * time.Hour,
	"W1": 7 * 24 * time.Hour}

// exnessRatesPage is the candles read at once when the API tells no limit.
const exnessRatesPage = 1000

// rates answers the closed candles of a symbol from from to to (Unix seconds,
// both included), of the bid, their spread in points from the ask, as the
// bridge of MT5 does: the official history of the API, for the backtests and
// the excursions of the trades. The candle in progress left out.
func (b *exnessBridge) rates(req *http.Request, number string, c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	q := req.URL.Query()
	symbol, timeframe := q.Get("symbol"), q.Get("timeframe")
	period, ok := exnessRatePeriods[timeframe]
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	switch {
	case !ok:
		return reply(req, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf(
			"o timeframe %q não é servido pela Exness API", timeframe)})
	case symbol == "" || err1 != nil || err2 != nil || to < from:
		return reply(req, http.StatusBadRequest, map[string]any{"error": "symbol, timeframe, from and to, in Unix seconds"})
	}
	conditions, err := b.conditionsOf(ctx, number, c, symbol)
	if err != nil {
		status := http.StatusBadGateway
		if apiErr, ok := exness.AsAPIError(err); ok && apiErr.Code == exness.CodeInstrumentNotFound {
			status = http.StatusNotFound
		}
		return failure(req, status, err, false)
	}
	page := exnessRatesPage
	if limits, err := c.client.LoadLimits(ctx); err == nil && limits.MaxCandles() > 0 {
		page = limits.MaxCandles()
	}
	point := math.Pow10(-conditions.PointDigits)
	now := b.now()
	start, end := time.Unix(from, 0).UTC(), time.Unix(to, 0).UTC().Add(time.Second)
	span := time.Duration(page) * period
	out := []bridgeRate{}
	for at := start; at.Before(end); at = at.Add(span) {
		until := at.Add(span)
		if until.After(end) {
			until = end
		}
		candles, err := c.client.CandlesBoth(ctx, exness.CandlesQuery{Instrument: symbol, Timeframe: timeframe,
			From: at, To: until})
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		for _, candle := range candles {
			t := candle.Time.Unix()
			switch {
			case t < from || t > to || candle.Time.Add(period).After(now): // out of the range, or in progress
				continue
			case len(out) > 0 && t <= out[len(out)-1].Time: // the edges of the pages once
				continue
			}
			spread := 0.0
			if candle.Ask.Close > 0 && candle.Bid.Close > 0 {
				spread = math.Round((candle.Ask.Close - candle.Bid.Close) / point)
			}
			out = append(out, bridgeRate{Time: t, Open: candle.Bid.Open, High: candle.Bid.High, Low: candle.Bid.Low,
				Close: candle.Bid.Close, Volume: candle.Volume, Spread: spread})
		}
	}
	return reply(req, http.StatusOK, out)
}

func (b *exnessBridge) symbol(req *http.Request, number string, c *exnessBridgeClient,
	instrument string) (*http.Response, error) {
	ctx := req.Context()
	conditions, err := b.conditionsOf(ctx, number, c, instrument)
	if err != nil {
		status := http.StatusBadGateway
		if apiErr, ok := exness.AsAPIError(err); ok && apiErr.Code == exness.CodeInstrumentNotFound {
			status = http.StatusNotFound
		}
		return failure(req, status, err, false)
	}
	details, err := b.details(ctx, c)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	point := math.Pow10(-conditions.PointDigits)
	value := map[string]any{"name": instrument, "digits": conditions.PointDigits, "point": point,
		"trade_tick_size": point, "trade_stops_level": 0, "trade_freeze_level": 0,
		"currency_base": conditions.BaseCurrency, "currency_profit": conditions.QuoteCurrency,
		"trade_mode": 4} // SYMBOL_TRADE_MODE_FULL: the API checks the rest
	if conditions.ContractSize != nil {
		value["trade_contract_size"] = decimalOf(*conditions.ContractSize)
	}
	if conditions.VolumeMin != nil {
		value["volume_min"] = decimalOf(*conditions.VolumeMin)
	}
	if conditions.VolumeStep != nil {
		value["volume_step"] = decimalOf(*conditions.VolumeStep)
	}
	if conditions.VolumeMax != nil {
		value["volume_max"] = decimalOf(*conditions.VolumeMax)
	}
	// the value of a tick of a lot in the account currency: known only quoted in it
	if details.Settings != nil && conditions.QuoteCurrency == details.Settings.Currency && conditions.ContractSize != nil {
		tickValue := decimalOf(*conditions.ContractSize) * point
		value["trade_tick_value"], value["trade_tick_value_loss"], value["trade_tick_value_profit"] = tickValue,
			tickValue, tickValue
	}
	return reply(req, http.StatusOK, value)
}

// order executes a trade request of the writers of the bridges: the close
// (a part) of a position (DEAL with position), the levels of a position
// (SLTP), the cancel of a pending order (REMOVE), each only for the agent of
// its magic owning it.
func (b *exnessBridge) order(req *http.Request, number string, account store.ExnessAccount,
	c *exnessBridgeClient) (*http.Response, error) {
	ctx := req.Context()
	var request struct {
		Action   int     `json:"action"`
		Position int64   `json:"position"`
		Order    int64   `json:"order"`
		Volume   float64 `json:"volume"`
		Magic    int64   `json:"magic"`
		SL       float64 `json:"sl"`
		TP       float64 `json:"tp"`
		Symbol   string  `json:"symbol"`
	}
	if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
		return reply(req, http.StatusBadRequest, map[string]any{"error": "pedido ilegível", "sent": false})
	}
	refuse := func(format string, args ...any) (*http.Response, error) {
		return reply(req, http.StatusConflict, map[string]any{"error": fmt.Sprintf(format, args...), "sent": false})
	}
	if account.ReadOnly {
		return refuse("a conta Exness %s é somente leitura: nada enviado", account.Name)
	}
	owners, err := b.owners(ctx, number)
	if err != nil {
		return failure(req, http.StatusBadGateway, err, false)
	}
	key := "xt-ctl-" + strconv.FormatInt(request.Magic&(1<<40-1), 10) + "-" + randomHex()
	var ack exness.Ack
	switch request.Action {
	case mt5ActionDeal:
		id := strconv.FormatInt(request.Position, 10)
		if request.Position == 0 || owners[id] != request.Magic || request.Magic == 0 {
			return refuse("a posição %s não é do agente: nada enviado", id)
		}
		snapshot, err := c.client.Snapshot(ctx)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		var held *exness.Position
		for i := range snapshot.Positions {
			if snapshot.Positions[i].PositionID == id {
				held = &snapshot.Positions[i]
			}
		}
		if held == nil {
			return refuse("a posição %s não está mais aberta", id)
		}
		volume, err := b.volumeOf(ctx, number, c, held, request.Volume)
		if err != nil {
			return refuse("%v", err)
		}
		ack, err = c.client.ClosePosition(ctx, id, volume, key)
		if err != nil {
			return b.sendFailure(req, err)
		}
	case mt5ActionSLTP:
		id := strconv.FormatInt(request.Position, 10)
		if request.Position == 0 || owners[id] != request.Magic || request.Magic == 0 {
			return refuse("a posição %s não é do agente: nada enviado", id)
		}
		conditions, err := b.conditionsOf(ctx, number, c, request.Symbol)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		price := func(level float64) string {
			if level <= 0 {
				return ""
			}
			return decimal.NewFromFloat(level).Round(int32(conditions.PointDigits)).StringFixed(int32(conditions.PointDigits))
		}
		stop, profit := price(request.SL), price(request.TP)
		snapshot, err := c.client.Snapshot(ctx)
		if err != nil {
			return failure(req, http.StatusBadGateway, err, false)
		}
		var sltp *exness.Order
		for i := range snapshot.Orders {
			if o := snapshot.Orders[i]; o.OrderType == exness.OrderSLTP && o.PositionID == id {
				sltp = &snapshot.Orders[i]
			}
		}
		if sltp != nil {
			ack, err = c.client.ModifyOrder(ctx, sltp.OrderID, exness.ModifyOrderRequest{StopLossPrice: &stop,
				TakeProfitPrice: &profit}, key)
		} else {
			ack, err = c.client.PlaceOrder(ctx, exness.SLTPOrderRequest{PositionID: id, Type: exness.OrderSLTP,
				StopLossPrice: stop, TakeProfitPrice: profit}, key)
		}
		if err != nil {
			return b.sendFailure(req, err)
		}
	case mt5ActionRemove:
		id := strconv.FormatInt(request.Order, 10)
		if request.Order == 0 || owners["order:"+id] != request.Magic || request.Magic == 0 {
			return refuse("a ordem %s não é do agente: nada enviado", id)
		}
		ack, err = c.client.CancelOrder(ctx, id, key)
		if err != nil {
			return b.sendFailure(req, err)
		}
	default:
		return refuse("a ação %d não é suportada numa conta da Exness API", request.Action)
	}
	return b.confirm(req, c, ack)
}

// volumeOf returns the volume of a close: the position whole, or a part of
// lots floored to the step of the instrument.
func (b *exnessBridge) volumeOf(ctx context.Context, number string, c *exnessBridgeClient, held *exness.Position,
	lots float64) (string, error) {
	whole, _ := decimal.NewFromString(held.Volume)
	if lots <= 0 || decimal.NewFromFloat(lots).GreaterThanOrEqual(whole) {
		return "", nil
	}
	conditions, err := b.conditionsOf(ctx, number, c, held.Instrument)
	if err != nil || conditions.VolumeStep == nil {
		return "", fmt.Errorf("o passo de volume de %s não pôde ser lido", held.Instrument)
	}
	step, _ := decimal.NewFromString(*conditions.VolumeStep)
	part := decimal.NewFromFloat(lots).Div(step).Floor().Mul(step)
	if !part.IsPositive() {
		return "", fmt.Errorf("o volume %g fica abaixo do passo de %s", lots, step)
	}
	return part.StringFixed(max(int32(0), -step.Exponent())), nil
}

// sendFailure answers a request the API refused (nothing done) or whose
// answer was lost (its outcome unknown).
func (b *exnessBridge) sendFailure(req *http.Request, err error) (*http.Response, error) {
	if apiErr, ok := exness.AsAPIError(err); ok && !apiErr.Transient() {
		return failure(req, http.StatusConflict, err, false)
	}
	log.Errorf("exness: a trade request of the controller, its outcome unknown: %v", err)
	return failure(req, http.StatusGatewayTimeout, err, true)
}

// confirm waits for the result of an operation: done, refused, or unknown
// (never sent again).
func (b *exnessBridge) confirm(req *http.Request, c *exnessBridgeClient, ack exness.Ack) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(req.Context(), exnessBridgeConfirm)
	defer cancel()
	for {
		status, err := c.client.Operation(ctx, ack.OperationID)
		if err == nil {
			switch status.Status {
			case exness.OperationConfirmed:
				return reply(req, http.StatusOK, map[string]any{"retcode": mt5RetcodeDone, "comment": "confirmed"})
			case exness.OperationRejected, exness.OperationFailed:
				return reply(req, http.StatusConflict, map[string]any{"sent": true, "error": fmt.Sprintf(
					"recusado pela Exness (%d %s): %s", status.ErrorCode, status.ErrorMessage, status.Description)})
			}
		}
		select {
		case <-ctx.Done():
			return reply(req, http.StatusGatewayTimeout, map[string]any{"sent": true, "error": fmt.Sprintf(
				"a operação %s não confirmou a tempo: confira na conta, nada é reenviado", ack.OperationID)})
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func randomHex() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
