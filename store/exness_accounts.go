package store

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm/clause"

	"github.com/raykavin/xtrader/agentapi"
	"github.com/raykavin/xtrader/exchange/exness"
)

// The kinds of the events of the accounts of Exness, see ExnessAccountEvent.
const (
	ExnessCreated  = "created"
	ExnessChanged  = "changed"
	ExnessDeleted  = "deleted"
	ExnessImported = "imported"
	ExnessLinked   = "linked"
	ExnessUnlinked = "unlinked"
	ExnessTested   = "tested"
)

// The kinds of an account of Exness, as the API confirmed them (is_demo).
const (
	ExnessKindDemo = "demo"
	ExnessKindReal = "real"
)

// ExnessAccount is an account of the Exness Trader API (exness_accounts): the
// number of its trading account, the Gateway of its discovery, the identifier
// of its API key and its private key, encrypted, only ever given to the agent
// signing with it; whether it may trade real (AllowReal, the account's half of
// the double authorization) or trade at all (ReadOnly); what the API
// confirmed of it (Kind, Currency, CheckedAt, CheckError).
type ExnessAccount struct {
	ID            int64      `gorm:"primaryKey" json:"id"`
	Name          string     `json:"name"`
	AccountNumber string     `gorm:"column:account_number" json:"account_number"`
	Gateway       string     `json:"gateway"`
	APIKey        string     `gorm:"column:api_key" json:"api_key"`
	PrivateKey    []byte     `json:"-"` // encrypted
	AllowReal     bool       `json:"allow_real"`
	ReadOnly      bool       `json:"read_only"`
	Kind          string     `json:"kind"`
	Currency      string     `json:"currency"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
	CheckError    string     `json:"check_error"`
	UpdatedBy     string     `json:"updated_by"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (ExnessAccount) TableName() string { return "exness_accounts" }

// recorded returns the account as its events record it: the private key only
// as set or not.
func (a ExnessAccount) recorded() map[string]any {
	return map[string]any{"name": a.Name, "account_number": a.AccountNumber, "gateway": a.Gateway,
		"api_key": a.APIKey, "allow_real": a.AllowReal, "read_only": a.ReadOnly,
		"private_key_set": len(a.PrivateKey) > 0}
}

// AgentExnessAccount is the account of Exness an agent trades
// (agent_exness_accounts), see Agent.ExnessLink: the agent's half of the
// double authorization of a real account with it.
type AgentExnessAccount struct {
	AgentID     int64          `gorm:"primaryKey;autoIncrement:false" json:"-"`
	AccountID   int64          `json:"account_id"`
	Account     *ExnessAccount `gorm:"foreignKey:AccountID" json:"-"`
	RealAllowed bool           `json:"real_allowed"`
	UpdatedBy   string         `json:"updated_by"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

func (AgentExnessAccount) TableName() string { return "agent_exness_accounts" }

// ExnessAccountEvent is an event of the accounts of Exness
// (exness_account_events), never holding a secret.
type ExnessAccountEvent struct {
	ID          int64           `gorm:"primaryKey" json:"id"`
	At          time.Time       `json:"at"`
	AccountID   *int64          `json:"account_id,omitempty"`
	AgentID     *int64          `json:"agent_id,omitempty"`
	Kind        string          `json:"kind"`
	RequestedBy string          `json:"requested_by"`
	UserID      *int64          `json:"user_id,omitempty"`
	Reason      string          `json:"reason"`
	Previous    json.RawMessage `gorm:"type:jsonb" json:"previous,omitempty"`
	Next        json.RawMessage `gorm:"type:jsonb" json:"next,omitempty"`
}

func (ExnessAccountEvent) TableName() string { return "exness_account_events" }

// ExnessPosition is a position of an account of Exness an agent opened, as
// the agent told it (exness_positions).
type ExnessPosition struct {
	AccountNumber string     `gorm:"column:account_number;primaryKey" json:"account_number"`
	PositionID    string     `gorm:"column:position_id;primaryKey" json:"position_id"`
	AgentID       int64      `json:"agent_id"`
	Pair          string     `json:"pair"`
	Side          string     `json:"side"`
	OrderID       string     `json:"order_id"`
	RequestKey    string     `gorm:"column:request_key" json:"request_key"`
	OpenedAt      time.Time  `json:"opened_at"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (ExnessPosition) TableName() string { return "exness_positions" }

// ExnessAccountInput is an account of Exness to create, or the change of
// one, of the fields set: the private key as Secret (nil, or "" on a change,
// keeps it: it can't be removed from an account, only replaced).
type ExnessAccountInput struct {
	Name          *string
	AccountNumber *string
	Gateway       *string
	APIKey        *string
	AllowReal     *bool
	ReadOnly      *bool
	PrivateKey    Secret
}

// maxExnessName bounds the name of an account of Exness.
const maxExnessName = 64

var exnessNumberRegexp = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// exnessKeyOf is the place of the private key of the account of Exness of id.
func exnessKeyOf(id int64) string { return placeOf("exness_accounts", "private_key", id) }

// apply applies in to a, trimmed.
func (in ExnessAccountInput) apply(a *ExnessAccount) {
	if in.Name != nil {
		a.Name = strings.TrimSpace(*in.Name)
	}
	if in.AccountNumber != nil {
		a.AccountNumber = strings.TrimSpace(*in.AccountNumber)
	}
	if in.Gateway != nil {
		a.Gateway = strings.TrimRight(strings.TrimSpace(*in.Gateway), "/")
	}
	if in.APIKey != nil {
		a.APIKey = strings.TrimSpace(*in.APIKey)
	}
	if in.AllowReal != nil {
		a.AllowReal = *in.AllowReal
	}
	if in.ReadOnly != nil {
		a.ReadOnly = *in.ReadOnly
	}
}

// ValidateExnessGateway checks a Gateway: an HTTPS base URL, a host only.
func ValidateExnessGateway(gateway string) error {
	if !regexp.MustCompile(`^https://[^/?#@\s]+$`).MatchString(gateway) {
		return fmt.Errorf("%w: conta Exness: o Gateway deve ser https://<host>, sem caminho nem credenciais "+
			"(um dos DNS Hostnames da API Management da Exness)", ErrInvalid)
	}
	return nil
}

// validateExnessAccount returns why a is refused: the private key given
// parsed (128 hex characters of a key of Exness, the public half matching its
// seed, or an unencrypted PKCS#8 PEM), never shown in the error.
func validateExnessAccount(a ExnessAccount, in ExnessAccountInput, creating bool) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: conta Exness: %s", ErrInvalid, fmt.Sprintf(format, args...))
	}
	switch {
	case a.Name == "" || len([]rune(a.Name)) > maxExnessName || !oneLine(a.Name):
		return invalid("o apelido deve ter de 1 a %d caracteres, numa linha só", maxExnessName)
	case !exnessNumberRegexp.MatchString(a.AccountNumber):
		return invalid("o número da conta deve ser um número inteiro positivo, sem zeros à esquerda")
	case exness.ValidateAPIKey(a.APIKey) != nil:
		return invalid("o identificador da API Key deve ser exnsk-..., como a Exness o mostra")
	}
	if err := ValidateExnessGateway(a.Gateway); err != nil {
		return err
	}
	key := ""
	if in.PrivateKey != nil {
		key = strings.TrimSpace(*in.PrivateKey)
	}
	switch {
	case creating && key == "":
		return invalid("informe a chave privada Ed25519 da API Key")
	case key != "":
		if _, err := exness.ParsePrivateKey(key); err != nil {
			return invalid("a chave privada não é uma chave Ed25519 válida: use os 128 caracteres hexadecimais " +
				"gerados pela Exness (a semente seguida da parte pública, que deve corresponder a ela) ou um PEM " +
				"PKCS#8 sem senha (-----BEGIN PRIVATE KEY-----)")
		}
	}
	return nil
}

