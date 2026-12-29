package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/shopspring/decimal"
	log "github.com/sirupsen/logrus"

	"github.com/raykavin/xtrader/exchange/exness"
	"github.com/raykavin/xtrader/store"
	"github.com/raykavin/xtrader/ui"
)

// The accounts of the Exness Trader API on the dashboard (Configurações ›
// Contas de negociação), under the permissions of the accounts of MT5, the
// area of the trading accounts: listed, created, changed, deleted, tested
// with reads only. No terminal, no session: an agent linked to one connects
// to the API itself (see agentapi.ExnessAccount).

func (s *settings) exnessRoutes(r chi.Router) {
	view, manage := need(ui.PermMT5AccountsView), need(ui.PermMT5AccountsManage)
	r.With(need(ui.PermMT5AccountsView, ui.PermAgentsManage)).Get("/settings/exness-accounts", s.handleExnessAccounts)
	r.With(manage).Post("/settings/exness-accounts", s.handleCreateExnessAccount)
	r.With(manage).Patch("/settings/exness-accounts/{id}", s.handleUpdateExnessAccount)
	r.With(manage).Delete("/settings/exness-accounts/{id}", s.handleDeleteExnessAccount)
	r.With(manage).Post("/settings/exness-accounts/{id}/test", s.handleTestExnessAccount)
	r.With(view).Get("/settings/exness-accounts/{id}/events", s.handleExnessAccountEvents)
}

// exnessInfoOf returns an account of Exness for the dashboard, never its key.
func exnessInfoOf(account store.ExnessAccount, agents []string) ui.ExnessAccountInfo {
	info := ui.ExnessAccountInfo{ID: account.ID, Name: account.Name, AccountNumber: account.AccountNumber,
		Gateway: account.Gateway, APIKey: account.APIKey, AllowReal: account.AllowReal, ReadOnly: account.ReadOnly,
		Kind: account.Kind, Currency: account.Currency, CheckError: account.CheckError,
		PrivateKeySet: len(account.PrivateKey) > 0, Agents: agents, UpdatedBy: account.UpdatedBy,
		UpdatedAt: account.UpdatedAt.Unix()}
	if info.Agents == nil {
		info.Agents = []string{}
	}
	if account.CheckedAt != nil {
		info.CheckedAt = account.CheckedAt.Unix()
	}
	return info
}

