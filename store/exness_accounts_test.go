package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/raykavin/xtrader/agentapi"
)

// The synthetic key of the documentation of Exness (RFC 8032, Test 1), in its
// two formats: never a credential.
const (
	testExnessHex = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60" +
		"d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	testExnessPEM = "-----BEGIN PRIVATE KEY-----\n" +
		"MC4CAQAwBQYDK2VwBCIEIJ1hsZ3v/VpguoRK9JLsLMREScVpezJpGXA7rAMcrn9g\n-----END PRIVATE KEY-----"
)

func exnessInput(name, number string) ExnessAccountInput {
	gateway, key := "https://gw.exness.example", "exnsk-synthetic-example"
	return ExnessAccountInput{Name: &name, AccountNumber: &number, Gateway: &gateway, APIKey: &key,
		PrivateKey: secret(testExnessHex)}
}

// The accounts of Exness: the private key encrypted, sealed for its place,
// never in the events; kept on a change leaving it empty; both formats of the
// key accepted, an invalid one (or a public half not matching its seed)
// refused without being shown; the number unique.
func TestExnessAccounts_Secrets(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	by := MT5Change{By: "admin", Reason: "a conta demo"}
	account, err := s.CreateExnessAccount(ctx, exnessInput("Demo Exness", "123456"), by)
	require.NoError(t, err)
	assert.NotContains(t, string(account.PrivateKey), testExnessHex[:20], "encrypted")
	key, err := s.ExnessPrivateKey(account)
	require.NoError(t, err)
	assert.Equal(t, testExnessHex, key)

	renamed := "Demo"
	_, next, err := s.UpdateExnessAccount(ctx, account.ID, ExnessAccountInput{Name: &renamed,
		PrivateKey: secret("")}, by)
	require.NoError(t, err)
	key, err = s.ExnessPrivateKey(next)
	require.NoError(t, err)
	assert.Equal(t, testExnessHex, key, "an empty key keeps the one kept")
	_, next, err = s.UpdateExnessAccount(ctx, account.ID, ExnessAccountInput{PrivateKey: secret(testExnessPEM)}, by)
	require.NoError(t, err)
	key, err = s.ExnessPrivateKey(next)
	require.NoError(t, err)
	assert.Equal(t, testExnessPEM, key, "the PEM format accepted")

	events, err := s.ExnessAccountEvents(ctx, account.ID, 10)
	require.NoError(t, err)
	require.Len(t, events, 3)
	for _, e := range events {
		assert.NotContains(t, string(e.Previous)+string(e.Next), testExnessHex[:20], "never a secret in the record")
		assert.NotContains(t, string(e.Previous)+string(e.Next), "MC4CAQAw")
	}

	mismatch := testExnessHex[:64] + "00000000000000000000000000000000000000000000000000000000000000000"
	mismatch = mismatch[:128]
	for name, in := range map[string]ExnessAccountInput{
		"a public half not of its seed": {PrivateKey: secret(mismatch)},
		"not a key":                     {PrivateKey: secret("not-a-key")},
		"a Gateway not HTTPS":           {Gateway: ptrString("http://gw.exness.example")},
		"a Gateway with a path":         {Gateway: ptrString("https://gw.exness.example/v1")},
		"an API key without exnsk-":     {APIKey: ptrString("synthetic")},
		"a number with zeros":           {AccountNumber: ptrString("0123")},
	} {
		_, _, err := s.UpdateExnessAccount(ctx, account.ID, in, by)
		require.ErrorIs(t, err, ErrInvalid, name)
		assert.NotContains(t, err.Error(), testExnessHex[:20], name)
	}
	_, err = s.CreateExnessAccount(ctx, exnessInput("Other", "123456"), by)
	assert.Error(t, err, "the number unique")
	noKey := exnessInput("No key", "654321")
	noKey.PrivateKey = nil
	_, err = s.CreateExnessAccount(ctx, noKey, by)
	assert.ErrorIs(t, err, ErrInvalid, "the key required to create")
}

func ptrString(v string) *string { return &v }

