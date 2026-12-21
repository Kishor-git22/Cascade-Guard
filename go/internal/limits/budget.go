package limits

import (
	"errors"
	"math"
	"sync"
	"time"
)

// ErrCapReached means today's USD spend cap would be exceeded.
var ErrCapReached = errors.New("daily usd cap reached")

// Budget is the daily USD spend cap. A caller reserves a worst-case cost before a paid
// call and settles the real cost after it, so concurrent calls cannot overshoot the cap.
// The day is the UTC calendar day. Spend is kept in memory.
type Budget struct {
	mu       sync.Mutex
	cap      float64
	day      string
	spent    float64
	reserved float64
	now      func() time.Time
}

// NewBudget returns a cap of capUSD a day; capUSD must be positive and finite.
func NewBudget(capUSD float64) *Budget {
	return &Budget{cap: capUSD, now: time.Now}
}

// Reservation is a held amount that must be settled exactly once.
type Reservation struct {
	b    *Budget
	day  string
	held float64
	done bool
}

func (b *Budget) roll() {
	if d := b.now().UTC().Format(time.DateOnly); d != b.day {
		b.day, b.spent, b.reserved = d, 0, 0
	}
}

// Reserve holds maxUSD against today's cap, or returns ErrCapReached.
func (b *Budget) Reserve(maxUSD float64) (*Reservation, error) {
	if maxUSD < 0 || math.IsNaN(maxUSD) || math.IsInf(maxUSD, 0) {
		return nil, ErrCapReached
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	if b.spent+b.reserved+maxUSD > b.cap {
		return nil, ErrCapReached
	}
	b.reserved += maxUSD
	return &Reservation{b: b, day: b.day, held: maxUSD}, nil
}

// Settle releases the hold and records actualUSD as spent. A second call does nothing.
// A negative or non-finite actual is recorded as the full hold.
func (r *Reservation) Settle(actualUSD float64) {
	b := r.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.done {
		return
	}
	r.done = true
	if actualUSD < 0 || math.IsNaN(actualUSD) || math.IsInf(actualUSD, 0) {
		actualUSD = r.held
	}
	b.roll()
	if r.day == b.day {
		b.reserved = math.Max(0, b.reserved-r.held)
	}
	// A call that spans midnight is charged to the new day, the safe side of the cap.
	b.spent += actualUSD
}

// Spent is today's settled spend and the cap.
func (b *Budget) Spent() (spent, capUSD float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.roll()
	return b.spent, b.cap
}
