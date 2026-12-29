package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/store"
	"github.com/raykavin/xtrader/ui"
)

// venueStopWait is how long a bulk switch of the bridge waits for the agents
// it disabled to stop: their stop time and some.
const venueStopWait = 90 * time.Second

// errVenuePreview rolls back the switch of an agent checked by a preview.
var errVenuePreview = errors.New("preview")

// venueTarget is the account a bulk switch of the bridge moves the agents to.
type venueTarget struct {
	exchange string
	id       int64
	name     string
	exness   *store.ExnessAccount
}

// handleAgentsVenue is the bulk switch of the bridge (Ponte) and the account
// of agents, see ui.AgentsVenueRequest: each agent asked switched as its own
// form switches it (see linkExness and linkAgent), fenced meanwhile, refused
// while it runs, holds positions, pending orders or requests of unknown
// outcome on its current venue (read, never taken as flat), when its assets or
// its fixed lot don't fit an account of Exness, or when it would trade the
// same asset of an account of Exness as another agent live; the others
// switched all the same, each one told. StopEnabled disables the agents
// enabled first and waits for them to stop, EnableAfter enables them again at
// the end; nothing is closed, moved or authorized by the switch, and a
// preview changes nothing. It goes on to the end once begun, whatever the
// request.
func (s *settings) handleAgentsVenue(w http.ResponseWriter, r *http.Request) {
	var request ui.AgentsVenueRequest
	if !decode(w, r, &request) {
		return
	}
	ctx := context.WithoutCancel(r.Context())
	names, problem := venueAgentsOf(request)
	if problem != "" {
		writeJSONError(w, http.StatusBadRequest, problem)
		return
	}
	target := venueTarget{exchange: request.Exchange, id: request.AccountID}
	switch request.Exchange {
	case ui.ExchangeExness:
		account, err := s.store.ExnessAccount(ctx, request.AccountID)
		if err != nil {
			s.fail(w, err)
			return
		}
		target.name, target.exness = account.Name, &account
	default:
		account, err := s.store.MT5Account(ctx, request.AccountID)
		if err != nil {
			s.fail(w, err)
			return
		}
		target.name = account.Name
	}
	byName, err := s.agentsByName(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	change := changeOf(r, request.Reason)
	results := make([]ui.AgentsVenueResult, len(names))
	for i, name := range names {
		results[i] = ui.AgentsVenueResult{Agent: name}
		if a, ok := byName[name]; ok {
			results[i].From = venueSummaryOf(a)
		}
	}

	// no start under the switch: every agent asked fenced to the end
	if !request.Preview {
		for _, name := range names {
			if _, ok := byName[name]; ok {
				release := s.manager.Fence(name)
				defer release()
			}
		}
	}
	stopped := map[string]bool{}
	if request.StopEnabled && !request.Preview {
		stopped = s.disableForVenue(ctx, names, byName, results)
		if byName, err = s.agentsByName(ctx); err != nil {
			s.fail(w, err)
			return
		}
	}

	var checker *exnessChecker
	var checkerErr error
	var planned []plannedBook // a preview: the books of the agents of the batch that would trade
	moved := 0
	for i, name := range names {
		result := &results[i]
		result.Stopped = stopped[name]
		a, ok := byName[name]
		if !ok {
			result.Status, result.Detail = ui.VenueRefused, "O agente não existe."
			continue
		}
		if result.Status == ui.VenueRefused { // not disabled
			continue
		}
		sameAccount := onAccount(a, target)
		if sameAccount && (request.Exchange != ui.ExchangeExness || a.ExnessLink.RealAllowed == request.RealAllowed) &&
			(request.Mode == "" || a.Mode == request.Mode) {
			result.Status = ui.VenueUnchanged
			continue
		}
		stopFirst := request.Preview && request.StopEnabled && a.Enabled
		if !sameAccount { // the venue or the account changes: stopped and flat on the current one
			if s.mt5.isRunning(name) && !stopFirst {
				result.Status, result.Detail = ui.VenueRefused, runningRefusal(a)
				continue
			}
			if why := s.settled(ctx, a); why != "" {
				result.Status, result.Detail = ui.VenueRefused, why
				continue
			}
		}
		if target.exness != nil {
			if checker == nil && checkerErr == nil {
				checker, checkerErr = newExnessChecker(s.store, *target.exness)
			}
			if checkerErr != nil {
				result.Status, result.Detail = ui.VenueRefused, sentence(checkerErr.Error())
				continue
			}
			checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := checker.check(checkCtx, a.AllParams())
			cancel()
			if err != nil {
				result.Status, result.Detail = ui.VenueRefused, sentence(err.Error())
				continue
			}
		}
		err := s.store.Transaction(ctx, func(ctx context.Context) error {
			if stopFirst { // as it would be: disabled first
				if _, err := s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Enabled: ptr(false)}); err != nil {
					return err
				}
			}
			if request.Mode != "" && a.Mode != request.Mode {
				if _, err := s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Mode: &request.Mode}); err != nil {
					return err
				}
			}
			if err := s.linkTo(ctx, a, target, request.RealAllowed, change); err != nil {
				return err
			}
			if stopFirst && request.EnableAfter {
				if _, err := s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Enabled: ptr(true)}); err != nil {
					return err
				}
			}
			if request.Preview {
				return errVenuePreview
			}
			return nil
		})
		switch {
		case errors.Is(err, errVenuePreview):
			if why := conflictInBatch(&planned, a, target, request); why != "" {
				result.Status, result.Detail = ui.VenueRefused, why
				continue
			}
			result.Status = ui.VenueWouldMove
		case err != nil:
			result.Status, result.Detail = ui.VenueRefused, userMessage(err)
		default:
			result.Status = ui.VenueMoved
			moved++
		}
	}

	if request.EnableAfter && !request.Preview {
		for i := range results {
			result := &results[i]
			if !stopped[result.Agent] {
				continue
			}
			a := byName[result.Agent]
			if _, err := s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Enabled: ptr(true)}); err != nil {
				result.EnableDetail = userMessage(err)
				continue
			}
			result.Enabled = true
		}
	}
	if !request.Preview {
		log.Infof("ui: the bridge of %d of %d agents switched to the %s account %s by %s (mode: %q, stopped: %d, "+
			"enabled again: %t)", moved, len(names), request.Exchange, target.name, userOf(ctx), request.Mode,
			len(stopped), request.EnableAfter)
		if moved > 0 || len(stopped) > 0 {
			if err := s.manager.Reconcile(ctx); err != nil {
				log.Errorf("ui: %v", err)
			}
		}
	}
	writeJSON(w, ui.AgentsVenueResponse{Exchange: request.Exchange, Account: target.name, Preview: request.Preview,
		Moved: moved, Results: results})
}

