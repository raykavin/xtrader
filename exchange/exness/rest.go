package exness

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The operations of the API, as its limits name them.
const (
	pathAccount     = "/v1/configuration/accounts/{account_id}/account"
	pathInstruments = "/v1/configuration/accounts/{account_id}/instruments"
	pathConditions  = "/v1/configuration/accounts/{account_id}/instruments/{instrument}/conditions"
	pathLimits      = "/v1/configuration/accounts/{account_id}/limits"
	pathCandles     = "/v1/market-data/accounts/{account_id}/candles"
	pathSnapshot    = "/v1/trading/accounts/{account_id}/snapshot"
	pathPositions   = "/v1/trading/accounts/{account_id}/positions"
	pathPosition    = "/v1/trading/accounts/{account_id}/positions/{position_id}"
	pathOrders      = "/v1/trading/accounts/{account_id}/orders"
	pathOrder       = "/v1/trading/accounts/{account_id}/orders/{order_id}"
	pathOperation   = "/v1/trading/accounts/{account_id}/operations/{operation_id}"
	pathDeals       = "/v1/history/accounts/{account_id}/deals"
	pathOrdersHist  = "/v1/history/accounts/{account_id}/orders"
	pathWSTicks     = "/v1/server-events/accounts/{account_id}/ws/ticks"
	pathWSEvents    = "/v1/server-events/accounts/{account_id}/ws/events"
)

// The sides, order types and states of the API.
const (
	SideBuy  = "buy"
	SideSell = "sell"

	OrderMarket = "market"
	OrderLimit  = "limit"
	OrderStop   = "stop"
	OrderSLTP   = "sltp"

	OrderPendingNew = "pending_new"
	OrderPlaced     = "placed"
	OrderFilled     = "filled"
	OrderCancelled  = "cancelled"
	OrderRejected   = "rejected"

	PositionOpen   = "open"
	PositionClosed = "closed"

	OperationPending   = "pending"
	OperationConfirmed = "confirmed"
	OperationRejected  = "rejected"
	OperationFailed    = "failed"

	EventSuccess  = "success"
	EventFailed   = "failed"
	EventRejected = "rejected"

	TradeEnabled  = "enabled"
	TradeDisabled = "trading_disabled"

	AccountActive    = "active"
	AccountCloseOnly = "close_only"
)

// The timeframes of the candles.
var Timeframes = []string{"S1", "S5", "S15", "M1", "M3", "M5", "M10", "M15", "M30", "H1", "H2", "H4", "D1", "W1", "MN"}

// AccountDetails is the account, without its money (see AccountState).
type AccountDetails struct {
	AccountID   string           `json:"account_id"`
	StreamID    string           `json:"stream_id"`
	AccountType string           `json:"account_type"`
	AccountName string           `json:"account_name,omitempty"`
	CreateDate  string           `json:"create_date"`
	IsDemo      bool             `json:"is_demo"`
	Settings    *AccountSettings `json:"settings,omitempty"`
}

// AccountSettings are the trading settings of the account.
type AccountSettings struct {
	Currency        string `json:"currency"`
	Leverage        string `json:"leverage"`
	MarginCallLevel string `json:"margin_call_level,omitempty"`
	StopoutLevel    string `json:"stopout_level,omitempty"`
	TradeMode       string `json:"trade_mode"`
	AccountStatus   string `json:"account_status"`
	ExecutionMode   string `json:"execution_mode"`
}

// AccountState is the money of the account, decimal strings in its currency.
type AccountState struct {
	Balance    string `json:"balance"`
	Equity     string `json:"equity"`
	UsedMargin string `json:"used_margin"`
	Leverage   string `json:"leverage,omitempty"`
}

// Order is an order of the API; for an sltp order, the trading fields may be
// inherited from its position.
type Order struct {
	OrderID         string  `json:"order_id"`
	PositionID      string  `json:"position_id,omitempty"`
	OrderType       string  `json:"order_type"`
	State           string  `json:"state"`
	Direction       string  `json:"direction,omitempty"`
	Instrument      string  `json:"instrument,omitempty"`
	Price           string  `json:"price,omitempty"`
	StopLossPrice   *string `json:"stop_loss_price,omitempty"`
	TakeProfitPrice *string `json:"take_profit_price,omitempty"`
	CreateTime      string  `json:"create_time"`
	UpdateTime      string  `json:"update_time,omitempty"`
	Volume          string  `json:"volume,omitempty"`
	Reason          string  `json:"reason,omitempty"`
}

