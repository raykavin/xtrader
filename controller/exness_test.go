//go:build unix

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/exchange/exness/exnesstest"
	"github.com/raykavin/xtrader/store"
	"github.com/raykavin/xtrader/ui"
)

// exnessGateway is the Gateway of the accounts of the tests: never reached,
// their clients built on the simulator (see onExnessSim).
const exnessGateway = "https://gateway.exness.test"

// onExnessSim starts a simulator of the Exness Trader API and serves every
// account of Exness of the controller from it, signed with the account's key
// (the simulator checks every signature with its public half), XAUUSD quoted
// at 4150/4150.20 by its last candle of a minute.
func onExnessSim(t *testing.T) *exnesstest.Server {
	t.Helper()
	sim := exnesstest.New()
	t.Cleanup(sim.Close)
	previous := newExnessClient
	newExnessClient = func(account store.ExnessAccount, signer *exness.Signer) (*exness.Client, error) {
		opts := sim.Options()
		opts.Signer, opts.AccountID = signer, account.AccountNumber
		return exness.New(opts)
	}
	t.Cleanup(func() { newExnessClient = previous })
	sim.Quote("XAUUSD", 4150, 4150.2)
	sim.SetSpread("XAUUSD", 0.2)
	minute := time.Now().UTC().Truncate(time.Minute)
	sim.SetCandles("XAUUSD", "M1", []exness.Candle{
		{Time: minute.Add(-time.Minute), Open: 4148, High: 4151, Low: 4147, Close: 4149},
		{Time: minute, Open: 4149, High: 4151, Low: 4148, Close: 4150}})
	return sim
}

// exnessAccount creates an account of Exness of the tests, of the simulator.
func exnessAccountOf(t *testing.T, st *store.Store, name string, edit ...func(in *store.ExnessAccountInput)) store.ExnessAccount {
	t.Helper()
	in := store.ExnessAccountInput{Name: ptrTo(name), AccountNumber: ptrTo(exnesstest.AccountID),
		Gateway: ptrTo(exnessGateway), APIKey: ptrTo(exnesstest.APIKey), PrivateKey: secret(exnesstest.PrivateKey)}
	for _, change := range edit {
		change(&in)
	}
	account, err := st.CreateExnessAccount(context.Background(), in, store.MT5Change{By: "tests"})
	require.NoError(t, err)
	return account
}

// exnessAgent creates an agent of the runner trading pairs on the account of
// Exness, with realAllowed, reread with its link.
func exnessAgent(t *testing.T, c *managed, name string, account store.ExnessAccount, pairs string,
	realAllowed bool) store.Agent {
	t.Helper()
	ctx := context.Background()
	a := c.agent(t, name, "trend", false, func(a *store.Agent) { a.Params = store.Params{"pair": pairs, "lot": "0.01"} })
	require.NoError(t, c.store.SetAgentExnessAccount(ctx, a.ID, &account.ID, realAllowed, store.MT5Change{By: "tests"}))
	a, err := c.store.Agent(ctx, a.ID)
	require.NoError(t, err)
	return a
}

// own records the position (or the marker, eg: "order:12") of the account of
// the simulator as the agent's, as the agent tells it (see
// remote.Agent.RecordExnessPosition).
func own(t *testing.T, st *store.Store, a store.Agent, id, pair, side string) {
	t.Helper()
	require.NoError(t, st.SaveExnessPosition(context.Background(), a.ID, agentapi.VenuePosition{
		AccountID: exnesstest.AccountID, PositionID: id, Pair: pair, Side: side, Opened: time.Now()}))
}

// bridgeCall asks the bridge of the account of the simulator in the
// controller, as its readers and writers do.
func bridgeCall(t *testing.T, client *http.Client, method, path string, body any) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		require.NoError(t, err)
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequest(method, agentapi.ExnessBridgeURL(exnesstest.AccountID)+path, reader)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