// venueAgentsOf returns the agents of the request, trimmed and once each, or
// why the request is refused.
func venueAgentsOf(request ui.AgentsVenueRequest) ([]string, string) {
	switch {
	case request.Exchange != ui.ExchangeMT5 && request.Exchange != ui.ExchangeExness:
		return nil, "Escolha a ponte: mt5 ou exness."
	case request.AccountID <= 0:
		return nil, "Escolha a conta de destino."
	case request.Mode != "" && request.Mode != "paper":
		return nil, "O modo depois da troca é mantido ou paper."
	case request.EnableAfter && !request.StopEnabled:
		return nil, "Religar depois só vale para os agentes desligados antes da troca."
	case request.RealAllowed && request.Exchange != ui.ExchangeExness:
		return nil, "No MT5, a permissão de conta real é do agente e da conta MT5: mude-a no agente."
	}
	var names []string
	for _, name := range request.Agents {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	switch {
	case len(names) == 0:
		return nil, "Escolha os agentes."
	case len(names) > ui.MaxAgentsVenue:
		return nil, fmt.Sprintf("Escolha no máximo %d agentes de uma vez.", ui.MaxAgentsVenue)
	}
	return names, ""
}

// agentsByName returns the agents by their names.
func (s *settings) agentsByName(ctx context.Context) (map[string]store.Agent, error) {
	agents, err := s.store.Agents(ctx)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]store.Agent, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}
	return byName, nil
}