func (s *settings) handleExnessAccounts(w http.ResponseWriter, r *http.Request) {
	q, ok := listQuery(w, r)
	if !ok {
		return
	}
	accounts, err := s.store.FindExnessAccounts(r.Context(), q)
	if err != nil {
		s.fail(w, err)
		return
	}
	agents, err := s.store.ExnessAccountAgents(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	response := ui.ExnessAccountsResponse{PageInfo: pageInfo(accounts),
		Accounts: make([]ui.ExnessAccountInfo, 0, len(accounts.Rows))}
	for _, account := range accounts.Rows {
		response.Accounts = append(response.Accounts, exnessInfoOf(account, agents[account.ID]))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, response)
}

func exnessInputOf(request ui.ExnessAccountRequest) store.ExnessAccountInput {
	return store.ExnessAccountInput{Name: request.Name, AccountNumber: request.AccountNumber, Gateway: request.Gateway,
		APIKey: request.APIKey, PrivateKey: request.PrivateKey, AllowReal: request.AllowReal, ReadOnly: request.ReadOnly}
}

func (s *settings) handleCreateExnessAccount(w http.ResponseWriter, r *http.Request) {
	var request ui.ExnessAccountRequest
	if !decode(w, r, &request) {
		return
	}
	if request.Name == nil || request.AccountNumber == nil || request.Gateway == nil || request.APIKey == nil ||
		request.PrivateKey == nil || strings.TrimSpace(*request.PrivateKey) == "" {
		writeJSONError(w, http.StatusBadRequest, "Informe o apelido, o número da conta, o Gateway, o identificador "+
			"da API Key e a chave privada.")
		return
	}
	account, err := s.store.CreateExnessAccount(r.Context(), exnessInputOf(request), changeOf(r, request.Reason))
	if err != nil {
		s.fail(w, err)
		return
	}
	log.Infof("ui: the account of Exness %s (%s) created by %s, its private key set", account.Name,
		account.AccountNumber, userOf(r.Context()))
	writeCreated(w, exnessInfoOf(account, nil))
}

// exnessAccount returns the account of the path, answering when it can't.
func (s *settings) exnessAccount(w http.ResponseWriter, r *http.Request) (store.ExnessAccount, bool) {
	id, ok := idParam(w, r, "id")
	if !ok {
		return store.ExnessAccount{}, false
	}
	account, err := s.store.ExnessAccount(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return store.ExnessAccount{}, false
	}
	return account, true
}

// exnessRunning returns the agents of the account of Exness running.
func (s *settings) exnessRunning(ctx context.Context, account store.ExnessAccount) ([]string, error) {
	agents, err := s.store.Agents(ctx)
	if err != nil {
		return nil, err
	}
	var running []string
	for _, a := range agents {
		if linked := a.ExnessAccountOf(); linked != nil && linked.ID == account.ID && s.mt5.isRunning(a.Name) {
			running = append(running, a.Name)
		}
	}
	return running, nil
}

func (s *settings) handleUpdateExnessAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := s.exnessAccount(w, r)
	if !ok {
		return
	}
	var request ui.ExnessAccountRequest
	if !decode(w, r, &request) {
		return
	}
	moves := (request.Gateway != nil && strings.TrimRight(strings.TrimSpace(*request.Gateway), "/") != account.Gateway) ||
		(request.APIKey != nil && strings.TrimSpace(*request.APIKey) != account.APIKey) ||
		(request.PrivateKey != nil && strings.TrimSpace(*request.PrivateKey) != "") ||
		(request.ReadOnly != nil && *request.ReadOnly != account.ReadOnly) ||
		(request.AllowReal != nil && *request.AllowReal != account.AllowReal)
	if moves { // its agents restart on it: refused while one runs
		running, err := s.exnessRunning(r.Context(), account)
		if err != nil {
			s.fail(w, err)
			return
		}
		if len(running) > 0 {
			writeJSONError(w, http.StatusConflict, fmt.Sprintf("Pare os agentes %s antes de mudar o acesso, a "+
				"chave ou as permissões da conta.", strings.Join(running, ", ")))
			return
		}
	}
	_, next, err := s.store.UpdateExnessAccount(r.Context(), account.ID, exnessInputOf(request),
		changeOf(r, request.Reason))
	if err != nil {
		s.fail(w, err)
		return
	}
	log.Infof("ui: the account of Exness %s (%s) changed by %s, its private key %s", next.Name, next.AccountNumber,
		userOf(r.Context()), map[bool]string{true: "replaced", false: "kept"}[request.PrivateKey != nil &&
			strings.TrimSpace(*request.PrivateKey) != ""])
	s.manager.Trigger()
	agents, err := s.store.ExnessAccountAgents(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, exnessInfoOf(next, agents[next.ID]))
}