// The account of Exness served as a bridge of MT5 in the controller: the
// account in its currency; the positions and the pending orders with the
// magic number of the agent owning them only, the manual ones with none,
// never closed, cancelled or moved for an agent; the profit of the agent's
// at the price it closes at; the deals of its history with their owner; a
// close of its own sent once, confirmed; an answer lost told unknown, never
// sent again; a read-only account refusing every write.
func TestExnessBridge_ServesTheAccountAsABridge(t *testing.T) {
	sim := onExnessSim(t)
	c := newManaged(t)
	account := exnessAccountOf(t, c.store, "Exness demo")
	a := exnessAgent(t, c, "trend", account, "XAUUSD", false)
	magic := agentapi.ExnessMagic(a.ID)
	assert.Equal(t, agentapi.ExnessBridgeURL(exnesstest.AccountID), a.MT5Book().Bridge, "its synthetic book")
	assert.Equal(t, magic, a.MT5Book().Magic)

	manual := sim.OpenManual("XAUUSD", exness.SideBuy, "0.10")
	owned := sim.OpenManual("XAUUSD", exness.SideBuy, "0.02")
	own(t, c.store, a, owned, "XAUUSD", "buy")
	client := &http.Client{Transport: newBridgeTransport(newExnessBridge(c.store)), Timeout: 30 * time.Second}

	status, body := bridgeCall(t, client, http.MethodGet, "/account", nil)
	require.Equal(t, http.StatusOK, status, body)
	var acc struct {
		Login     int64   `json:"login"`
		Currency  string  `json:"currency"`
		Balance   float64 `json:"balance"`
		TradeMode int     `json:"trade_mode"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &acc))
	assert.Equal(t, int64(123456), acc.Login)
	assert.Equal(t, "USD", acc.Currency)
	assert.Equal(t, 10000.0, acc.Balance)
	assert.Equal(t, 0, acc.TradeMode, "demo")

	status, body = bridgeCall(t, client, http.MethodGet, "/positions", nil)
	require.Equal(t, http.StatusOK, status, body)
	var positions []bridgePosition
	require.NoError(t, json.Unmarshal([]byte(body), &positions))
	require.Len(t, positions, 2)
	byTicket := map[string]bridgePosition{}
	for _, p := range positions {
		byTicket[fmt.Sprint(p.Ticket)] = p
	}
	assert.Equal(t, int64(0), byTicket[manual].Magic, "a manual one is nobody's")
	assert.Equal(t, magic, byTicket[owned].Magic, "the agent's")
	assert.Equal(t, 4150.0, byTicket[owned].PriceCurrent, "a long closes at the bid")
	assert.InDelta(t, (4150-4150.2)*0.02*100, byTicket[owned].Profit, 1e-9)

	status, body = bridgeCall(t, client, http.MethodGet, "/symbol?symbol=XAUUSD", nil)
	require.Equal(t, http.StatusOK, status, body)
	var symbol struct {
		Digits    int     `json:"digits"`
		TickValue float64 `json:"trade_tick_value"`
		Contract  float64 `json:"trade_contract_size"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &symbol))
	assert.Equal(t, 2, symbol.Digits)
	assert.InDelta(t, 1.0, symbol.TickValue, 1e-12, "quoted in the account currency: 100 × 0.01")
	status, body = bridgeCall(t, client, http.MethodGet, "/symbol?symbol=NOPE", nil)
	assert.Equal(t, http.StatusNotFound, status, body)
	status, body = bridgeCall(t, client, http.MethodGet, "/tick?symbol=XAUUSD", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"bid":4150`)

	// the official history for the backtests: the closed candles only, of the bid, the spread in points
	minute := time.Now().UTC().Truncate(time.Minute)
	status, body = bridgeCall(t, client, http.MethodGet, fmt.Sprintf("/rates?symbol=XAUUSD&timeframe=M1&from=%d&to=%d",
		minute.Add(-10*time.Minute).Unix(), minute.Add(time.Minute).Unix()), nil)
	require.Equal(t, http.StatusOK, status, body)
	var rates []bridgeRate
	require.NoError(t, json.Unmarshal([]byte(body), &rates))
	if len(rates) == 2 { // the minute turned between the candles set and the read
		rates = rates[:1]
	}
	require.Len(t, rates, 1, "the candle in progress left out")
	assert.Equal(t, bridgeRate{Time: minute.Add(-time.Minute).Unix(), Open: 4148, High: 4151, Low: 4147, Close: 4149,
		Spread: 20}, rates[0])
	status, body = bridgeCall(t, client, http.MethodGet, "/rates?symbol=XAUUSD&timeframe=MN1&from=1&to=2", nil)
	assert.Equal(t, http.StatusBadRequest, status, body)

	// the manual one never closed for the agent, whatever the magic told
	before := len(sim.Mutations())
	for _, magicTold := range []int64{magic, 0} {
		status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionDeal,
			"position": byTicket[manual].Ticket, "volume": 0.1, "magic": magicTold, "symbol": "XAUUSD"})
		assert.Equal(t, http.StatusConflict, status, body)
		assert.Contains(t, body, `"sent":false`)
	}
	status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionSLTP,
		"position": byTicket[manual].Ticket, "sl": 4100, "magic": magic, "symbol": "XAUUSD"})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Len(t, sim.Mutations(), before, "nothing sent")

	// its stop moved, then its position closed: once each, confirmed
	status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionSLTP,
		"position": byTicket[owned].Ticket, "sl": 4100.004, "magic": magic, "symbol": "XAUUSD"})
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"retcode":10009`)
	status, body = bridgeCall(t, client, http.MethodGet, "/positions", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"sl":4100`, "rounded to the digits of the instrument")

	status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionDeal,
		"position": byTicket[owned].Ticket, "volume": 0.02, "magic": magic, "symbol": "XAUUSD"})
	require.Equal(t, http.StatusOK, status, body)
	open := sim.Positions()
	require.Len(t, open, 1)
	assert.Equal(t, manual, open[0].PositionID, "the manual one left")
	mutations := sim.Mutations()
	require.Len(t, mutations, before+2)
	for _, m := range mutations[before:] {
		assert.True(t, strings.HasPrefix(m.IdempotencyKey, "xt-ctl-"), m.IdempotencyKey)
	}

	// the deals of its history: the agent's with its magic number
	status, body = bridgeCall(t, client, http.MethodGet, fmt.Sprintf("/deals?from=%d&to=%d",
		time.Now().Add(-time.Hour).Unix(), time.Now().Add(time.Hour).Unix()), nil)
	require.Equal(t, http.StatusOK, status, body)
	var deals []bridgeDeal
	require.NoError(t, json.Unmarshal([]byte(body), &deals))
	var exits []bridgeDeal
	for _, d := range deals {
		if d.Entry == dealEntryOut {
			exits = append(exits, d)
		}
	}
	require.Len(t, exits, 1)
	assert.Equal(t, magic, exits[0].Magic)
	assert.Equal(t, dealTypeSell, exits[0].Type, "a long closed by a sell")
	assert.InDelta(t, (4150-4150.2)*0.02*100, exits[0].Profit, 0.005)

	// an answer lost: told unknown, never sent again
	again := sim.OpenManual("XAUUSD", exness.SideSell, "0.01")
	own(t, c.store, a, again, "XAUUSD", "sell")
	before = len(sim.Mutations())
	sim.DropAcks(1)
	status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionDeal,
		"position": json.Number(again), "magic": magic, "symbol": "XAUUSD"})
	assert.Equal(t, http.StatusGatewayTimeout, status, body)
	assert.Contains(t, body, `"sent":true`)
	assert.Len(t, sim.Mutations(), before+1, "sent once")

	// read-only: refused before anything is read or sent
	readOnly := true
	_, _, err := c.store.UpdateExnessAccount(context.Background(), account.ID,
		store.ExnessAccountInput{ReadOnly: &readOnly}, store.MT5Change{By: "tests"})
	require.NoError(t, err)
	held := sim.OpenManual("XAUUSD", exness.SideBuy, "0.01")
	own(t, c.store, a, held, "XAUUSD", "buy")
	before = len(sim.Mutations())
	status, body = bridgeCall(t, client, http.MethodPost, "/order", map[string]any{"action": mt5ActionDeal,
		"position": json.Number(held), "magic": magic, "symbol": "XAUUSD"})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "somente leitura")
	assert.Len(t, sim.Mutations(), before)
}

// The profit of a position of an agent in an instrument quoted in another
// currency than the account's isn't known (the API tells no tick value): a
// gap, never zero; a manual one of it listed without its profit.
func TestExnessBridge_ProfitUnknownIsAGap(t *testing.T) {
	sim := onExnessSim(t)
	sim.AddInstrument(exnesstest.Instrument{Name: "USDJPY", Digits: 3, ContractSize: "100000", VolumeMin: "0.01",
		VolumeMax: "100", VolumeStep: "0.01", QuoteCurrency: "JPY", TradeMode: exness.TradeEnabled})
	sim.Quote("USDJPY", 150, 150.01)
	c := newManaged(t)
	account := exnessAccountOf(t, c.store, "Exness demo")
	a := exnessAgent(t, c, "trend", account, "USDJPY", false)
	client := &http.Client{Transport: newBridgeTransport(newExnessBridge(c.store)), Timeout: 30 * time.Second}

	sim.OpenManual("USDJPY", exness.SideBuy, "0.10")
	status, body := bridgeCall(t, client, http.MethodGet, "/positions", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"profit":0`)

	owned := sim.OpenManual("USDJPY", exness.SideBuy, "0.01")
	own(t, c.store, a, owned, "USDJPY", "buy")
	status, body = bridgeCall(t, client, http.MethodGet, "/positions", nil)
	assert.Equal(t, http.StatusBadGateway, status, body)
	assert.Contains(t, body, "valor do ponto")
	status, body = bridgeCall(t, client, http.MethodGet, "/symbol?symbol=USDJPY", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.NotContains(t, body, "trade_tick_value", "unknown, not made up")
}