// addExnessEvent records e.
func (s *Store) addExnessEvent(ctx context.Context, e ExnessAccountEvent) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	return s.conn(ctx).Create(&e).Error
}

// exnessAccountSearch is where a search of the accounts of Exness looks.
var exnessAccountSearch = []searchField{
	textField("exness_accounts.name"),
	textField("exness_accounts.account_number"),
	textField("exness_accounts.gateway"),
	textField("exness_accounts.kind"),
	textField("exness_accounts.currency"),
	relatedField(`EXISTS (SELECT 1 FROM agent_exness_accounts l
		JOIN agents a ON a.id = l.agent_id AND a.deleted_at IS NULL
		WHERE l.account_id = exness_accounts.id AND %s)`, "a.name"),
}

// FindExnessAccounts returns the accounts of Exness of q, by their names.
func (s *Store) FindExnessAccounts(ctx context.Context, q ListQuery) (Listed[ExnessAccount], error) {
	db := s.conn(ctx).Model(&ExnessAccount{}).Scopes(searchScope(q.Search, exnessAccountSearch...))
	return list[ExnessAccount](db, q, byFields("lower(exness_accounts.name)", "exness_accounts.id"))
}

// ExnessAccounts returns every account of Exness, by their names.
func (s *Store) ExnessAccounts(ctx context.Context) ([]ExnessAccount, error) {
	listed, err := s.FindExnessAccounts(ctx, ListQuery{})
	return listed.Rows, err
}