func (s *settings) handleDeleteExnessAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := s.exnessAccount(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteExnessAccount(r.Context(), account.ID, changeOf(r, "")); err != nil {
		s.fail(w, err)
		return
	}
	log.Infof("ui: the account of Exness %s (%s) deleted by %s", account.Name, account.AccountNumber,
		userOf(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}

// exnessTestNote tells what a test proves, and what not.
const exnessTestNote = "O teste só faz leituras: confirma o acesso e a identidade da conta, não a permissão de " +
	"negociar (o escopo Trading Full Access só se comprova numa ordem)."

// testExness tests an account with reads only: its key, the discovery of its
// Access Point, the account read there (the same number), its environment
// against its authorization; the first step failing tells why, with what to
// check (eg: the scope of the key for a 1002). Never an order.
func testExness(ctx context.Context, account store.ExnessAccount, key string, now time.Time) ui.ExnessAccountTest {
	result := ui.ExnessAccountTest{Note: exnessTestNote, At: now.Unix()}
	fail := func(step string, err error) ui.ExnessAccountTest {
		result.Steps = append(result.Steps, ui.ExnessTestStep{Step: step, Detail: err.Error()})
		result.Failed, result.Error, result.Guidance = step, err.Error(), exness.Guidance(err)
		return result
	}
	signer, err := exness.NewSigner(account.APIKey, key)
	if err != nil {
		return fail(ui.ExnessStepKey, err)
	}
	result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepKey, OK: true,
		Detail: "chave Ed25519 válida, a parte pública corresponde à semente"})
	client, err := newExnessClient(account, signer)
	if err != nil {
		return fail(ui.ExnessStepDiscovery, err)
	}
	point, err := client.Discover(ctx)
	if err != nil {
		if apiErr, ok := exness.AsAPIError(err); ok && apiErr.PermissionDenied() {
			result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepDiscovery, Detail: err.Error()})
			result.Failed, result.Error = ui.ExnessStepDiscovery, err.Error()
			result.Guidance = exness.Guidance(err)
			return result
		}
		return fail(ui.ExnessStepDiscovery, err)
	}
	result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepDiscovery, OK: true,
		Detail: "Access Point " + point.Host})
	details, err := client.Account(ctx)
	if err != nil {
		return fail(ui.ExnessStepAccount, err)
	}
	result.Name = details.AccountName
	if details.Settings != nil {
		result.Currency = details.Settings.Currency
	}
	result.Kind = store.ExnessKindDemo
	if !details.IsDemo {
		result.Kind = store.ExnessKindReal
	}
	result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepAccount, OK: true,
		Detail: fmt.Sprintf("conta %s (%s, %s)", details.AccountID, result.Kind, result.Currency)})
	switch {
	case details.Settings == nil || details.Settings.Currency == "":
		return fail(ui.ExnessStepEnviron, errors.New("a API não informou as configurações da conta (moeda, status): "+
			"ambiente desconhecido, nenhuma ordem real é enviada"))
	case !details.IsDemo && !account.AllowReal:
		result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepEnviron, Detail: "conta REAL sem " +
			"\"Permitir conta real\" marcado: os agentes só leem dados dela"})
		result.Failed = ui.ExnessStepEnviron
		result.Error = "conta real sem autorização"
		return result
	}
	environment := "demo"
	if !details.IsDemo {
		environment = "real, autorizada na conta (o agente também precisa de \"Permitir conta real\")"
	}
	result.Steps = append(result.Steps, ui.ExnessTestStep{Step: ui.ExnessStepEnviron, OK: true, Detail: environment})
	result.OK = true
	return result
}

