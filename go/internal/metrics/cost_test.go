package metrics

import (
	"errors"
	"math"
	"testing"
)

const eps = 1e-12

var opus = Prices{InPerMTok: 4, OutPerMTok: 20}

func TestCallCost(t *testing.T) {
	tests := []struct {
		name    string
		in, out int
		p       Prices
		want    float64
	}{
		{"zero tokens", 0, 0, opus, 0},
		{"one million in", 1_000_000, 0, opus, 4},
		{"one million out", 0, 1_000_000, opus, 20},
		{"mixed", 500, 50, opus, (500*4 + 50*20) / 1e6},
		{"haiku", 1_000_000, 1_000_000, Prices{0.10, 0.50}, 0.60},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CallCost(tc.in, tc.out, tc.p)
			if err != nil || math.Abs(got-tc.want) > eps {
				t.Fatalf("CallCost = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestCostRejectsBadInput(t *testing.T) {
	cases := map[string]func() error{
		"negative tokens": func() error { _, err := CallCost(-1, 0, opus); return err },
		"NaN price":       func() error { _, err := CallCost(1, 1, Prices{math.NaN(), 1}); return err },
		"f above 1":       func() error { _, err := RouterCostPer1k(1.1, 1, 0); return err },
		"negative f":      func() error { _, err := RouterCostPer1k(-0.1, 1, 0); return err },
		"infinite cost":   func() error { _, err := RouterCostPer1k(0.5, math.Inf(1), 0); return err },
		"zero llm cost":   func() error { _, err := BreakEvenFallback(0, 1); return err },
		"savings zero":    func() error { _, err := Savings(0.5, 0, 0); return err },
	}
	for name, fn := range cases {
		if err := fn(); !errors.Is(err, ErrInvalidCostInput) {
			t.Errorf("%s: err = %v, want ErrInvalidCostInput", name, err)
		}
	}
}

func TestZeroSmallCostIsNotSet(t *testing.T) {
	if _, err := BreakEvenFallback(10, 0); !errors.Is(err, ErrCostNotSet) {
		t.Errorf("BreakEvenFallback(10, 0) err = %v, want ErrCostNotSet", err)
	}
	if _, err := Savings(0.2, 10, 0); !errors.Is(err, ErrCostNotSet) {
		t.Errorf("Savings(0.2, 10, 0) err = %v, want ErrCostNotSet", err)
	}
}

func TestRouterBreakEvenAndSavings(t *testing.T) {
	const cLLM, cSmall = 10.0, 1.0
	fStar, err := BreakEvenFallback(cLLM, cSmall)
	if err != nil || math.Abs(fStar-0.9) > eps {
		t.Fatalf("break-even = %v, %v; want 0.9", fStar, err)
	}
	// At f*, the router costs exactly what LLM-only costs.
	router, _ := RouterCostPer1k(fStar, cLLM, cSmall)
	if math.Abs(router-cLLM) > eps {
		t.Fatalf("router cost at f* = %v, want %v", router, cLLM)
	}
	s, _ := Savings(0.2, cLLM, cSmall)
	if math.Abs(s-0.7) > eps {
		t.Fatalf("savings at f=0.2 = %v, want 0.7", s)
	}
	if s, _ := Savings(1, cLLM, cSmall); s >= 0 {
		t.Fatalf("savings at f=1 = %v, want negative", s)
	}
	if f, _ := BreakEvenFallback(1, 2); f != 0 {
		t.Fatalf("break-even when small costs more = %v, want 0", f)
	}
}
