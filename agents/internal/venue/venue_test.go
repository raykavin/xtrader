package venue

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/exchange"
	"github.com/raykavin/xtrader/exchange/exness/exnesstest"
)

// The paper mode reads the market data of MT5 only: it must never net nor close
// the positions of a live agent trading the account with the same magic number.
func TestMT5Options(t *testing.T) {
	cfg := Config{Exchange: "mt5", MT5: MT5{Bridge: "http://127.0.0.1:18899", Token: "s3cret", Magic: 1001,
		Comment: "nb:matrend", Poll: 2 * time.Second}}
	apply := func(options []exchange.MT5Option) *exchange.MT5 {
		m := &exchange.MT5{}
		for _, option := range options {
			option(m)
		}
		return m
	}

	paper := apply(mt5Options(cfg, []string{"XAUUSDm"}, false))
	require.True(t, paper.DataOnly(), "the paper mode reads the market data only")
	require.Equal(t, int64(1001), paper.Magic())
	require.Equal(t, "nb:matrend", paper.Comment())

	live := apply(mt5Options(cfg, []string{"XAUUSDm"}, true))
	require.False(t, live.DataOnly(), "the live mode trades")
	require.Equal(t, int64(1001), live.Magic())
}

// The names of -exchange: mt5 and exness, nothing else.
func TestCheck(t *testing.T) {
	require.NoError(t, Check("mt5"))
	require.NoError(t, Check("exness"))
	require.ErrorContains(t, Check("kraken"), `invalid exchange "kraken": mt5, exness`)
}

// An Exness venue of the paper mode reads data only; a read-only account
// refuses the live mode before connecting; a bad key is refused without
// showing it.
func TestConnectExness(t *testing.T) {
	s := exnesstest.New()
	defer s.Close()
	s.Quote("XAUUSD", 2000, 2000.2)
	cfg := Config{Exchange: "exness", Exness: Exness{Gateway: s.URL(), AccountID: exnesstest.AccountID,
		APIKey: exnesstest.APIKey, PrivateKey: exnesstest.PrivateKey}}

	// the simulator is on loopback HTTP: the client of a real venue refuses it
	_, err := Connect(context.Background(), cfg, []string{"XAUUSD"}, false)
	require.ErrorContains(t, err, "only HTTPS")

	cfg.Exness.ReadOnly = true
	_, err = Connect(context.Background(), cfg, []string{"XAUUSD"}, true)
	require.ErrorContains(t, err, "read-only")

	cfg.Exness.ReadOnly, cfg.Exness.PrivateKey = false, "not-a-key"
	_, err = Connect(context.Background(), cfg, []string{"XAUUSD"}, false)
	require.ErrorContains(t, err, "invalid private key")
	require.NotContains(t, err.Error(), "not-a-key")
}