func (s *settings) handleTestExnessAccount(w http.ResponseWriter, r *http.Request) {
	account, ok := s.exnessAccount(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	key, err := s.store.ExnessPrivateKey(account)
	if err != nil {
		s.fail(w, err)
		return
	}
	result := testExness(ctx, account, key, time.Now())
	failure := result.Error
	if result.OK {
		failure = ""
	}
	if err := s.store.SetExnessAccountCheck(r.Context(), account.ID, result.Kind, result.Currency, failure,
		changeOf(r, "")); err != nil {
		log.Warnf("exness accounts: %v", err)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, result)
}

func (s *settings) handleExnessAccountEvents(w http.ResponseWriter, r *http.Request) {
	account, ok := s.exnessAccount(w, r)
	if !ok {
		return
	}
	events, err := s.store.ExnessAccountEvents(r.Context(), account.ID, 50)
	if err != nil {
		s.fail(w, err)
		return
	}
	agents, err := s.store.Agents(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	names := make(map[int64]string, len(agents))
	for _, a := range agents {
		names[a.ID] = a.Name
	}
	response := ui.ExnessAccountEventsResponse{Events: make([]ui.MT5AccountEventInfo, 0, len(events))}
	for _, e := range events {
		info := ui.MT5AccountEventInfo{At: e.At.Unix(), Kind: e.Kind, By: e.RequestedBy, Reason: e.Reason}
		if e.AgentID != nil {
			info.Agent = names[*e.AgentID]
		}
		if len(e.Previous) > 0 {
			info.Previous = json.RawMessage(e.Previous)
		}
		if len(e.Next) > 0 {
			info.Next = json.RawMessage(e.Next)
		}
		response.Events = append(response.Events, info)
	}
	writeJSON(w, response)
}

// openMarkers returns the pending orders and the requests of unknown outcome
// the agent a told it holds on an account of Exness, as markers (see
// exchange.Exness.reportMarker), open still.
func (s *settings) openMarkers(ctx context.Context, a store.Agent) ([]string, error) {
	positions, err := s.store.ExnessPositionsOf(ctx, a.ID, true)
	if err != nil {
		return nil, err
	}
	var open []string
	for _, p := range positions {
		if strings.HasPrefix(p.PositionID, "intent:") {
			open = append(open, "uma operação de resultado incerto em "+p.Pair)
		}
	}
	return open, nil
}

// switchable returns why the venue or the account of the agent a can't
// change now: it runs, holds positions or pending orders on its current venue
// (or they can't be read), or has a request of unknown outcome there; ""
// when it can. Never switched under it: the caller fenced it.
func (s *settings) switchable(ctx context.Context, a store.Agent) string {
	if s.mt5.isRunning(a.Name) {
		return runningRefusal(a)
	}
	return s.settled(ctx, a)
}

// settled returns why the agent a, stopped, can't leave its current venue:
// positions or pending orders there (or they can't be read), or a request of
// unknown outcome; "" when it can.
func (s *settings) settled(ctx context.Context, a store.Agent) string {
	if why := s.mt5.exposed(ctx, a); why != "" {
		return why
	}
	markers, err := s.openMarkers(ctx, a)
	if err != nil {
		return "As operações do agente não puderam ser conferidas: nada é trocado sem conferir."
	}
	if len(markers) > 0 {
		return fmt.Sprintf("O agente tem %s na conta atual: inicie-o para reconciliar antes de trocar a conta.",
			strings.Join(markers, ", "))
	}
	return ""
}

// fixedLots returns the fixed lot (the param lot) of each pair of params, in
// lots (units divided by the contract with mt5-size unit, see conditions):
// one for every pair, one per pair in their order, or one by pair
// (PAIR=LOT); none without a fixed lot or one that doesn't read, which the
// agent refuses itself at its start.
func fixedLots(params store.Params, pairs []string) map[string]decimal.Decimal {
	var items []string
	for _, item := range strings.Split(params["lot"], ";") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, item)
		}
	}
	lots := map[string]decimal.Decimal{}
	parse := func(pair, text string) {
		if value, err := decimal.NewFromString(strings.TrimSpace(text)); err == nil && value.IsPositive() {
			lots[pair] = value
		}
	}
	switch {
	case len(items) == 0:
	case strings.Contains(items[0], "="):
		for _, item := range items {
			pair, text, _ := strings.Cut(item, "=")
			parse(strings.TrimSpace(pair), text)
		}
	case len(items) == 1:
		for _, pair := range pairs {
			parse(pair, items[0])
		}
	case len(items) == len(pairs):
		for i, pair := range pairs {
			parse(pair, items[i])
		}
	}
	return lots
}

// checkExnessAgent checks what the agent of params trades on an account of
// Exness, read with the account's key: each instrument there and tradable,
// its contract and volumes told, and its fixed lot, if any, within the least
// and the most volume of the instrument and a multiple of its step.
func checkExnessAgent(ctx context.Context, st *store.Store, account store.ExnessAccount, params store.Params) error {
	checker, err := newExnessChecker(st, account)
	if err != nil {
		return err
	}
	return checker.check(ctx, params)
}

// exnessChecker checks the agents of one account of Exness, its client built
// once and the conditions of each instrument read once (see checkExnessAgent).
type exnessChecker struct {
	account    store.ExnessAccount
	client     *exness.Client
	conditions map[string]exness.Conditions
}

func newExnessChecker(st *store.Store, account store.ExnessAccount) (*exnessChecker, error) {
	key, err := st.ExnessPrivateKey(account)
	if err != nil {
		return nil, err
	}
	signer, err := exness.NewSigner(account.APIKey, key)
	if err != nil {
		return nil, err
	}
	client, err := newExnessClient(account, signer)
	if err != nil {
		return nil, err
	}
	return &exnessChecker{account: account, client: client, conditions: map[string]exness.Conditions{}}, nil
}

// conditionsOf returns the conditions of the instrument pair, read once.
func (c *exnessChecker) conditionsOf(ctx context.Context, pair string) (exness.Conditions, error) {
	if conditions, ok := c.conditions[pair]; ok {
		return conditions, nil
	}
	conditions, err := c.client.Conditions(ctx, pair)
	if err != nil {
		return exness.Conditions{}, err
	}
	c.conditions[pair] = conditions
	return conditions, nil
}