// disableForVenue disables the agents asked that are enabled, then waits for
// them to stop: the ones disabled, by name; one that can't be disabled is
// refused in its result.
func (s *settings) disableForVenue(ctx context.Context, names []string, byName map[string]store.Agent,
	results []ui.AgentsVenueResult) map[string]bool {
	stopped := map[string]bool{}
	for i, name := range names {
		a, ok := byName[name]
		if !ok || !a.Enabled {
			continue
		}
		if _, err := s.store.UpdateAgent(ctx, a.ID, store.AgentUpdate{Enabled: ptr(false)}); err != nil {
			results[i].Status, results[i].Detail = ui.VenueRefused, "Não pôde ser desligado: "+userMessage(err)
			continue
		}
		stopped[name] = true
	}
	if len(stopped) == 0 {
		return stopped
	}
	if err := s.manager.Reconcile(ctx); err != nil {
		log.Errorf("ui: %v", err)
	}
	deadline := time.Now().Add(venueStopWait)
	for time.Now().Before(deadline) {
		running := false
		for name := range stopped {
			if s.mt5.isRunning(name) {
				running = true
				break
			}
		}
		if !running {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return stopped
}

// onAccount reports whether the agent a trades the account of target.
func onAccount(a store.Agent, target venueTarget) bool {
	if target.exness != nil {
		return a.ExnessLink != nil && a.ExnessLink.AccountID == target.id
	}
	account := a.MT5AccountOf()
	return account != nil && account.ID == target.id
}

// linkTo links the agent a to the account of target, with its half of the
// double authorization of a real account of Exness.
func (s *settings) linkTo(ctx context.Context, a store.Agent, target venueTarget, realAllowed bool,
	change store.MT5Change) error {
	if target.exness != nil {
		return s.store.SetAgentExnessAccount(ctx, a.ID, &target.id, realAllowed, change)
	}
	return s.store.SetAgentMT5Account(ctx, a.ID, &target.id, change)
}

// plannedBook is an agent of a preview that would trade an account of Exness
// live once switched, and its book.
type plannedBook struct {
	agent string
	book  agentapi.ExnessBook
}

// conflictInBatch tells why the agent a, switched by a preview, would trade
// the same asset of the account of Exness of target live as another agent of
// the same batch (the preview rolls back each switch, so the store sees only
// the agents switched before it); "" when it wouldn't, its book planned.
func conflictInBatch(planned *[]plannedBook, a store.Agent, target venueTarget, request ui.AgentsVenueRequest) string {
	if target.exness == nil {
		return ""
	}
	enabled := a.Enabled && (!request.StopEnabled || request.EnableAfter)
	mode := a.Mode
	if request.Mode != "" {
		mode = request.Mode
	}
	if !enabled || mode != "live" {
		return ""
	}
	moved := a
	moved.MT5Link, moved.ExnessLink = nil, &store.AgentExnessAccount{AgentID: a.ID, AccountID: target.id,
		Account: target.exness}
	book, ok := moved.ExnessBook()
	if !ok {
		return ""
	}
	for _, p := range *planned {
		if p.book.Overlaps(book) {
			return fmt.Sprintf("O agente %s, deste lote, também operaria %s na conta Exness %s em live: um agente "+
				"live por ativo em cada conta (coloque-os em paper, ou use outra conta).", p.agent,
				strings.Join(agentapi.MT5Book{Pairs: book.Pairs}.Common(agentapi.MT5Book{Pairs: p.book.Pairs}), ";"),
				target.name)
		}
	}
	*planned = append(*planned, plannedBook{agent: a.Name, book: book})
	return ""
}

// ptr returns a pointer to value, a field of an update.
func ptr[T any](value T) *T { return &value }

// venueSummaryOf returns where the agent a trades, eg: "MetaTrader 5 · Demo".
func venueSummaryOf(a store.Agent) string {
	if account := a.ExnessAccountOf(); account != nil {
		return "Exness API · " + account.Name
	}
	if account := a.MT5AccountOf(); account != nil {
		return "MetaTrader 5 · " + account.Name
	}
	return "MetaTrader 5 · bridge própria"
}
