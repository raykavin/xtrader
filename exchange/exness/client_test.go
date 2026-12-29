package exness_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/exchange/exness/exnesstest"
)

func newClient(t *testing.T, s *exnesstest.Server) *exness.Client {
	t.Helper()
	client, err := exness.New(s.Options())
	require.NoError(t, err)
	return client
}

func countPaths(requests []exnesstest.Request, prefix string) int {
	n := 0
	for _, r := range requests {
		if strings.HasPrefix(r.Path, prefix) {
			n++
		}
	}
	return n
}

// The Access Point discovered once on the Gateway, kept for the requests
// after; the account read from it, its identity checked; every request
// signed (the simulator verifies them).
func TestClient_DiscoveryCachedAndAccount(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	client := newClient(t, s)
	ctx := context.Background()

	details, err := client.Account(ctx)
	require.NoError(t, err)
	assert.Equal(t, exnesstest.AccountID, details.AccountID)
	assert.True(t, details.IsDemo)
	_, err = client.Snapshot(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, countPaths(s.Requests(), "/v1/trading/access-point"), "discovered once")
	assert.Equal(t, "/v1/trading/access-point?account_id=123456", s.Requests()[0].Path)
}

// A key without the Trading scope (Partnership, Transfers): 1002 on the
// discovery, never retried, its guidance telling the scopes.
func TestClient_PermissionDeniedNotRetried(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	s.SetScope(exnesstest.ScopeNone)
	opts := s.Options()
	opts.ReadRetries = 3
	client, err := exness.New(opts)
	require.NoError(t, err)

	_, err = client.Account(context.Background())
	apiErr, ok := exness.AsAPIError(err)
	require.True(t, ok, "%v", err)
	assert.True(t, apiErr.PermissionDenied())
	assert.Equal(t, http.StatusForbidden, apiErr.Status)
	assert.Equal(t, 1, len(s.Requests()), "no retry of a permission error")
	guidance := exness.Guidance(err)
	assert.Contains(t, guidance, "Trading")
	assert.Contains(t, guidance, "Read-only")
	assert.Contains(t, guidance, "Full Access")
	assert.Contains(t, guidance, "Partnership e Transfers não dão acesso a Trading")
}

// An Access Point outside the domains allowed, or not HTTPS, is refused
// before any signed header reaches it; the discovery answering another
// account too.
func TestClient_AccessPointChecked(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	opts := s.Options()
	opts.InsecureLoopback = true
	for _, point := range []string{"https://evil.example.org", "http://ap.exness.com", "https://ap.exness.com/v1",
		"https://user:pw@ap.exness.com"} {
		s.SetAccessPoint(point)
		client, err := exness.New(opts)
		require.NoError(t, err)
		_, err = client.Account(context.Background())
		require.Error(t, err, point)
		assert.Equal(t, 0, countPaths(s.Requests(), "/v1/configuration"), "nothing sent to %s", point)
	}

	s.SetAccessPoint("")
	s.AnswerOtherAccount("999")
	client, err := exness.New(opts)
	require.NoError(t, err)
	_, err = client.Account(context.Background())
	require.ErrorContains(t, err, "999")
}

// The configuration refused: a Gateway not HTTPS (outside the loopback of
// the tests) or with a path, an account not a number, no signer.
func TestClient_ConfigRefused(t *testing.T) {
	signer, err := exness.NewSigner(exnesstest.APIKey, exnesstest.PrivateKey)
	require.NoError(t, err)
	for _, opts := range []exness.Options{
		{Gateway: "http://gw.exness.com", AccountID: "1", Signer: signer},
		{Gateway: "https://gw.exness.com/path", AccountID: "1", Signer: signer},
		{Gateway: "https://gw.exness.com", AccountID: "01", Signer: signer},
		{Gateway: "https://gw.exness.com", AccountID: "abc", Signer: signer},
		{Gateway: "https://gw.exness.com", AccountID: "1"},
	} {
		_, err := exness.New(opts)
		require.ErrorIs(t, err, exness.ErrInvalidConfig, "%+v", opts)
	}
}

// A read retried after a transient unavailability; a mutating request never
// (its caller reconciles first, with the same key).
func TestClient_RetriesOnlyReads(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	opts := s.Options()
	opts.ReadRetries = 2
	client, err := exness.New(opts)
	require.NoError(t, err)
	ctx := context.Background()
	_, err = client.Account(ctx)
	require.NoError(t, err)

	s.Quote("XAUUSD", 2000, 2000.2)
	s.RejectNext(&exness.APIError{Status: 503, Code: exness.CodeSystemUnavailable, Name: "SYSTEM_TEMPORARY_UNAVAILABLE"})
	_, err = client.OpenPosition(ctx, exness.OpenPositionRequest{Instrument: "XAUUSD", Side: exness.SideBuy,
		Volume: "0.01"}, "xt-test-00001")
	apiErr, ok := exness.AsAPIError(err)
	require.True(t, ok)
	assert.True(t, apiErr.Transient())
	assert.Len(t, s.Mutations(), 1, "not retried")
	assert.Empty(t, s.Positions())
}