// check checks what the agent of params trades on the account, see
// checkExnessAgent.
func (c *exnessChecker) check(ctx context.Context, params store.Params) error {
	account := c.account
	pairs := agentPairs(params)
	lots := fixedLots(params, pairs)
	for _, pair := range pairs {
		conditions, err := c.conditionsOf(ctx, pair)
		if err != nil {
			return fmt.Errorf("o ativo %s não pôde ser conferido na conta %s: %w", pair, account.Name, err)
		}
		if conditions.TradeMode == exness.TradeDisabled {
			return fmt.Errorf("o ativo %s está com a negociação desativada na conta %s", pair, account.Name)
		}
		if conditions.ContractSize == nil || conditions.VolumeMin == nil || conditions.VolumeStep == nil {
			return fmt.Errorf("o ativo %s não informa o tamanho de contrato ou os volumes na conta %s", pair,
				account.Name)
		}
		lot, ok := lots[pair]
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(params["mt5-size"]), "unit") { // units of the asset
			contract, err := decimal.NewFromString(*conditions.ContractSize)
			if err != nil || !contract.IsPositive() {
				continue
			}
			lot = lot.Div(contract)
		}
		least, err1 := decimal.NewFromString(*conditions.VolumeMin)
		step, err2 := decimal.NewFromString(*conditions.VolumeStep)
		if err1 != nil || err2 != nil || !step.IsPositive() {
			continue
		}
		most := decimal.Zero
		if conditions.VolumeMax != nil {
			most, _ = decimal.NewFromString(*conditions.VolumeMax)
		}
		switch {
		case lot.LessThan(least):
			return fmt.Errorf("o lote %s de %s fica abaixo do mínimo %s da conta %s", lot, pair, least, account.Name)
		case most.IsPositive() && lot.GreaterThan(most):
			return fmt.Errorf("o lote %s de %s passa do máximo %s da conta %s", lot, pair, most, account.Name)
		case !lot.Mod(step).IsZero():
			return fmt.Errorf("o lote %s de %s não é múltiplo do passo %s da conta %s", lot, pair, step, account.Name)
		}
	}
	return nil
}

// linkExness links the agent a to the account of Exness of id (0 unlinks it,
// the agent back on its bridge of MT5), with the agent's half of the double
// authorization (realAllowed, kept when nil, never set by itself): fenced
// meanwhile, refused while it runs or holds anything (or anything of unknown
// outcome) on its current venue, or when its instruments aren't tradable on
// the account; nothing closed, moved, restarted or authorized by it. It
// reports whether it answered.
func (s *settings) linkExness(w http.ResponseWriter, r *http.Request, a store.Agent, id int64, realAllowed *bool) bool {
	ctx := r.Context()
	release := s.manager.Fence(a.Name) // no start under the switch
	defer release()
	current, real := int64(0), false
	if a.ExnessLink != nil {
		current, real = a.ExnessLink.AccountID, a.ExnessLink.RealAllowed
	}
	if realAllowed != nil {
		real = *realAllowed
	}
	if id == current && (a.ExnessLink == nil || real == a.ExnessLink.RealAllowed) {
		return false
	}
	if id != current { // the venue or the account changes
		if why := s.switchable(ctx, a); why != "" {
			writeJSONError(w, http.StatusConflict, why)
			return true
		}
	}
	var target *int64
	if id != 0 {
		account, err := s.store.ExnessAccount(ctx, id)
		if err != nil {
			s.fail(w, err)
			return true
		}
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = checkExnessAgent(checkCtx, s.store, account, a.AllParams())
		cancel()
		if err != nil {
			writeJSONError(w, http.StatusConflict, sentence(err.Error()))
			return true
		}
		target = &id
	} else {
		real = false
	}
	if err := s.store.SetAgentExnessAccount(ctx, a.ID, target, real, changeOf(r, "")); err != nil {
		s.fail(w, err)
		return true
	}
	log.Infof("ui: the agent %s linked to the Exness account %d (real allowed: %v) by %s", a.Name, id, real,
		userOf(ctx))
	return false
}