// exnessAccounts reads the accounts of Exness of the dashboard.
func exnessAccounts(t *testing.T, call func(string, string, any) (*http.Response, string)) ui.ExnessAccountsResponse {
	t.Helper()
	resp, body := call(http.MethodGet, "/api/settings/exness-accounts", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var accounts ui.ExnessAccountsResponse
	require.NoError(t, json.Unmarshal([]byte(body), &accounts))
	return accounts
}

// testOf tests the account of id.
func testOf(t *testing.T, call func(string, string, any) (*http.Response, string), id int64) ui.ExnessAccountTest {
	t.Helper()
	resp, body := call(http.MethodPost, fmt.Sprintf("/api/settings/exness-accounts/%d/test", id), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var result ui.ExnessAccountTest
	require.NoError(t, json.Unmarshal([]byte(body), &result))
	return result
}

// The accounts of Exness on the dashboard: created with their private key
// (parsed, the public half matching), never answered, logged or recorded;
// kept when a change leaves it empty; the test of reads only telling the
// step failing and why (a key without the Trading scope, a real account not
// allowed), no order sent; changed only with their agents stopped; deleted
// only without agents.
func TestExnessAccounts_Settings(t *testing.T) {
	logs := captureLogs(t)
	sim := onExnessSim(t)
	s := newMT5Supervised(t)
	call, _ := settingsSession(t, s.managed)
	seed := exnesstest.PrivateKey[:64]

	request := ui.ExnessAccountRequest{Name: ptrTo("Exness demo"), AccountNumber: ptrTo(exnesstest.AccountID),
		Gateway: ptrTo(exnessGateway), APIKey: ptrTo(exnesstest.APIKey),
		PrivateKey: ptrTo(seed + strings.Repeat("0", 64))}
	resp, body := call(http.MethodPost, "/api/settings/exness-accounts", request)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	assert.Contains(t, body, "chave privada")
	assert.NotContains(t, body, seed, "never echoed")
	request.Gateway = ptrTo("http://gateway.exness.test")
	request.PrivateKey = ptrTo(exnesstest.PrivateKey)
	resp, body = call(http.MethodPost, "/api/settings/exness-accounts", request)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	assert.Contains(t, body, "https://")

	request.Gateway = ptrTo(exnessGateway)
	resp, body = call(http.MethodPost, "/api/settings/exness-accounts", request)
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var created ui.ExnessAccountInfo
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	assert.True(t, created.PrivateKeySet)
	assert.NotContains(t, body, seed)
	listed := exnessAccounts(t, call)
	require.Len(t, listed.Accounts, 1)
	assert.Equal(t, exnesstest.APIKey, listed.Accounts[0].APIKey, "the identifier of the key, not a secret")

	result := testOf(t, call, created.ID)
	assert.True(t, result.OK, "%+v", result)
	assert.Equal(t, store.ExnessKindDemo, result.Kind)
	assert.Equal(t, "USD", result.Currency)
	require.Len(t, result.Steps, 4)
	assert.Contains(t, result.Note, "só faz leituras")
	assert.Empty(t, sim.Mutations(), "no order")
	listed = exnessAccounts(t, call)
	assert.Equal(t, store.ExnessKindDemo, listed.Accounts[0].Kind)
	assert.NotZero(t, listed.Accounts[0].CheckedAt)

	// a key of Partnership or Transfers: no Trading, told where it fails
	sim.SetScope(exnesstest.ScopeNone)
	requests := len(sim.Requests())
	result = testOf(t, call, created.ID)
	assert.False(t, result.OK)
	assert.Equal(t, ui.ExnessStepDiscovery, result.Failed)
	assert.Contains(t, result.Error, "1002")
	assert.Contains(t, result.Guidance, "Trading")
	assert.Contains(t, result.Guidance, "Partnership")
	assert.Len(t, sim.Requests(), requests+1, "a permission refused isn't retried")
	assert.NotEmpty(t, exnessAccounts(t, call).Accounts[0].CheckError)
	sim.SetScope(exnesstest.ScopeFull)

	// a real account without "Permitir conta real"
	sim.SetDemo(false)
	result = testOf(t, call, created.ID)
	assert.False(t, result.OK)
	assert.Equal(t, ui.ExnessStepEnviron, result.Failed)
	assert.Equal(t, store.ExnessKindReal, result.Kind)
	sim.SetDemo(true)

	// the private key kept by a change leaving it empty
	resp, body = call(http.MethodPatch, fmt.Sprintf("/api/settings/exness-accounts/%d", created.ID),
		ui.ExnessAccountRequest{Name: ptrTo("Exness"), PrivateKey: ptrTo("")})
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	assert.True(t, testOf(t, call, created.ID).OK, "the same key")

	// an agent of it running: its access unchanged; its account kept
	account, err := s.store.ExnessAccount(context.Background(), created.ID)
	require.NoError(t, err)
	agent := exnessAgent(t, s.managed, "trend", account, "XAUUSD", false)
	s.mu.Lock()
	s.running[agent.Name] = true
	s.mu.Unlock()
	resp, body = call(http.MethodPatch, fmt.Sprintf("/api/settings/exness-accounts/%d", created.ID),
		ui.ExnessAccountRequest{ReadOnly: boolPtr(true)})
	assert.Equal(t, http.StatusConflict, resp.StatusCode, body)
	assert.Contains(t, body, "trend")
	resp, body = call(http.MethodPatch, fmt.Sprintf("/api/settings/exness-accounts/%d", created.ID),
		ui.ExnessAccountRequest{Name: ptrTo("Exness demo")})
	assert.Equal(t, http.StatusOK, resp.StatusCode, body, "its nickname changes")
	resp, body = call(http.MethodDelete, fmt.Sprintf("/api/settings/exness-accounts/%d", created.ID), nil)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, body)

	resp, body = call(http.MethodGet, fmt.Sprintf("/api/settings/exness-accounts/%d/events", created.ID), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var events ui.ExnessAccountEventsResponse
	require.NoError(t, json.Unmarshal([]byte(body), &events))
	kinds := []string{}
	for _, e := range events.Events {
		kinds = append(kinds, e.Kind)
	}
	assert.Contains(t, kinds, store.ExnessCreated)
	assert.Contains(t, kinds, store.ExnessLinked)
	assert.Contains(t, kinds, store.ExnessTested)
	for _, text := range []string{body, logs.String()} {
		assert.NotContains(t, text, seed, "the private key never recorded nor logged")
	}
}

// patchAgent changes the agent of name with request.
func patchAgent(t *testing.T, call func(string, string, any) (*http.Response, string), name string,
	request ui.AgentSettingsRequest) (int, string) {
	t.Helper()
	resp, body := call(http.MethodPatch, "/api/settings/agents/"+name, request)
	return resp.StatusCode, body
}

// An agent moved between its bridge of MT5 and an account of Exness on the
// dashboard (Ponte, then Conta): one account only; never while it runs, nor
// while it holds a position, a pending order or a request of unknown
// outcome on its current venue (read on the account, never taken as flat),
// nor to an account where its instruments aren't tradable; its link of MT5
// removed, its history kept; never authorized for a real account by itself;
// its settings then carrying its account of Exness and its private key for
// the agent only, never on its command line.
func TestExnessAccounts_LinkAgent(t *testing.T) {
	sim := onExnessSim(t)
	s := newMT5Supervised(t)
	ctx := context.Background()
	call, _ := settingsSession(t, s.managed)
	account := exnessAccountOf(t, s.store, "Exness demo")
	a := s.agent(t, "trend", "trend", false, func(a *store.Agent) {
		a.Params = store.Params{"pair": "XAUUSD", "lot": "0.01"}
	})
	mt5, err := s.store.CreateMT5Account(ctx, store.MT5AccountInput{Name: ptrTo("MT5 demo"),
		Login: ptrTo[int64](90807060), Server: ptrTo("Exness-MT5Trial"), BridgeURL: ptrTo(s.bridge.URL),
		BridgeToken: secret("bridge-token")}, false, "", store.MT5Change{By: "tests"})
	require.NoError(t, err)
	require.NoError(t, s.store.SetAgentMT5Account(ctx, a.ID, &mt5.ID, store.MT5Change{By: "tests"}))

	status, body := patchAgent(t, call, "trend", ui.AgentSettingsRequest{MT5AccountID: ptrTo(mt5.ID),
		ExnessAccountID: ptrTo(account.ID)})
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "uma conta só")

	s.mu.Lock()
	s.running["trend"] = true
	s.mu.Unlock()
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{ExnessAccountID: ptrTo(account.ID)})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "Pare o agente")
	s.mu.Lock()
	s.running["trend"] = false
	s.mu.Unlock()

	// its instruments not on the account: refused, nothing changed
	_, err = s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Params: store.Params{"pair": "XAUUSDm", "lot": "0.01"}})
	require.NoError(t, err)
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{ExnessAccountID: ptrTo(account.ID)})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "XAUUSDm")
	_, err = s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Params: store.Params{"pair": "XAUUSD", "lot": "0.01"}})
	require.NoError(t, err)
	again, err := s.store.Agent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeMT5, again.Venue())

	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{ExnessAccountID: ptrTo(account.ID),
		ExnessRealAllowed: boolPtr(false)})
	require.Equal(t, http.StatusOK, status, body)
	var settings ui.AgentSettings
	require.NoError(t, json.Unmarshal([]byte(body), &settings))
	assert.Equal(t, ui.ExchangeExness, settings.Exchange)
	assert.Equal(t, account.ID, settings.ExnessAccountID)
	assert.False(t, settings.ExnessRealAllowed)
	assert.Zero(t, settings.MT5AccountID, "its link of MT5 removed")
	again, err = s.store.Agent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeExness, again.Venue())
	assert.Nil(t, again.MT5AccountOf())

	cfg, err := configOf(ctx, s.store, again)
	require.NoError(t, err)
	require.NotNil(t, cfg.Account)
	assert.Equal(t, agentapi.ExchangeExness, cfg.Account.Venue())
	require.NotNil(t, cfg.Account.Exness)
	assert.Equal(t, exnesstest.PrivateKey, cfg.Account.Exness.PrivateKey, "for the agent, signing")
	assert.Empty(t, cfg.Account.BridgeToken)
	assert.False(t, cfg.Account.RealAllowed)
	args := strings.Join(cfg.Args(), " ")
	assert.Contains(t, args, "-exchange=exness")
	assert.NotContains(t, args, exnesstest.PrivateKey[:64], "never on its command line")

	// a position of it open on the account: kept there until closed
	held := sim.OpenManual("XAUUSD", exness.SideBuy, "0.01")
	own(t, s.store, again, held, "XAUUSD", "buy")
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{MT5AccountID: ptrTo(mt5.ID)})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "#"+held)

	// the account out of reach: never taken as flat
	sim.SetScope(exnesstest.ScopeNone)
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{MT5AccountID: ptrTo(mt5.ID)})
	assert.Equal(t, http.StatusConflict, status, body)
	sim.SetScope(exnesstest.ScopeFull)

	// closed, a request of unknown outcome left: reconciled first
	_, err = exnessClientOf(t, sim).ClosePosition(ctx, held, "", "xt-test-close-1")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(sim.Positions()) == 0 }, 5*time.Second, 10*time.Millisecond)
	own(t, s.store, again, "intent:xt-unknown-1", "XAUUSD", "buy")
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{MT5AccountID: ptrTo(mt5.ID)})
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "resultado incerto")
	require.NoError(t, s.store.SaveExnessPosition(ctx, a.ID, agentapi.VenuePosition{AccountID: exnesstest.AccountID,
		PositionID: "intent:xt-unknown-1", Pair: "XAUUSD", Side: "buy", Closed: ptrTo(time.Now())}))

	// back on MT5: its link of Exness removed, recorded, the real half off
	status, body = patchAgent(t, call, "trend", ui.AgentSettingsRequest{MT5AccountID: ptrTo(mt5.ID)})
	require.Equal(t, http.StatusOK, status, body)
	settings = ui.AgentSettings{}
	require.NoError(t, json.Unmarshal([]byte(body), &settings))
	assert.Equal(t, ui.ExchangeMT5, settings.Exchange)
	assert.Equal(t, mt5.ID, settings.MT5AccountID)
	assert.Zero(t, settings.ExnessAccountID)
	positions, err := s.store.ExnessPositionsOf(ctx, a.ID, false)
	require.NoError(t, err)
	assert.NotEmpty(t, positions, "its history kept")
	assert.Empty(t, sim.Mutations()[1:], "nothing sent by a switch but the close of the test")
}