// An agent linked to an account of Exness trades Exness: its venue derived
// from the account, its private key in its secrets (not the bridge's token),
// its link to MT5 removed (its agent_accounts kept); linked to MT5 again, its
// link to Exness removed. The number of an account with agents doesn't change
// (the history of its positions stays with it), nor is it deleted.
func TestExnessAccounts_Link(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	by := MT5Change{By: "admin"}
	exness, err := s.CreateExnessAccount(ctx, exnessInput("Demo Exness", "123456"), by)
	require.NoError(t, err)
	login, name, server, bridge := int64(10203040), "Demo MT5", "Exness-MT5Trial", "http://mt5:18812"
	mt5, err := s.CreateMT5Account(ctx, MT5AccountInput{Name: &name, Login: &login, Server: &server,
		BridgeURL: &bridge, BridgeToken: secret("tok-mt5")}, true, MT5KindDemo, by)
	require.NoError(t, err)
	trend, err := s.CreateAgent(ctx, Agent{Name: "trend", Kind: "trend", Mode: "live", APIAddress: "localhost:5570",
		Launched: true, Params: Params{"strategy": "emapullback", "pair": "XAUUSD"},
		Account: &Account{BridgeURL: bridge}}, AgentSecrets{})
	require.NoError(t, err)
	require.NoError(t, s.SetAgentMT5Account(ctx, trend.ID, &mt5.ID, by))

	require.NoError(t, s.SetAgentExnessAccount(ctx, trend.ID, &exness.ID, true, by))
	trend, err = s.Agent(ctx, trend.ID)
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeExness, trend.Venue())
	assert.Nil(t, trend.MT5AccountOf(), "no longer on MT5")
	require.NotNil(t, trend.Account, "its agent_accounts kept")
	secrets, err := s.SecretsOf(trend)
	require.NoError(t, err)
	assert.Equal(t, testExnessHex, secrets.ExnessPrivateKey)
	assert.Empty(t, secrets.BridgeToken)
	book, ok := trend.ExnessBook()
	require.True(t, ok)
	assert.Equal(t, agentapi.ExnessBook{AccountID: "123456", Pairs: []string{"XAUUSD"}}, book)

	other := "654321"
	_, _, err = s.UpdateExnessAccount(ctx, exness.ID, ExnessAccountInput{AccountNumber: &other}, by)
	assert.ErrorIs(t, err, ErrConflict, "the number of an account with agents")
	assert.ErrorIs(t, s.DeleteExnessAccount(ctx, exness.ID, by), ErrConflict, "with an agent")

	require.NoError(t, s.SetAgentMT5Account(ctx, trend.ID, &mt5.ID, by))
	trend, err = s.Agent(ctx, trend.ID)
	require.NoError(t, err)
	assert.Equal(t, agentapi.ExchangeMT5, trend.Venue())
	require.NotNil(t, trend.MT5AccountOf())
	secrets, err = s.SecretsOf(trend)
	require.NoError(t, err)
	assert.Equal(t, "tok-mt5", secrets.BridgeToken)
	assert.Empty(t, secrets.ExnessPrivateKey)
	agents, err := s.ExnessAccountAgents(ctx)
	require.NoError(t, err)
	assert.Empty(t, agents[exness.ID])
	require.NoError(t, s.DeleteExnessAccount(ctx, exness.ID, by))
}

// Two agents live on the same asset of the same account of Exness are
// refused: nothing tells their positions apart. Another asset, or another
// account, is fine; an MT5 agent of the same strategy never conflicts with an
// Exness one.
func TestExnessAccounts_BookConflict(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	by := MT5Change{By: "admin"}
	exness, err := s.CreateExnessAccount(ctx, exnessInput("Demo Exness", "123456"), by)
	require.NoError(t, err)
	create := func(name, pair, api string) Agent {
		agent, err := s.CreateAgent(ctx, Agent{Name: name, Kind: "trend", Mode: "live", APIAddress: api,
			Params: Params{"strategy": "emapullback", "pair": pair}, Account: &Account{BridgeURL: "http://mt5:18812"}},
			AgentSecrets{})
		require.NoError(t, err)
		return agent
	}
	a := create("a", "XAUUSD", "localhost:5570")
	b := create("b", "XAUUSD", "localhost:5571")
	c := create("c", "EURUSD", "localhost:5572")
	mt5 := create("mt5", "XAUUSD", "localhost:5573")
	for _, agent := range []Agent{a, b, c} {
		require.NoError(t, s.SetAgentExnessAccount(ctx, agent.ID, &exness.ID, false, by))
	}
	enable := func(agent Agent) error {
		_, err := s.UpdateAgent(ctx, agent.ID, AgentUpdate{Enabled: ptrBool(true)})
		return err
	}
	require.NoError(t, enable(a))
	require.NoError(t, enable(mt5), "MT5 never conflicts with Exness")
	assert.ErrorIs(t, enable(b), ErrConflict, "the same asset of the same account")
	require.NoError(t, enable(c), "another asset")
}

// The positions an agent owns: written only for an account it's linked to,
// never over another agent's; read open and closed.
func TestExnessAccounts_Positions(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	by := MT5Change{By: "admin"}
	exness, err := s.CreateExnessAccount(ctx, exnessInput("Demo Exness", "123456"), by)
	require.NoError(t, err)
	agent := func(name, api string) Agent {
		a, err := s.CreateAgent(ctx, Agent{Name: name, Kind: "trend", Mode: "live", APIAddress: api,
			Params: Params{"strategy": "emapullback"}, Account: &Account{BridgeURL: "http://mt5:18812"}}, AgentSecrets{})
		require.NoError(t, err)
		return a
	}
	owner, other := agent("owner", "localhost:5570"), agent("other", "localhost:5571")
	require.NoError(t, s.SetAgentExnessAccount(ctx, owner.ID, &exness.ID, false, by))
	opened := time.Now().UTC().Truncate(time.Second)
	p := agentapi.VenuePosition{Exchange: "exness", AccountID: "123456", PositionID: "18446744073709551615",
		Pair: "XAUUSD", Side: "buy", Key: "xt-1-open-ab", Opened: opened}
	require.NoError(t, s.SaveExnessPosition(ctx, owner.ID, p))
	assert.ErrorIs(t, s.SaveExnessPosition(ctx, other.ID, p), ErrInvalid, "another agent's")
	foreign := p
	foreign.AccountID = "999"
	assert.ErrorIs(t, s.SaveExnessPosition(ctx, owner.ID, foreign), ErrInvalid, "an account not linked")

	open, err := s.ExnessPositionsOf(ctx, owner.ID, true)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, "18446744073709551615", open[0].PositionID, "a UInt64 kept whole")
	closed := opened.Add(time.Hour)
	p.Closed = &closed
	require.NoError(t, s.SaveExnessPosition(ctx, owner.ID, p))
	open, err = s.ExnessPositionsOf(ctx, owner.ID, true)
	require.NoError(t, err)
	assert.Empty(t, open)
	owners, err := s.ExnessPositionOwners(ctx, "123456")
	require.NoError(t, err)
	assert.Equal(t, owner.ID, owners[p.PositionID])
}