// Position is a position of the API.
type Position struct {
	PositionID    string `json:"position_id"`
	Direction     string `json:"direction"`
	Instrument    string `json:"instrument"`
	InitialVolume string `json:"initial_volume,omitempty"`
	Volume        string `json:"volume"`
	OpenPrice     string `json:"open_price,omitempty"`
	State         string `json:"state"`
	MarginRate    string `json:"margin_rate,omitempty"`
	CreateTime    string `json:"create_time"`
	Commission    string `json:"commission,omitempty"`
	Swap          string `json:"swap,omitempty"`
}

// Money is an amount in a currency.
type Money struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// Deal is a deal of the history.
type Deal struct {
	DealID     string `json:"deal_id"`
	OrderID    string `json:"order_id,omitempty"`
	PositionID string `json:"position_id,omitempty"`
	Type       string `json:"type"`
	Direction  string `json:"direction,omitempty"`
	Instrument string `json:"instrument,omitempty"`
	Volume     string `json:"volume,omitempty"`
	Price      string `json:"price,omitempty"`
	Profit     *Money `json:"profit,omitempty"`
	CreateTime string `json:"create_time"`
	Commission string `json:"commission,omitempty"`
}

// Snapshot is the trading state of the account.
type Snapshot struct {
	Orders       []Order      `json:"orders"`
	Positions    []Position   `json:"positions"`
	AccountState AccountState `json:"account_state"`
}

// Conditions are the trading conditions of an instrument.
type Conditions struct {
	Instrument    string   `json:"instrument"`
	Category      string   `json:"category,omitempty"`
	BaseCurrency  string   `json:"base_currency,omitempty"`
	QuoteCurrency string   `json:"quote_currency,omitempty"`
	MarginCurr    string   `json:"margin_currency,omitempty"`
	PointDigits   int      `json:"point_digits"`
	CalcMode      string   `json:"calc_mode,omitempty"`
	ExecMode      string   `json:"exec_mode,omitempty"`
	ContractSize  *string  `json:"contract_size"`
	VolumeMin     *string  `json:"volume_min"`
	VolumeMax     *string  `json:"volume_max"`
	VolumeStep    *string  `json:"volume_step"`
	TradeMode     string   `json:"trade_mode,omitempty"`
	OrderTypes    []string `json:"order_types,omitempty"`
	FillingModes  []string `json:"filling_modes,omitempty"`
}

// Candle is a candle of one price side; time is its open.
type Candle struct {
	Time   time.Time `json:"time"`
	Open   float64   `json:"open"`
	High   float64   `json:"high"`
	Low    float64   `json:"low"`
	Close  float64   `json:"close"`
	Volume float64   `json:"volume"`
}

// CandleSides is a candle of both sides (price_type=both).
type CandleSides struct {
	Time time.Time `json:"time"`
	Bid  struct {
		Open, High, Low, Close float64
	} `json:"bid"`
	Ask struct {
		Open, High, Low, Close float64
	} `json:"ask"`
	Volume float64 `json:"volume"`
}

// Ack is the acceptance of a mutating request: not its result.
type Ack struct {
	Status          string `json:"status"`
	OperationID     string `json:"operation_id"`
	ClientRequestID string `json:"client_request_id"`
}

