package metrics

import (
	"errors"
	"fmt"
	"math"
)

// Prices are USD per million tokens.
type Prices struct {
	InPerMTok  float64
	OutPerMTok float64
}

// ErrInvalidCostInput reports a negative, NaN or infinite cost input.
var ErrInvalidCostInput = errors.New("invalid cost input")

// ErrCostNotSet reports a small-model cost of zero: config.yaml leaves
// server_cost_per_1k_usd at 0.0 until Phase 3 measures it, and a zero would
// overstate the router's savings.
var ErrCostNotSet = errors.New("small-model cost not set")

func finiteNonNegative(vals ...float64) bool {
	for _, v := range vals {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// CallCost is the USD cost of one LLM call.
func CallCost(tokensIn, tokensOut int, p Prices) (float64, error) {
	if tokensIn < 0 || tokensOut < 0 || !finiteNonNegative(p.InPerMTok, p.OutPerMTok) {
		return 0, fmt.Errorf("call cost (in=%d out=%d): %w", tokensIn, tokensOut, ErrInvalidCostInput)
	}
	return (float64(tokensIn)*p.InPerMTok + float64(tokensOut)*p.OutPerMTok) / 1e6, nil
}

// RouterCostPer1k is the router's cost per 1,000 tickets: f × cLLM + cSmall,
// where f is the fallback rate in [0, 1] and both costs are per 1,000 tickets.
func RouterCostPer1k(f, cLLM, cSmall float64) (float64, error) {
	if !finiteNonNegative(f, cLLM, cSmall) || f > 1 {
		return 0, fmt.Errorf("router cost (f=%v): %w", f, ErrInvalidCostInput)
	}
	return f*cLLM + cSmall, nil
}

// BreakEvenFallback is f* = 1 − cSmall / cLLM: above it the router costs more
// than sending every ticket to the LLM. It is 0 when cSmall >= cLLM.
func BreakEvenFallback(cLLM, cSmall float64) (float64, error) {
	if !finiteNonNegative(cLLM, cSmall) || cLLM == 0 {
		return 0, fmt.Errorf("break-even (cLLM=%v): %w", cLLM, ErrInvalidCostInput)
	}
	if cSmall == 0 {
		return 0, fmt.Errorf("break-even: %w", ErrCostNotSet)
	}
	return math.Max(0, 1-cSmall/cLLM), nil
}

// Savings is the share of the LLM-only cost the router saves; negative means it costs more.
func Savings(f, cLLM, cSmall float64) (float64, error) {
	router, err := RouterCostPer1k(f, cLLM, cSmall)
	if err != nil {
		return 0, err
	}
	if cLLM == 0 {
		return 0, fmt.Errorf("savings (cLLM=0): %w", ErrInvalidCostInput)
	}
	if cSmall == 0 {
		return 0, fmt.Errorf("savings: %w", ErrCostNotSet)
	}
	return 1 - router/cLLM, nil
}
