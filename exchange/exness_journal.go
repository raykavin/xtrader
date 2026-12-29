package exchange

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tidwall/buntdb"
)

// The states of an intent of the Exness adapter.
const (
	intentSending   = "sending"   // written before the request: its outcome unknown until reconciled
	intentAccepted  = "accepted"  // acknowledged: its operation known, its result awaited
	intentConfirmed = "confirmed" // its transaction_event (or operation status) told it done
	intentRejected  = "rejected"  // refused before or after its acceptance: nothing done
	intentUnknown   = "unknown"   // its outcome not told in time: the pair settles it first
)

// The kinds of an intent.
const (
	intentOpen    = "open"    // a position opened at the market
	intentClose   = "close"   // a position closed, whole or a part
	intentPending = "pending" // a limit or stop order placed
	intentSLTP    = "sltp"    // the levels of a position set
	intentModify  = "modify"  // an order modified (pending or sltp)
	intentCancel  = "cancel"  // an order cancelled
)

// exnessIntent is a mutating request of the adapter, written to the journal
// with its idempotency key before it is sent, so that a request lost (the
// agent stopped, the answer lost) is reconciled from it, sent again with the
// same key only when its outcome is still unknown.
type exnessIntent struct {
	Key         string    `json:"key"`
	Kind        string    `json:"kind"`
	Pair        string    `json:"pair"`
	Side        string    `json:"side,omitempty"`
	Volume      string    `json:"volume,omitempty"`
	Price       string    `json:"price,omitempty"`
	Stop        string    `json:"stop,omitempty"`
	Profit      string    `json:"profit,omitempty"`
	Target      string    `json:"target,omitempty"` // the position or the order acted on
	Held        string    `json:"held,omitempty"`   // a close: the volume the position held when asked
	Body        []byte    `json:"body,omitempty"`   // the exact body sent, sent again as is
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	State       string    `json:"state"`
	OperationID string    `json:"operation_id,omitempty"`
	Error       string    `json:"error,omitempty"`
	Positions   []string  `json:"positions,omitempty"` // the positions its result opened or changed
	Orders      []string  `json:"orders,omitempty"`    // the orders its result placed or changed
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
}

// settled reports whether an intent's outcome is known.
func (i exnessIntent) settled() bool {
	return i.State == intentConfirmed || i.State == intentRejected
}

// exnessOwned is a position of the account opened by the agent: the account
// has no magic number nor comment on its positions, so the journal is the
// only record of what is the agent's (also sent to the controller).
type exnessOwned struct {
	PositionID string     `json:"position_id"`
	Pair       string     `json:"pair"`
	Side       string     `json:"side"`
	Key        string     `json:"key"`      // the intent that opened it
	OrderID    string     `json:"order_id"` // the pending order that opened it, if any
	Entry      int64      `json:"entry"`    // the ExchangeID of its entry order
	Generation int        `json:"generation"`
	Opened     time.Time  `json:"opened"`
	Closed     *time.Time `json:"closed,omitempty"`
}

// exnessOwnedOrder is a pending order placed by the agent.
type exnessOwnedOrder struct {
	OrderID string    `json:"order_id"`
	Pair    string    `json:"pair"`
	Key     string    `json:"key"`
	Entry   int64     `json:"entry"`
	Placed  time.Time `json:"placed"`
}

// The prefixes of the keys of the journal.
const (
	journalIntent = "intent:"
	journalOwned  = "owned:"
	journalOrder  = "order:"
	journalID     = "id:" // an external ID of more than 60 bits: its surrogate
)

// exnessJournal is the journal of the adapter on disk (buntdb, synced on
// every write): its intents, the positions and orders it owns.
type exnessJournal struct {
	db *buntdb.DB
}

// openExnessJournal opens the journal of path, ":memory:" for one in memory
// (tests).
func openExnessJournal(path string) (*exnessJournal, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("exness: the journal %s: %w", path, err)
		}
	}
	db, err := buntdb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("exness: the journal %s: %w", path, err)
	}
	if err := db.SetConfig(buntdb.Config{SyncPolicy: buntdb.Always, AutoShrinkPercentage: 100,
		AutoShrinkMinSize: 1 << 20}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &exnessJournal{db: db}, nil
}

func (j *exnessJournal) close() error { return j.db.Close() }

func (j *exnessJournal) put(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return j.db.Update(func(tx *buntdb.Tx) error {
		_, _, err := tx.Set(key, string(data), nil)
		return err
	})
}

func (j *exnessJournal) putIntent(intent exnessIntent) error {
	return j.put(journalIntent+intent.Key, intent)
}

func (j *exnessJournal) putOwned(owned exnessOwned) error {
	return j.put(journalOwned+owned.PositionID, owned)
}

func (j *exnessJournal) putOrder(order exnessOwnedOrder) error {
	return j.put(journalOrder+order.OrderID, order)
}

func (j *exnessJournal) deleteOrder(orderID string) error {
	return j.db.Update(func(tx *buntdb.Tx) error {
		_, err := tx.Delete(journalOrder + orderID)
		if errors.Is(err, buntdb.ErrNotFound) {
			return nil
		}
		return err
	})
}

// each calls fn with the values of the keys of prefix, in order.
func each[T any](j *exnessJournal, prefix string, fn func(T)) error {
	var failed error
	err := j.db.View(func(tx *buntdb.Tx) error {
		return tx.AscendKeys(prefix+"*", func(key, value string) bool {
			var item T
			if err := json.Unmarshal([]byte(value), &item); err != nil {
				failed = fmt.Errorf("exness: the journal: %s: %w", key, err)
				return false
			}
			fn(item)
			return true
		})
	})
	if err == nil {
		err = failed
	}
	return err
}

// surrogate returns the ExchangeID kept for an external ID of more than 60
// bits, assigning id when none is kept.
func (j *exnessJournal) surrogate(external string, id int64) (int64, error) {
	var kept int64
	err := j.db.Update(func(tx *buntdb.Tx) error {
		value, err := tx.Get(journalID + external)
		if err == nil {
			_, err = fmt.Sscan(value, &kept)
			return err
		}
		if !errors.Is(err, buntdb.ErrNotFound) {
			return err
		}
		kept = id
		_, _, err = tx.Set(journalID+external, fmt.Sprint(id), nil)
		return err
	})
	return kept, err
}
