// Package venue builds the exchange of an agent in the paper and live modes,
// the one place for every agent binary (the families of agents/internal/runner
// and the LLM agent): MetaTrader 5 through tools/mt5bridge, or the Exness
// Trader API directly. The venue is the account's: the agent never falls back
// to another one, whatever fails.
package venue

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/exchange"
	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/service"
	"github.com/raykavin/xtrader/tools/log"
)

// Exchanges are the names of -exchange.
var Exchanges = []string{agentapi.ExchangeMT5, agentapi.ExchangeExness}

// ExnessPrivateKeyEnv is the environment variable of the private key of an
// agent run on its own (launched by the controller: the key of its settings).
// The key is never a flag: a command line is seen by every process.
const ExnessPrivateKeyEnv = "EXNESS_PRIVATE_KEY"

// MT5 is the venue of MetaTrader 5.
type MT5 struct {
	Bridge  string        // address of tools/mt5bridge
	Token   string        // X-Bridge-Token of the bridge, if any
	Magic   int64         // magic number of the bot's orders and positions
	Comment string        // comment of the bot's orders
	Live    bool          // a real account is allowed
	Poll    time.Duration // the polls of the account and the candles, the default when 0
}

// Exness is the venue of the Exness Trader API.
type Exness struct {
	Gateway    string // the Gateway of the discovery
	AccountID  string // the trading account
	APIKey     string // the identifier of the API key, exnsk-...
	PrivateKey string // its Ed25519 private key, a secret
	Real       bool   // the double authorization of a real account
	ReadOnly   bool   // the account trades nothing: data only
	Journal    string // the file of the intents and the positions owned, to trade
	Agent      string // the name of the agent in its idempotency keys
	// Ownership receives the records of the positions the agent owns, eg:
	// the outbox to the controller.
	Ownership func(exchange.ExnessOwnership)
}

// Config is the venue of an agent.
type Config struct {
	Exchange string  // mt5 or exness
	Leverage float64 // of the positions, 1 for none
	MT5      MT5
	Exness   Exness
}

// Check checks the name of an exchange.
func Check(name string) error {
	if !slices.Contains(Exchanges, name) {
		return fmt.Errorf("invalid exchange %q: %s", name, strings.Join(Exchanges, ", "))
	}
	return nil
}

// ExnessPrivateKey returns the private key of an agent run on its own: the
// one of EXNESS_PRIVATE_KEY.
func ExnessPrivateKey() string { return strings.TrimSpace(os.Getenv(ExnessPrivateKeyEnv)) }

// Connect connects the venue of cfg for pairs, authenticated to trade when
// trading: the paper mode only reads the market data, every trading call
// refused, no request mutating anything ever sent.
func Connect(ctx context.Context, cfg Config, pairs []string, trading bool) (service.Exchange, error) {
	switch cfg.Exchange {
	case agentapi.ExchangeMT5, "":
		return connectMT5(ctx, cfg, pairs, trading)
	case agentapi.ExchangeExness:
		return connectExness(ctx, cfg, pairs, trading)
	}
	return nil, Check(cfg.Exchange)
}

// connectMT5 connects to MT5: without trading (paper) the adapter reads the
// market data only (exchange.WithMT5DataOnly), never netting nor closing the
// positions of a live agent trading the account with the same magic number.
func connectMT5(ctx context.Context, cfg Config, pairs []string, trading bool) (service.Exchange, error) {
	mt5, err := exchange.NewMT5(ctx, mt5Options(cfg, pairs, trading)...)
	if err != nil {
		return nil, err
	}
	// a position worth more than its margin allows would be rejected
	for _, pair := range pairs {
		if account := mt5.Leverage(pair); cfg.Leverage > account {
			return nil, fmt.Errorf("mt5: the account trades %s at 1:%g at most, not 1:%g", pair, account, cfg.Leverage)
		}
	}
	if trading {
		log.Infof("[SETUP] MT5: magic %d, comment %q", mt5.Magic(), mt5.Comment())
	}
	return mt5, nil
}