// OperationStatus is the status of an operation, kept 24 hours.
type OperationStatus struct {
	OperationID     string `json:"operation_id"`
	Status          string `json:"status"`
	RequestType     string `json:"request_type,omitempty"`
	ClientRequestID string `json:"client_request_id,omitempty"`
	ErrorCode       int    `json:"error_code,omitempty"`
	ErrorMessage    string `json:"error_message,omitempty"`
	Description     string `json:"description,omitempty"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// DealsPage is a page of the deals history.
type DealsPage struct {
	Items []struct {
		EventTime string `json:"event_time"`
		Deal      Deal   `json:"deal"`
	} `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// OpenPositionRequest opens a position at the market.
type OpenPositionRequest struct {
	Instrument      string `json:"instrument"`
	Side            string `json:"side"`
	Volume          string `json:"volume"`
	StopLossPrice   string `json:"stop_loss_price,omitempty"`
	TakeProfitPrice string `json:"take_profit_price,omitempty"`
	Comment         string `json:"comment,omitempty"`
}

// PendingOrderRequest places a limit or stop order.
type PendingOrderRequest struct {
	Instrument      string `json:"instrument"`
	Side            string `json:"side"`
	Type            string `json:"type"`
	Volume          string `json:"volume"`
	Price           string `json:"price"`
	StopLossPrice   string `json:"stop_loss_price,omitempty"`
	TakeProfitPrice string `json:"take_profit_price,omitempty"`
	Comment         string `json:"comment,omitempty"`
}

// SLTPOrderRequest places the stop loss and take profit of a position.
type SLTPOrderRequest struct {
	PositionID      string `json:"position_id"`
	Type            string `json:"type"`
	StopLossPrice   string `json:"stop_loss_price,omitempty"`
	TakeProfitPrice string `json:"take_profit_price,omitempty"`
	Comment         string `json:"comment,omitempty"`
}

// ModifyOrderRequest changes a pending or sltp order: nil keeps a field, a
// pointer to "" removes a stop loss or take profit (sent as null).
type ModifyOrderRequest struct {
	Price           *string
	StopLossPrice   *string
	TakeProfitPrice *string
}

// MarshalJSON writes the fields set: "" of a level as null, its removal.
func (r ModifyOrderRequest) MarshalJSON() ([]byte, error) {
	fields := make([]string, 0, 3)
	add := func(name string, value *string, nullable bool) {
		switch {
		case value == nil:
		case *value == "" && nullable:
			fields = append(fields, fmt.Sprintf("%q:null", name))
		default:
			fields = append(fields, fmt.Sprintf("%q:%q", name, *value))
		}
	}
	add("price", r.Price, false)
	add("stop_loss_price", r.StopLossPrice, true)
	add("take_profit_price", r.TakeProfitPrice, true)
	return []byte("{" + strings.Join(fields, ",") + "}"), nil
}

// path fills the account of a resource.
func (c *Client) path(template string, values ...string) string {
	path := strings.Replace(template, "{account_id}", c.opts.AccountID, 1)
	for i := 0; i+1 < len(values); i += 2 {
		path = strings.Replace(path, "{"+values[i]+"}", url.PathEscape(values[i+1]), 1)
	}
	return path
}

// Account reads the account, the identity checked: the same number.
func (c *Client) Account(ctx context.Context) (AccountDetails, error) {
	var details AccountDetails
	if err := c.Get(ctx, pathAccount, c.path(pathAccount), &details); err != nil {
		return AccountDetails{}, err
	}
	if details.AccountID != c.opts.AccountID {
		return AccountDetails{}, fmt.Errorf("exness: the API answered the account %q, configured %q",
			details.AccountID, c.opts.AccountID)
	}
	return details, nil
}

// LoadLimits reads the limits of the account and applies them to the
// requests of the client.
func (c *Client) LoadLimits(ctx context.Context) (Limits, error) {
	var limits Limits
	if err := c.Get(ctx, pathLimits, c.path(pathLimits), &limits); err != nil {
		return Limits{}, err
	}
	c.limiter.set(limits)
	return limits, nil
}

// Instruments returns the names of the instruments, only the tradable ones
// when tradable.
func (c *Client) Instruments(ctx context.Context, tradable bool) ([]string, error) {
	var answer struct {
		Instruments []string `json:"instruments"`
	}
	path := c.path(pathInstruments) + "?tradable_only=" + strconv.FormatBool(tradable)
	if err := c.Get(ctx, pathInstruments, path, &answer); err != nil {
		return nil, err
	}
	return answer.Instruments, nil
}

// Conditions reads the trading conditions of an instrument.
func (c *Client) Conditions(ctx context.Context, instrument string) (Conditions, error) {
	var conditions Conditions
	if err := c.Get(ctx, pathConditions, c.path(pathConditions, "instrument", instrument), &conditions); err != nil {
		return Conditions{}, err
	}
	if conditions.Instrument != instrument {
		return Conditions{}, fmt.Errorf("exness: the conditions of %q answered for %q", instrument, conditions.Instrument)
	}
	return conditions, nil
}

// CandlesQuery asks candles: from is inclusive, to exclusive; with Count
// instead of To (negative: backwards from From).
type CandlesQuery struct {
	Instrument string
	Timeframe  string
	From       time.Time
	To         time.Time
	Count      int
	PriceType  string // bid, ask or both; "" for bid
}

func (q CandlesQuery) path(c *Client) string {
	values := []string{"instrument=" + url.QueryEscape(q.Instrument), "timeframe=" + q.Timeframe,
		"from=" + url.QueryEscape(q.From.UTC().Format(time.RFC3339))}
	if !q.To.IsZero() {
		values = append(values, "to="+url.QueryEscape(q.To.UTC().Format(time.RFC3339)))
	} else if q.Count != 0 {
		values = append(values, "count="+strconv.Itoa(q.Count))
	}
	if q.PriceType != "" {
		values = append(values, "price_type="+q.PriceType)
	}
	return c.path(pathCandles) + "?" + strings.Join(values, "&")
}

// Candles reads the candles of one side (bid unless asked), oldest first.
func (c *Client) Candles(ctx context.Context, q CandlesQuery) ([]Candle, error) {
	if q.PriceType == "both" {
		return nil, fmt.Errorf("exness: Candles reads one side, see CandlesBoth")
	}
	var answer struct {
		Candles []Candle `json:"candles"`
	}
	if err := c.Get(ctx, pathCandles, q.path(c), &answer); err != nil {
		return nil, err
	}
	return answer.Candles, nil
}

// CandlesBoth reads the candles of both sides, bid and ask, oldest first.
func (c *Client) CandlesBoth(ctx context.Context, q CandlesQuery) ([]CandleSides, error) {
	q.PriceType = "both"
	var answer struct {
		Candles []CandleSides `json:"candles"`
	}
	if err := c.Get(ctx, pathCandles, q.path(c), &answer); err != nil {
		return nil, err
	}
	return answer.Candles, nil
}

// Snapshot reads the orders, the positions and the money of the account.
func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	var snapshot Snapshot
	err := c.Get(ctx, pathSnapshot, c.path(pathSnapshot), &snapshot)
	return snapshot, err
}