// exnessClientOf returns a client of the simulator, as the trader by hand.
func exnessClientOf(t *testing.T, sim *exnesstest.Server) *exness.Client {
	t.Helper()
	client, err := exness.New(sim.Options())
	require.NoError(t, err)
	return client
}

// Two agents trading live the same instrument of the same account of
// Exness: the second one refused while the first runs (the positions of the
// API don't tell their agent), whatever their magic numbers; another
// instrument, or another account, admitted.
func TestManager_ExnessBooksConflict(t *testing.T) {
	c := newManaged(t)
	xau := agentapi.MT5Book{Bridge: agentapi.ExnessBridgeURL("123456"), Magic: agentapi.ExnessMagic(1),
		Pairs: []string{"XAUUSD"}}
	c.manager.mu.Lock()
	c.manager.launched["first"] = launch{live: true, book: xau}
	c.manager.mu.Unlock()
	sup := c.manager.supervisor
	sup.mu.Lock()
	sup.processes["first"] = &process{} // running
	sup.mu.Unlock()
	t.Cleanup(func() { sup.mu.Lock(); delete(sup.processes, "first"); sup.mu.Unlock() })

	second := xau
	second.Magic = agentapi.ExnessMagic(2)
	c.manager.mu.Lock()
	defer c.manager.mu.Unlock()
	err := c.manager.conflict("second", true, second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conta Exness 123456")
	assert.NoError(t, c.manager.conflict("second", false, second), "paper holds nothing")
	other := second
	other.Pairs = []string{"EURUSD"}
	assert.NoError(t, c.manager.conflict("second", true, other))
	elsewhere := second
	elsewhere.Bridge = agentapi.ExnessBridgeURL("654321")
	assert.NoError(t, c.manager.conflict("second", true, elsewhere))
}

// The accounts of Exness in the configuration file: exported with their key
// only sealed with the password, never in clear; imported with their agents
// linked (the real half kept), the same file again unchanged; a new one
// without its key refused.
func TestConfigFile_ExnessRoundTrip(t *testing.T) {
	source := newManaged(t)
	ctx := context.Background()
	account := exnessAccountOf(t, source.store, "Exness demo")
	exnessAgent(t, source, "trend", account, "XAUUSD", true)
	exporter := configSessions(t, source).as(ui.AllPermissions()...)
	status, file, body := exportOf(t, exporter, ui.ConfigExportRequest{Selection: everything(t, exporter),
		IncludeSecrets: true, Password: "the file password"})
	require.Equal(t, http.StatusOK, status, body)
	assert.NotContains(t, body, exnesstest.PrivateKey[:64], "sealed")
	require.Len(t, file.ExnessAccounts, 1)
	assert.Equal(t, exnesstest.AccountID, file.ExnessAccounts[0].AccountNumber)
	sealed, err := openConfigSecrets(file.Secrets, "the file password")
	require.NoError(t, err)
	assert.Equal(t, exnesstest.PrivateKey, sealed.ExnessAccounts["Exness demo"])

	target := newManaged(t)
	importer := configSessions(t, target).as(ui.AllPermissions()...)
	status, preview, body := importOf(t, importer, ui.ConfigImportRequest{File: file}, false)
	require.Equal(t, http.StatusOK, status, body)
	assert.NotEmpty(t, itemOf(t, preview, ui.ConfigSectionExnessAccounts, "Exness demo").Error,
		"a new one needs its key")

	status, preview, body = importOf(t, importer, ui.ConfigImportRequest{File: file, Password: "the file password"},
		false)
	require.Equal(t, http.StatusOK, status, body)
	selection := map[string][]string{}
	for _, section := range preview.Sections {
		for _, it := range section.Items {
			selection[section.Key] = append(selection[section.Key], it.Key)
		}
	}
	status, imported, body := importOf(t, importer, ui.ConfigImportRequest{File: file, Password: "the file password",
		Selection: selection}, true)
	require.Equal(t, http.StatusOK, status, body)
	require.True(t, imported.Applied, body)
	trend, err := target.store.AgentByName(ctx, "trend")
	require.NoError(t, err)
	require.NotNil(t, trend.ExnessAccountOf())
	assert.Equal(t, "Exness demo", trend.ExnessAccountOf().Name)
	assert.True(t, trend.ExnessLink.RealAllowed, "its half of the double authorization, as exported")
	key, err := target.store.ExnessPrivateKey(*trend.ExnessAccountOf())
	require.NoError(t, err)
	assert.Equal(t, exnesstest.PrivateKey, key)

	status, preview, body = importOf(t, importer, ui.ConfigImportRequest{File: file, Password: "the file password"},
		false)
	require.Equal(t, http.StatusOK, status, body)
	for key, state := range statuses(preview) {
		assert.Equal(t, ui.ConfigStatusSame, state, key)
	}
}

// An agent created on an account of Exness from the dashboard: its
// instruments checked on the account first; created and linked at once, its
// placeholder bridge never dialed; a second one live on the same instrument
// of the same account refused, nothing of it left.
func TestExnessAccounts_CreateAgent(t *testing.T) {
	onExnessSim(t)
	c := newManaged(t)
	ctx := context.Background()
	call, _ := settingsSession(t, c)
	account := exnessAccountOf(t, c.store, "Exness demo")
	request := func(name, address, pair string) ui.AgentCreateRequest {
		return ui.AgentCreateRequest{Name: name, Kind: "trend", Mode: "live", APIAddress: address, Enabled: true,
			Launched: boolPtr(false), Params: map[string]string{"strategy": "matrend", "pair": pair, "lot": "0.01"},
			ExnessAccountID: ptrTo(account.ID)}
	}

	resp, body := call(http.MethodPost, "/api/settings/agents", request("gold", "localhost:15610", "XAUUSDm"))
	assert.Equal(t, http.StatusConflict, resp.StatusCode, body)
	assert.Contains(t, body, "XAUUSDm")

	for lot, why := range map[string]string{"0.001": "abaixo do mínimo", "0.015": "múltiplo do passo",
		"500": "passa do máximo", "XAUUSD=0.005": "abaixo do mínimo"} {
		refused := request("gold", "localhost:15610", "XAUUSD")
		refused.Params["lot"] = lot
		resp, body = call(http.MethodPost, "/api/settings/agents", refused)
		assert.Equal(t, http.StatusConflict, resp.StatusCode, body)
		assert.Contains(t, body, why, lot)
	}
	units := request("gold", "localhost:15610", "XAUUSD")
	units.Params["lot"], units.Params["mt5-size"] = "0.5", "unit" // 0.005 lot of 100 units
	resp, body = call(http.MethodPost, "/api/settings/agents", units)
	assert.Equal(t, http.StatusConflict, resp.StatusCode, body)

	resp, body = call(http.MethodPost, "/api/settings/agents", request("gold", "localhost:15610", "XAUUSD"))
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	settings := agentSettingsOf(t, body)
	assert.Equal(t, ui.ExchangeExness, settings.Exchange)
	assert.Equal(t, account.ID, settings.ExnessAccountID)
	assert.False(t, settings.ExnessRealAllowed, "never authorized by itself")
	gold, err := c.store.AgentByName(ctx, "gold")
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExnessBridgeURL(exnesstest.AccountID), gold.Account.BridgeURL, "its placeholder")

	resp, body = call(http.MethodPost, "/api/settings/agents", request("gold2", "localhost:15611", "XAUUSD"))
	assert.Equal(t, http.StatusConflict, resp.StatusCode, body)
	assert.Contains(t, body, "gold")
	_, err = c.store.AgentByName(ctx, "gold2")
	assert.ErrorIs(t, err, store.ErrNotFound, "created and linked at once, or not at all")

	resp, body = call(http.MethodPost, "/api/settings/agents", request("euro", "localhost:15612", "EURUSD"))
	assert.Equal(t, http.StatusCreated, resp.StatusCode, body, "another instrument")
}
