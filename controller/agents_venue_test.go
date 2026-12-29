//go:build unix

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/store"
	"github.com/raykavin/xtrader/ui"
)

// venueOf asks a bulk switch of the bridge with call.
func venueSwitch(t *testing.T, call func(string, string, any) (*http.Response, string),
	request ui.AgentsVenueRequest) ui.AgentsVenueResponse {
	t.Helper()
	resp, body := call(http.MethodPost, "/api/settings/agents/venue", request)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	var response ui.AgentsVenueResponse
	require.NoError(t, json.Unmarshal([]byte(body), &response))
	return response
}

// statusesOf returns the outcome of each agent of response, by name.
func statusesOf(response ui.AgentsVenueResponse) map[string]ui.AgentsVenueResult {
	out := map[string]ui.AgentsVenueResult{}
	for _, r := range response.Results {
		out[r.Agent] = r
	}
	return out
}

// newVenueSupervised returns a supervisor of the tests whose agents run while
// in its running map and enabled: disabling one stops it.
func newVenueSupervised(t *testing.T) *supervised {
	t.Helper()
	s := newMT5Supervised(t)
	s.dashboard.settings.mt5.stateOf = func(name string) AgentState {
		var state AgentState
		a, err := s.store.AgentByName(context.Background(), name)
		s.mu.Lock()
		state.Running = err == nil && a.Enabled && s.running[name]
		s.mu.Unlock()
		return state
	}
	return s
}

// The bridge of agents switched in bulk: a preview checks each one as its
// own form would and changes nothing; applied, the agents stopped and flat
// switched (in paper when asked), the others refused with why (running,
// holding a position, the account unreadable, an asset missing on the
// account of Exness, unknown), each one told, the switch recorded.
func TestAgentsVenue_BulkSwitch(t *testing.T) {
	sim := onExnessSim(t)
	s := newVenueSupervised(t)
	ctx := context.Background()
	call, _ := settingsSession(t, s.managed)
	exnessAcc := exnessAccountOf(t, s.store, "Exness demo")
	mt5, err := s.store.CreateMT5Account(ctx, store.MT5AccountInput{Name: ptrTo("MT5 demo"),
		Login: ptrTo[int64](90807060), Server: ptrTo("Exness-MT5Trial"), BridgeURL: ptrTo(s.bridge.URL),
		BridgeToken: secret("bridge-token")}, false, "", store.MT5Change{By: "tests"})
	require.NoError(t, err)
	down, err := s.store.CreateMT5Account(ctx, store.MT5AccountInput{Name: ptrTo("MT5 fora"),
		Login: ptrTo[int64](90807061), Server: ptrTo("Exness-MT5Trial"), BridgeURL: ptrTo("http://127.0.0.1:1"),
		BridgeToken: secret("bridge-token")}, false, "", store.MT5Change{By: "tests"})
	require.NoError(t, err)
	onMT5 := func(name, pair string, account store.MT5Account, magic int64) store.Agent {
		a := s.agent(t, name, "trend", false, func(a *store.Agent) {
			a.Params = store.Params{"pair": pair, "lot": "0.01"}
			a.Account.Magic = &magic
		})
		require.NoError(t, s.store.SetAgentMT5Account(ctx, a.ID, &account.ID, store.MT5Change{By: "tests"}))
		return a
	}
	onMT5("flat", "XAUUSD", mt5, 101)
	onMT5("holder", "XAUUSD", mt5, 102)
	onMT5("running", "XAUUSD", mt5, 103)
	onMT5("stranger", "XAUUSDm", mt5, 104)
	onMT5("unreadable", "XAUUSD", down, 105)
	_, err = s.store.UpdateAgent(ctx, s.agentID(t, "running"), store.AgentUpdate{Enabled: ptr(true)})
	require.NoError(t, err)
	s.mu.Lock()
	s.running["running"] = true
	s.mu.Unlock()
	s.bridge.set(protected(1, 102))
	names := []string{"flat", "holder", "running", "stranger", "unreadable", "ghost"}

	for name, request := range map[string]ui.AgentsVenueRequest{
		"no agents":    {Exchange: ui.ExchangeExness, AccountID: exnessAcc.ID},
		"no bridge":    {Agents: names, AccountID: exnessAcc.ID},
		"no account":   {Agents: names, Exchange: ui.ExchangeExness},
		"live mode":    {Agents: names, Exchange: ui.ExchangeExness, AccountID: exnessAcc.ID, Mode: "live"},
		"enable alone": {Agents: names, Exchange: ui.ExchangeExness, AccountID: exnessAcc.ID, EnableAfter: true},
		"real on MT5":  {Agents: names, Exchange: ui.ExchangeMT5, AccountID: mt5.ID, RealAllowed: true},
	} {
		resp, body := call(http.MethodPost, "/api/settings/agents/venue", request)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "%s: %s", name, body)
	}

	request := ui.AgentsVenueRequest{Agents: names, Exchange: ui.ExchangeExness, AccountID: exnessAcc.ID,
		Mode: "paper", Preview: true, Reason: "teste da Exness"}
	preview := venueSwitch(t, call, request)
	assert.True(t, preview.Preview)
	assert.Equal(t, "Exness demo", preview.Account)
	got := statusesOf(preview)
	assert.Equal(t, ui.VenueWouldMove, got["flat"].Status, got["flat"].Detail)
	assert.Equal(t, "MetaTrader 5 · MT5 demo", got["flat"].From)
	assert.Equal(t, ui.VenueRefused, got["holder"].Status)
	assert.Contains(t, got["holder"].Detail, "#1")
	assert.Equal(t, ui.VenueRefused, got["running"].Status)
	assert.Contains(t, got["running"].Detail, "Pare o agente")
	assert.Equal(t, ui.VenueRefused, got["stranger"].Status)
	assert.Contains(t, got["stranger"].Detail, "XAUUSDm")
	assert.Equal(t, ui.VenueRefused, got["unreadable"].Status)
	assert.Contains(t, got["unreadable"].Detail, "não puderam ser lidas", "never taken as flat")
	assert.Equal(t, ui.VenueRefused, got["ghost"].Status)
	flat, err := s.store.AgentByName(ctx, "flat")
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeMT5, flat.Venue(), "a preview changes nothing")
	assert.Equal(t, "live", flat.Mode)

	request.Preview = false
	applied := venueSwitch(t, call, request)
	assert.Equal(t, 1, applied.Moved)
	got = statusesOf(applied)
	assert.Equal(t, ui.VenueMoved, got["flat"].Status)
	flat, err = s.store.AgentByName(ctx, "flat")
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeExness, flat.Venue())
	assert.Equal(t, "paper", flat.Mode, "in paper as asked")
	assert.False(t, flat.ExnessLink.RealAllowed, "never authorized by itself")
	runner, err := s.store.AgentByName(ctx, "running")
	require.NoError(t, err)
	assert.True(t, runner.Enabled, "left as it was")
	assert.Equal(t, agentapi.ExchangeMT5, runner.Venue())
	events, err := s.store.ExnessAccountEvents(ctx, exnessAcc.ID, 10)
	require.NoError(t, err)
	assert.Equal(t, store.ExnessLinked, events[0].Kind)
	assert.Contains(t, events[0].Reason, "teste da Exness")
	assert.Empty(t, sim.Mutations(), "nothing sent to the broker")

	again := venueSwitch(t, call, request)
	assert.Equal(t, ui.VenueUnchanged, statusesOf(again)["flat"].Status)

	// stopped first, then enabled again: on the account, back to running
	stop := ui.AgentsVenueRequest{Agents: []string{"running"}, Exchange: ui.ExchangeExness, AccountID: exnessAcc.ID,
		Mode: "paper", StopEnabled: true, EnableAfter: true}
	stop.Preview = true
	assert.Equal(t, ui.VenueWouldMove, statusesOf(venueSwitch(t, call, stop))["running"].Status)
	stop.Preview = false
	result := statusesOf(venueSwitch(t, call, stop))["running"]
	assert.Equal(t, ui.VenueMoved, result.Status, result.Detail)
	assert.True(t, result.Stopped)
	assert.True(t, result.Enabled)
	runner, err = s.store.AgentByName(ctx, "running")
	require.NoError(t, err)
	assert.True(t, runner.Enabled)
	assert.Equal(t, agentapi.ExchangeExness, runner.Venue())

	// back on MT5 in bulk
	back := venueSwitch(t, call, ui.AgentsVenueRequest{Agents: []string{"flat"}, Exchange: ui.ExchangeMT5,
		AccountID: mt5.ID})
	assert.Equal(t, ui.VenueMoved, statusesOf(back)["flat"].Status, statusesOf(back)["flat"].Detail)
	flat, err = s.store.AgentByName(ctx, "flat")
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeMT5, flat.Venue())
	assert.Equal(t, mt5.ID, flat.MT5AccountOf().ID)
}