// ExnessAccount returns the account of Exness of id, ErrNotFound without one.
func (s *Store) ExnessAccount(ctx context.Context, id int64) (ExnessAccount, error) {
	var account ExnessAccount
	err := s.conn(ctx).Take(&account, id).Error
	return account, notFound(err, fmt.Sprintf("a conta Exness %d", id))
}

// ExnessAccountByNumber returns the account of Exness of a trading account,
// false without one.
func (s *Store) ExnessAccountByNumber(ctx context.Context, number string) (ExnessAccount, bool, error) {
	var accounts []ExnessAccount
	if err := s.conn(ctx).Where("account_number = ?", strings.TrimSpace(number)).Limit(1).Find(&accounts).Error; err != nil {
		return ExnessAccount{}, false, err
	}
	if len(accounts) == 0 {
		return ExnessAccount{}, false, nil
	}
	return accounts[0], true, nil
}

// ExnessPrivateKey returns the private key of account, decrypted. Only to
// give it to the agent signing with it, or to test the account.
func (s *Store) ExnessPrivateKey(account ExnessAccount) (string, error) {
	return s.open(exnessKeyOf(account.ID), account.PrivateKey)
}

// sealExness seals the private key of in into a, its ID set: an empty one
// keeps the one kept.
func (s *Store) sealExness(a *ExnessAccount, in ExnessAccountInput) error {
	if in.PrivateKey == nil || strings.TrimSpace(*in.PrivateKey) == "" {
		return nil
	}
	key := strings.TrimSpace(*in.PrivateKey)
	return s.sealInto(&a.PrivateKey, exnessKeyOf(a.ID), &key)
}

// CreateExnessAccount creates the account of Exness of in, every field and
// the private key required, recorded.
func (s *Store) CreateExnessAccount(ctx context.Context, in ExnessAccountInput, change MT5Change) (ExnessAccount, error) {
	var account ExnessAccount
	in.apply(&account)
	account.UpdatedBy = change.By
	if err := validateExnessAccount(account, in, true); err != nil {
		return ExnessAccount{}, err
	}
	event := ExnessCreated
	if change.By == ImportedBy {
		event = ExnessImported
	}
	err := s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.conn(ctx).Omit("PrivateKey").Create(&account).Error; err != nil {
			return notFound(err, "a conta Exness")
		}
		if err := s.sealExness(&account, in); err != nil {
			return err
		}
		if err := s.conn(ctx).Model(&account).Update("private_key", account.PrivateKey).Error; err != nil {
			return err
		}
		return s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &account.ID, Kind: event, RequestedBy: change.By,
			UserID: change.UserID, Reason: change.Reason, Next: jsonOf(account.recorded())})
	})
	return account, err
}

