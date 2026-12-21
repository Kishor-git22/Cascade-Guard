package limits

import (
	"errors"
	"math"
	"sync"
	"testing"
	"time"
)

func TestReserveAndSettle(t *testing.T) {
	b := NewBudget(1.0)
	r, err := b.Reserve(0.6)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reserve(0.5); !errors.Is(err, ErrCapReached) {
		t.Fatalf("held amount ignored: %v", err)
	}
	r.Settle(0.1)
	r.Settle(5) // a second settle does nothing
	if spent, _ := b.Spent(); spent != 0.1 {
		t.Fatalf("spent %v, want 0.1", spent)
	}
	if _, err := b.Reserve(0.9); err != nil {
		t.Fatalf("released hold not freed: %v", err)
	}
}

func TestBadAmounts(t *testing.T) {
	b := NewBudget(1.0)
	for _, v := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := b.Reserve(v); !errors.Is(err, ErrCapReached) {
			t.Errorf("Reserve(%v) = %v", v, err)
		}
	}
	r, err := b.Reserve(0.4)
	if err != nil {
		t.Fatal(err)
	}
	r.Settle(math.NaN())
	if spent, _ := b.Spent(); spent != 0.4 {
		t.Fatalf("NaN settle recorded %v, want the full hold", spent)
	}
}

func TestCapResetsAtUTCMidnight(t *testing.T) {
	c := &clock{t: time.Date(2026, 1, 1, 23, 59, 0, 0, time.UTC)}
	b := NewBudget(1.0)
	b.now = c.now
	r, err := b.Reserve(0.5)
	if err != nil {
		t.Fatal(err)
	}
	r.Settle(1.0)
	if _, err := b.Reserve(0.01); !errors.Is(err, ErrCapReached) {
		t.Fatal("cap not enforced")
	}
	held, err := b.Reserve(0)
	if err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(2 * time.Minute)
	if spent, _ := b.Spent(); spent != 0 {
		t.Fatalf("new day spent %v", spent)
	}
	held.Settle(0.2) // spans midnight: charged to the new day
	if spent, _ := b.Spent(); spent != 0.2 {
		t.Fatalf("spanning call charged %v, want 0.2", spent)
	}
}

func TestConcurrentReservationsNeverOvershoot(t *testing.T) {
	b := NewBudget(1.0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for range 100 {
		wg.Go(func() {
			r, err := b.Reserve(0.1)
			if err != nil {
				return
			}
			mu.Lock()
			granted++
			mu.Unlock()
			r.Settle(0.1)
		})
	}
	wg.Wait()
	if spent, _ := b.Spent(); spent > 1.0+1e-9 || granted > 10 {
		t.Fatalf("spent %v over %d calls", spent, granted)
	}
}