// A preview of agents that would trade the same asset of one account of
// Exness live: the second one of the batch refused, though the preview rolls
// each switch back; in paper, both taken.
func TestAgentsVenue_ConflictInTheBatch(t *testing.T) {
	onExnessSim(t)
	s := newVenueSupervised(t)
	ctx := context.Background()
	call, _ := settingsSession(t, s.managed)
	account := exnessAccountOf(t, s.store, "Exness demo")
	for i, name := range []string{"first", "second"} {
		a := s.agent(t, name, "trend", true, func(a *store.Agent) {
			a.Params = store.Params{"pair": "XAUUSD", "lot": "0.01"}
			a.Account = &store.Account{BridgeURL: s.bridge.URL, Magic: ptr(int64(201 + i))}
			a.Launched = false
		})
		require.NoError(t, s.store.SetAgentSecrets(ctx, a.ID, store.AgentSecrets{BridgeToken: secret("bridge-token")}))
	}

	request := ui.AgentsVenueRequest{Agents: []string{"first", "second"}, Exchange: ui.ExchangeExness,
		AccountID: account.ID, Preview: true}
	got := statusesOf(venueSwitch(t, call, request))
	assert.Equal(t, ui.VenueWouldMove, got["first"].Status, got["first"].Detail)
	assert.Equal(t, ui.VenueRefused, got["second"].Status)
	assert.Contains(t, got["second"].Detail, "deste lote")

	request.Mode = "paper"
	got = statusesOf(venueSwitch(t, call, request))
	assert.Equal(t, ui.VenueWouldMove, got["first"].Status, got["first"].Detail)
	assert.Equal(t, ui.VenueWouldMove, got["second"].Status, got["second"].Detail)
}

// agentID returns the ID of the agent of name.
func (s *supervised) agentID(t *testing.T, name string) int64 {
	t.Helper()
	a, err := s.store.AgentByName(context.Background(), name)
	require.NoError(t, err)
	return a.ID
}