// UpdateExnessAccount changes the account of Exness of id as in, validated,
// recorded, and returns it before and after. Its identity (the number and the
// Gateway) changes only without an agent linked, see ExnessAccountAgents.
func (s *Store) UpdateExnessAccount(ctx context.Context, id int64, in ExnessAccountInput,
	change MT5Change) (previous, next ExnessAccount, err error) {
	err = s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.conn(ctx).Clauses(lockForUpdate()).Take(&previous, id).Error; err != nil {
			return notFound(err, fmt.Sprintf("a conta Exness %d", id))
		}
		next = previous
		in.apply(&next)
		if err := validateExnessAccount(next, in, false); err != nil {
			return err
		}
		if next.AccountNumber != previous.AccountNumber {
			var linked int64
			if err := s.conn(ctx).Model(&AgentExnessAccount{}).Where("account_id = ?", id).Count(&linked).Error; err != nil {
				return err
			}
			if linked > 0 {
				return fmt.Errorf("%w: conta Exness: o número da conta não muda com agentes vinculados (%d): o "+
					"histórico das posições fica ligado à conta original; cadastre outra conta", ErrConflict, linked)
			}
			next.Kind, next.Currency, next.CheckedAt, next.CheckError = "", "", nil, ""
		}
		if err := s.sealExness(&next, in); err != nil {
			return err
		}
		next.UpdatedBy, next.UpdatedAt = change.By, time.Now()
		if err := s.conn(ctx).Select("*").Save(&next).Error; err != nil {
			return notFound(err, "a conta Exness")
		}
		return s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &id, Kind: ExnessChanged, RequestedBy: change.By,
			UserID: change.UserID, Reason: change.Reason, Previous: jsonOf(previous.recorded()),
			Next: jsonOf(next.recorded())})
	})
	return previous, next, err
}

// DeleteExnessAccount deletes the account of Exness of id, without an agent,
// its events and the history of its positions kept.
func (s *Store) DeleteExnessAccount(ctx context.Context, id int64, change MT5Change) error {
	return s.Transaction(ctx, func(ctx context.Context) error {
		var account ExnessAccount
		if err := s.conn(ctx).Clauses(lockForUpdate()).Take(&account, id).Error; err != nil {
			return notFound(err, fmt.Sprintf("a conta Exness %d", id))
		}
		var linked int64
		if err := s.conn(ctx).Model(&AgentExnessAccount{}).Where("account_id = ?", id).Count(&linked).Error; err != nil {
			return err
		}
		if linked > 0 {
			return fmt.Errorf("%w: conta Exness: %d agentes operam a conta %s: vincule-os a outra conta antes",
				ErrConflict, linked, account.Name)
		}
		if err := s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &id, Kind: ExnessDeleted,
			RequestedBy: change.By, UserID: change.UserID, Reason: change.Reason,
			Previous: jsonOf(account.recorded())}); err != nil {
			return err
		}
		return s.conn(ctx).Delete(&ExnessAccount{}, id).Error
	})
}

// SetExnessAccountCheck records what a test of the account confirmed: its
// kind and currency, or why it failed; recorded as an event when by someone.
func (s *Store) SetExnessAccountCheck(ctx context.Context, id int64, kind, currency, failure string,
	change MT5Change) error {
	now := time.Now()
	updates := map[string]any{"checked_at": now, "check_error": failure}
	if kind != "" { // read from the account, even when a later step failed (eg: a real one not allowed)
		updates["kind"] = kind
	}
	if currency != "" {
		updates["currency"] = currency
	}
	return s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.conn(ctx).Model(&ExnessAccount{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if change.By == "" {
			return nil
		}
		return s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &id, Kind: ExnessTested, RequestedBy: change.By,
			UserID: change.UserID, Reason: change.Reason, Next: jsonOf(map[string]any{"kind": kind,
				"currency": currency, "error": failure})})
	})
}

