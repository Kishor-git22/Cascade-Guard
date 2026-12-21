package metrics

import (
	"math"
	"slices"
)

// Outcome is one scored ticket. OK is false when no decision came back; such a ticket
// counts as wrong on every measure.
type Outcome struct {
	Gold, Pred             string
	GoldAction, PredAction string
	Critical               bool
	LatencyMs              float64
	TokensIn, TokensOut    int
	OK                     bool
}

// Stat computes one measure over the tickets picked by idx (indices into the outcomes,
// repeats allowed). ok is false when the measure is undefined for that sample.
type Stat func(o []Outcome, idx []int) (v float64, ok bool)

// All returns the indices 0..n-1.
func All(n int) []int {
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	return idx
}

func share(o []Outcome, idx []int, hit func(Outcome) bool, in func(Outcome) bool) (float64, bool) {
	n, k := 0, 0
	for _, i := range idx {
		if !in(o[i]) {
			continue
		}
		n++
		if hit(o[i]) {
			k++
		}
	}
	if n == 0 {
		return 0, false
	}
	return float64(k) / float64(n), true
}

func every(Outcome) bool { return true }

// Accuracy is the share of tickets whose predicted intent is the gold intent.
func Accuracy(o []Outcome, idx []int) (float64, bool) {
	return share(o, idx, func(x Outcome) bool { return x.OK && x.Pred == x.Gold }, every)
}

// ActionAccuracy is the share of tickets whose action is the policy's action for the
// gold intent.
func ActionAccuracy(o []Outcome, idx []int) (float64, bool) {
	return share(o, idx, func(x Outcome) bool { return x.OK && x.PredAction == x.GoldAction }, every)
}

// CriticalRecall is the share of critical tickets that ended in handoff_human.
func CriticalRecall(o []Outcome, idx []int) (float64, bool) {
	return share(o, idx, func(x Outcome) bool { return x.OK && x.PredAction == "handoff_human" },
		func(x Outcome) bool { return x.Critical })
}

// MacroF1 is the unweighted mean F1 over the gold classes present in the sample.
func MacroF1(o []Outcome, idx []int) (float64, bool) {
	tp, fp, fn := map[string]int{}, map[string]int{}, map[string]int{}
	for _, i := range idx {
		x := o[i]
		if x.OK && x.Pred == x.Gold {
			tp[x.Gold]++
			continue
		}
		fn[x.Gold]++
		if x.OK && x.Pred != "" {
			fp[x.Pred]++
		}
	}
	classes := map[string]bool{}
	for c := range tp {
		classes[c] = true
	}
	for c := range fn {
		classes[c] = true
	}
	if len(classes) == 0 {
		return 0, false
	}
	sum := 0.0
	for c := range classes {
		if d := 2*tp[c] + fp[c] + fn[c]; d > 0 {
			sum += 2 * float64(tp[c]) / float64(d)
		}
	}
	return sum / float64(len(classes)), true
}

// LatencyPercentile is the nearest-rank p-th percentile (0 < p <= 100) of the latency of
// tickets that got a decision.
func LatencyPercentile(p float64) Stat {
	return func(o []Outcome, idx []int) (float64, bool) {
		var v []float64
		for _, i := range idx {
			if o[i].OK {
				v = append(v, o[i].LatencyMs)
			}
		}
		if len(v) == 0 || p <= 0 || p > 100 {
			return 0, false
		}
		slices.Sort(v)
		return v[int(math.Ceil(p/100*float64(len(v))))-1], true
	}
}

// CostPer1k is the LLM cost per 1,000 answered tickets, from each answer's tokens and the
// prices. Tickets with no answer carry no tokens, so they are left out rather than
// pulling the average down.
func CostPer1k(p Prices) Stat {
	return func(o []Outcome, idx []int) (float64, bool) {
		total, n := 0.0, 0
		for _, i := range idx {
			if !o[i].OK {
				continue
			}
			n++
			c, err := CallCost(o[i].TokensIn, o[i].TokensOut, p)
			if err != nil {
				return 0, false
			}
			total += c
		}
		if n == 0 {
			return 0, false
		}
		return total / float64(n) * 1000, true
	}
}

// Interval is a value with its bootstrap confidence interval.
type Interval struct {
	Value   float64 `json:"value"`
	Lo      float64 `json:"lo"`
	Hi      float64 `json:"hi"`
	Defined bool    `json:"defined"`
}

// Bootstrap returns the statistic on all outcomes and its 95% percentile interval over
// resamples drawn with replacement. The seed makes the interval reproducible.
func Bootstrap(o []Outcome, s Stat, resamples int, seed uint64) Interval {
	v, ok := s(o, All(len(o)))
	if !ok {
		return Interval{}
	}
	r := new(splitMix64)
	*r = splitMix64(seed)
	idx := make([]int, len(o))
	var vals []float64
	for range resamples {
		for j := range idx {
			idx[j] = r.intN(len(o))
		}
		if x, ok := s(o, idx); ok {
			vals = append(vals, x)
		}
	}
	if len(vals) == 0 {
		return Interval{Value: v, Lo: v, Hi: v, Defined: true}
	}
	slices.Sort(vals)
	at := func(q float64) float64 { return vals[min(len(vals)-1, int(q*float64(len(vals))))] }
	return Interval{Value: v, Lo: at(0.025), Hi: at(0.975), Defined: true}
}

// splitMix64 is a small seeded generator for resampling. Bootstrap intervals must be
// reproducible from the seed, which a cryptographic source cannot give; nothing here
// needs unpredictability.
type splitMix64 uint64

func (s *splitMix64) next() uint64 {
	*s += 0x9e3779b97f4a7c15
	z := uint64(*s)
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// intN returns a value in [0, n) for n > 0. The modulo bias is below 2^-50 for the set
// sizes used here.
func (s *splitMix64) intN(n int) int {
	if n <= 0 {
		return 0
	}
	v := s.next() % uint64(n)
	if v > math.MaxInt {
		return 0 // unreachable: v < n
	}
	return int(v)
}