// The same idempotency key and payload answer the first operation, executed
// once; the same key with another payload refused.
func TestClient_Idempotency(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	client := newClient(t, s)
	ctx := context.Background()
	s.Quote("XAUUSD", 2000, 2000.2)
	request := exness.OpenPositionRequest{Instrument: "XAUUSD", Side: exness.SideBuy, Volume: "0.01"}
	first, err := client.OpenPosition(ctx, request, "xt-same-key")
	require.NoError(t, err)
	again, err := client.OpenPosition(ctx, request, "xt-same-key")
	require.NoError(t, err)
	assert.Equal(t, first.OperationID, again.OperationID)
	assert.Len(t, s.Positions(), 1, "executed once")

	request.Volume = "0.02"
	_, err = client.OpenPosition(ctx, request, "xt-same-key")
	require.Error(t, err)
	assert.Len(t, s.Positions(), 1)

	status, err := client.Operation(ctx, first.OperationID)
	require.NoError(t, err)
	assert.Equal(t, exness.OperationConfirmed, status.Status)
	assert.Equal(t, "xt-same-key", status.ClientRequestID)
}

// A modification sends only the fields set; "" removes a level (null).
func TestModifyOrderRequest_JSON(t *testing.T) {
	stop, none := "1990.5", ""
	data, err := json.Marshal(exness.ModifyOrderRequest{StopLossPrice: &stop, TakeProfitPrice: &none})
	require.NoError(t, err)
	assert.JSONEq(t, `{"stop_loss_price":"1990.5","take_profit_price":null}`, string(data))
}

// The streams: the ticks of the instruments subscribed, the events with the
// snapshot first, reconnected after a cut (the snapshot again, the baseline).
func TestClient_StreamsReconnect(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	client := newClient(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var ticks []exness.Tick
	var snapshots, connects atomic.Int32
	handler := exness.StreamHandler{
		OnTick: func(tick exness.Tick) { mu.Lock(); ticks = append(ticks, tick); mu.Unlock() },
		OnEvent: func(e exness.Event) {
			if e.Type == exness.EventTradingSnapshot {
				snapshots.Add(1)
			}
		},
		OnState: func(state exness.StreamState) {
			if state.Connected {
				connects.Add(1)
			}
		},
	}
	opts := exness.StreamOptions{Backoff: func(int) time.Duration { return 10 * time.Millisecond }}
	go func() { _ = client.RunTicks(ctx, []string{"XAUUSD"}, handler, opts) }()
	go func() { _ = client.RunEvents(ctx, handler, opts) }()
	require.Eventually(t, func() bool { ticksN, events := s.Streams(); return ticksN == 1 && events == 1 },
		5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool { return snapshots.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		s.Quote("XAUUSD", 2001, 2001.3)
		mu.Lock()
		defer mu.Unlock()
		return len(ticks) > 0
	}, 5*time.Second, 20*time.Millisecond)
	s.Quote("EURUSD", 1.1, 1.1001) // not subscribed

	s.CutStreams()
	require.Eventually(t, func() bool { return snapshots.Load() == 2 && connects.Load() >= 4 }, 5*time.Second,
		10*time.Millisecond, "reconnected, the snapshot again")
	mu.Lock()
	for _, tick := range ticks {
		assert.Equal(t, "XAUUSD", tick.Instrument)
	}
	mu.Unlock()
}

// A handshake refused for the credentials is fatal: the stream stops, its
// error returned, no reconnection loop.
func TestClient_StreamAuthFatal(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	client := newClient(t, s)
	_, err := client.Account(context.Background()) // discovered
	require.NoError(t, err)
	s.SetScope(exnesstest.ScopeNone)
	var fatal atomic.Bool
	err = client.RunEvents(context.Background(), exness.StreamHandler{OnState: func(state exness.StreamState) {
		if state.Fatal {
			fatal.Store(true)
		}
	}}, exness.StreamOptions{})
	apiErr, ok := exness.AsAPIError(err)
	require.True(t, ok, "%v", err)
	assert.True(t, apiErr.PermissionDenied())
	assert.True(t, fatal.Load())
}