// ExnessAccountEvents returns the last limit events of the account of Exness
// of id, newest first.
func (s *Store) ExnessAccountEvents(ctx context.Context, id int64, limit int) ([]ExnessAccountEvent, error) {
	var events []ExnessAccountEvent
	err := s.conn(ctx).Where("account_id = ?", id).Order("id DESC").Limit(limit).Find(&events).Error
	return events, err
}

// ExnessAccountAgents returns the names of the agents linked to the accounts
// of Exness, by account.
func (s *Store) ExnessAccountAgents(ctx context.Context) (map[int64][]string, error) {
	var rows []struct {
		AccountID int64
		Name      string
	}
	err := s.conn(ctx).Raw(`SELECT l.account_id, a.name FROM agent_exness_accounts l
		JOIN agents a ON a.id = l.agent_id AND a.deleted_at IS NULL ORDER BY lower(a.name)`).Scan(&rows).Error
	agents := map[int64][]string{}
	for _, row := range rows {
		agents[row.AccountID] = append(agents[row.AccountID], row.Name)
	}
	return agents, err
}

// SetAgentExnessAccount links the agent of agentID to the account of Exness of
// accountID (nil unlinks it, the agent back on MT5), with the agent's half of
// the double authorization of a real account: the agent trades Exness from
// then on, its link to an account of MT5 removed (its agent_accounts kept, so
// a link back to MT5 finds its magic number), recorded. Whether the agent is
// stopped and flat is checked by the controller, before.
func (s *Store) SetAgentExnessAccount(ctx context.Context, agentID int64, accountID *int64, realAllowed bool,
	change MT5Change) error {
	return s.Transaction(ctx, func(ctx context.Context) error {
		if err := s.lockAgents(ctx); err != nil {
			return err
		}
		var current []AgentExnessAccount
		if err := s.conn(ctx).Where("agent_id = ?", agentID).Find(&current).Error; err != nil {
			return err
		}
		if accountID == nil {
			if len(current) == 0 {
				return nil
			}
			if err := s.conn(ctx).Delete(&AgentExnessAccount{}, agentID).Error; err != nil {
				return err
			}
			return s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &current[0].AccountID, AgentID: &agentID,
				Kind: ExnessUnlinked, RequestedBy: change.By, UserID: change.UserID, Reason: change.Reason})
		}
		var account ExnessAccount
		if err := s.conn(ctx).Take(&account, *accountID).Error; err != nil {
			return notFound(err, fmt.Sprintf("a conta Exness %d", *accountID))
		}
		if len(current) > 0 && current[0].AccountID == *accountID && current[0].RealAllowed == realAllowed {
			return nil
		}
		var agent Agent // as it trades on the account: no other agent live on its pairs there
		if err := s.conn(ctx).Preload("Account").Preload("LLM").Take(&agent, agentID).Error; err != nil {
			return notFound(err, "o agente")
		}
		agent.MT5Link, agent.ExnessLink = nil, &AgentExnessAccount{AgentID: agentID, AccountID: account.ID,
			Account: &account}
		if err := s.checkBookFree(ctx, agentID, agent); err != nil {
			return err
		}
		// the agent leaves MT5: its link there removed, recorded
		var mt5 []AgentMT5Account
		if err := s.conn(ctx).Where("agent_id = ?", agentID).Find(&mt5).Error; err != nil {
			return err
		}
		if len(mt5) > 0 {
			if err := s.conn(ctx).Delete(&AgentMT5Account{}, agentID).Error; err != nil {
				return err
			}
			if err := s.addMT5Event(ctx, MT5AccountEvent{AccountID: &mt5[0].AccountID, AgentID: &agentID,
				Kind: MT5Unlinked, RequestedBy: change.By, UserID: change.UserID,
				Reason: joinReason(change.Reason, "agente movido para a Exness API")}); err != nil {
				return err
			}
		}
		link := AgentExnessAccount{AgentID: agentID, AccountID: account.ID, RealAllowed: realAllowed,
			UpdatedBy: change.By, UpdatedAt: time.Now()}
		if err := s.conn(ctx).Save(&link).Error; err != nil {
			return notFound(err, "o agente")
		}
		var previous any
		if len(current) > 0 {
			previous = map[string]any{"account_id": current[0].AccountID, "real_allowed": current[0].RealAllowed}
		}
		return s.addExnessEvent(ctx, ExnessAccountEvent{AccountID: &account.ID, AgentID: &agentID, Kind: ExnessLinked,
			RequestedBy: change.By, UserID: change.UserID, Reason: change.Reason, Previous: jsonOf(previous),
			Next: jsonOf(map[string]any{"real_allowed": realAllowed})})
	})
}