// mt5Options returns the options of the MT5 adapter of cfg: without trading,
// the market data only.
func mt5Options(cfg Config, pairs []string, trading bool) []exchange.MT5Option {
	v := cfg.MT5
	options := []exchange.MT5Option{
		exchange.WithMT5BaseURL(v.Bridge),
		exchange.WithMT5Symbols(pairs...),
		exchange.WithMT5Magic(v.Magic),
		exchange.WithMT5Comment(v.Comment),
	}
	if v.Token != "" {
		options = append(options, exchange.WithMT5Token(v.Token))
	}
	if v.Live {
		options = append(options, exchange.WithMT5Real())
	}
	if v.Poll > 0 {
		options = append(options, exchange.WithMT5PollInterval(v.Poll))
	}
	if !trading {
		options = append(options, exchange.WithMT5DataOnly())
	}
	if cfg.Leverage > 1 {
		options = append(options, exchange.WithMT5Leverage())
	}
	return options
}

// connectExness connects to the account of the Exness Trader API: a
// read-only account, or the paper mode, reads data only; live, the journal
// of its intents is required and a real account needs the double
// authorization.
func connectExness(ctx context.Context, cfg Config, pairs []string, trading bool) (service.Exchange, error) {
	v := cfg.Exness
	if trading && v.ReadOnly {
		return nil, fmt.Errorf("exness: the account %s is read-only: the live mode would send orders, run the "+
			"agent in paper or turn \"Somente leitura\" off on the account", v.AccountID)
	}
	signer, err := exness.NewSigner(v.APIKey, v.PrivateKey)
	if err != nil {
		return nil, err // never the key: the errors of the signer don't show it
	}
	client, err := exness.New(exness.Options{Gateway: v.Gateway, AccountID: v.AccountID, Signer: signer,
		UserAgent: "xtrader-agent", ReadRetries: 2})
	if err != nil {
		return nil, err
	}
	options := []exchange.ExnessOption{exchange.WithExnessClient(client), exchange.WithExnessSymbols(pairs...),
		exchange.WithExnessAgent(v.Agent)}
	if !trading {
		options = append(options, exchange.WithExnessDataOnly())
	} else {
		options = append(options, exchange.WithExnessJournal(v.Journal), exchange.WithExnessOwnership(v.Ownership))
		if v.Real {
			options = append(options, exchange.WithExnessReal())
		}
	}
	venue, err := exchange.NewExness(ctx, options...)
	if err != nil {
		if guidance := exness.Guidance(err); guidance != "" {
			return nil, fmt.Errorf("%w (%s)", err, guidance)
		}
		return nil, err
	}
	if account := venue.Leverage(""); cfg.Leverage > 1 && account > 0 && cfg.Leverage > account {
		venue.Close()
		return nil, fmt.Errorf("exness: the account trades at 1:%g at most, not 1:%g", account, cfg.Leverage)
	}
	mode := "data only"
	if trading {
		mode = "trading"
	}
	environment := "real"
	if venue.Demo() {
		environment = "demo"
	}
	log.Infof("[SETUP] Exness: account %s (%s, %s), %s", v.AccountID, environment, venue.AccountCurrency(), mode)
	return venue, nil
}

// contractSizer is implemented by the venues telling the units of a lot.
type contractSizer interface {
	ContractSize(pair string) float64
}

// ContractSize returns the units of the asset in a lot of pair at exch, false
// when the venue doesn't tell it.
func ContractSize(exch service.Exchange, pair string) (float64, bool) {
	sizer, ok := exch.(contractSizer)
	if !ok {
		return 0, false
	}
	size := sizer.ContractSize(pair)
	return size, size > 0
}

// Positions is a venue that reports the net position of the bot on a pair and
// its account, as the broker tells them, in the account currency.
type Positions interface {
	service.AccountReporter
	OpenPosition(pair string) (exchange.MT5OpenPosition, bool)
}

// PositionsOf returns the reporter of the positions of exch, false when it
// reports none.
func PositionsOf(exch service.Exchange) (Positions, bool) {
	positions, ok := exch.(Positions)
	return positions, ok
}

var (
	_ Positions = (*exchange.MT5)(nil)
	_ Positions = (*exchange.Exness)(nil)
)