// Operation reads the status of an operation.
func (c *Client) Operation(ctx context.Context, operationID string) (OperationStatus, error) {
	var status OperationStatus
	err := c.Get(ctx, pathOperation, c.path(pathOperation, "operation_id", operationID), &status)
	return status, err
}

// Deals reads the deals in [from, to), every page.
func (c *Client) Deals(ctx context.Context, from, to time.Time) ([]Deal, error) {
	var deals []Deal
	query := "?from=" + url.QueryEscape(from.UTC().Format(time.RFC3339)) + "&to=" +
		url.QueryEscape(to.UTC().Format(time.RFC3339)) + "&limit=200"
	for page := 0; page < 1000; page++ {
		var answer DealsPage
		if err := c.Get(ctx, pathDeals, c.path(pathDeals)+query, &answer); err != nil {
			return nil, err
		}
		for _, item := range answer.Items {
			deals = append(deals, item.Deal)
		}
		if !answer.HasMore || answer.NextCursor == "" {
			return deals, nil
		}
		query = "?cursor=" + url.QueryEscape(answer.NextCursor) + "&limit=200"
	}
	return nil, fmt.Errorf("exness: the deals of %s to %s: too many pages", from, to)
}

// OpenPosition opens a position at the market.
func (c *Client) OpenPosition(ctx context.Context, request OpenPositionRequest, key string) (Ack, error) {
	var ack Ack
	err := c.Mutate(ctx, "POST", pathPositions, c.path(pathPositions), request, key, &ack)
	return ack, checkAck(ack, key, err)
}

// PlaceOrder places a pending order (limit, stop) or the sltp of a position.
func (c *Client) PlaceOrder(ctx context.Context, request any, key string) (Ack, error) {
	var ack Ack
	err := c.Mutate(ctx, "POST", pathOrders, c.path(pathOrders), request, key, &ack)
	return ack, checkAck(ack, key, err)
}

// ModifyOrder changes a pending or sltp order.
func (c *Client) ModifyOrder(ctx context.Context, orderID string, request ModifyOrderRequest, key string) (Ack, error) {
	var ack Ack
	err := c.Mutate(ctx, "PATCH", pathOrder, c.path(pathOrder, "order_id", orderID), request, key, &ack)
	return ack, checkAck(ack, key, err)
}

// CancelOrder cancels a pending or sltp order.
func (c *Client) CancelOrder(ctx context.Context, orderID, key string) (Ack, error) {
	var ack Ack
	err := c.Mutate(ctx, "DELETE", pathOrder, c.path(pathOrder, "order_id", orderID), nil, key, &ack)
	return ack, checkAck(ack, key, err)
}

// ClosePosition closes a position, partly with volume ("" for whole).
func (c *Client) ClosePosition(ctx context.Context, positionID, volume, key string) (Ack, error) {
	path := c.path(pathPosition, "position_id", positionID)
	if volume != "" {
		path += "?volume=" + url.QueryEscape(volume)
	}
	var ack Ack
	err := c.Mutate(ctx, "DELETE", pathPosition, path, nil, key, &ack)
	return ack, checkAck(ack, key, err)
}

// checkAck refuses an acceptance not of the request: another key echoed or
// no operation.
func checkAck(ack Ack, key string, err error) error {
	if err != nil {
		return err
	}
	if ack.OperationID == "" || (ack.ClientRequestID != "" && ack.ClientRequestID != key) {
		return fmt.Errorf("exness: an acceptance not of the request %q: %+v", key, ack)
	}
	return nil
}

// WSURL returns the URL of a stream of the account on the Access Point:
// https becomes wss, http (loopback, tests) ws.
func (c *Client) WSURL(ctx context.Context, template string) (string, string, error) {
	point, err := c.AccessPoint(ctx)
	if err != nil {
		return "", "", err
	}
	scheme := "wss"
	if point.Scheme == "http" {
		scheme = "ws"
	}
	path := c.path(template)
	return scheme + "://" + point.Host + path, path, nil
}