// joinReason appends a note to a reason.
func joinReason(reason, note string) string {
	if reason == "" {
		return note
	}
	return reason + "; " + note
}

// SaveExnessPosition writes a position an agent told it owns: refused (for
// good) when the agent isn't linked to the account of the position.
func (s *Store) SaveExnessPosition(ctx context.Context, agentID int64, p agentapi.VenuePosition) error {
	if p.PositionID == "" || !exnessNumberRegexp.MatchString(p.AccountID) || (p.Side != "buy" && p.Side != "sell") {
		return fmt.Errorf("%w: a position of Exness without its account, its ID or its side", ErrInvalid)
	}
	return s.Transaction(ctx, func(ctx context.Context) error {
		var links []AgentExnessAccount
		if err := s.conn(ctx).Preload("Account").Where("agent_id = ?", agentID).Find(&links).Error; err != nil {
			return err
		}
		var owner []ExnessPosition
		if err := s.conn(ctx).Where("account_number = ? AND position_id = ?", p.AccountID, p.PositionID).
			Find(&owner).Error; err != nil {
			return err
		}
		switch {
		case len(owner) > 0 && owner[0].AgentID != agentID:
			return fmt.Errorf("%w: the position %s of the Exness account %s is the agent %d's", ErrInvalid,
				p.PositionID, p.AccountID, owner[0].AgentID)
		case len(owner) == 0 && (len(links) == 0 || links[0].Account == nil || links[0].Account.AccountNumber != p.AccountID):
			return fmt.Errorf("%w: the agent %d isn't linked to the Exness account %s", ErrInvalid, agentID, p.AccountID)
		}
		row := ExnessPosition{AccountNumber: p.AccountID, PositionID: p.PositionID, AgentID: agentID, Pair: p.Pair,
			Side: p.Side, OrderID: p.OrderID, RequestKey: p.Key, OpenedAt: p.Opened, ClosedAt: p.Closed,
			UpdatedAt: time.Now()}
		return s.conn(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "account_number"},
			{Name: "position_id"}}, DoUpdates: clause.AssignmentColumns([]string{"pair", "side", "order_id",
			"request_key", "closed_at", "updated_at"})}).Create(&row).Error
	})
}

// ExnessPositionsOf returns the positions of the accounts of Exness the
// agent of agentID owns, the open ones only when open.
func (s *Store) ExnessPositionsOf(ctx context.Context, agentID int64, open bool) ([]ExnessPosition, error) {
	var positions []ExnessPosition
	db := s.conn(ctx).Where("agent_id = ?", agentID)
	if open {
		db = db.Where("closed_at IS NULL")
	}
	err := db.Order("opened_at, position_id").Find(&positions).Error
	return positions, err
}

// ExnessPositionOwners returns the agents owning the positions of an account
// of Exness, by position.
func (s *Store) ExnessPositionOwners(ctx context.Context, accountNumber string) (map[string]int64, error) {
	var positions []ExnessPosition
	if err := s.conn(ctx).Where("account_number = ?", accountNumber).Find(&positions).Error; err != nil {
		return nil, err
	}
	owners := make(map[string]int64, len(positions))
	for _, p := range positions {
		owners[p.PositionID] = p.AgentID
	}
	return owners, nil
}
