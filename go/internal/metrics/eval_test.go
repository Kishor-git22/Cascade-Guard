package metrics

import (
	"math"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

var sample = []Outcome{
	{Gold: "a", Pred: "a", GoldAction: "answer_faq", PredAction: "answer_faq", LatencyMs: 10, OK: true, TokensIn: 1000, TokensOut: 100},
	{Gold: "a", Pred: "b", GoldAction: "answer_faq", PredAction: "ask_details", LatencyMs: 20, OK: true, TokensIn: 1000, TokensOut: 100},
	{Gold: "b", Pred: "b", GoldAction: "ask_details", PredAction: "ask_details", LatencyMs: 30, OK: true, TokensIn: 1000, TokensOut: 100},
	{Gold: "c", Pred: "c", GoldAction: "handoff_human", PredAction: "handoff_human", Critical: true, LatencyMs: 40, OK: true, TokensIn: 1000, TokensOut: 100},
	{Gold: "c", GoldAction: "handoff_human", Critical: true}, // no decision came back
}

func TestScores(t *testing.T) {
	all := All(len(sample))
	cases := map[string]struct {
		s    Stat
		want float64
	}{
		"accuracy":        {Accuracy, 3.0 / 5},
		"action accuracy": {ActionAccuracy, 3.0 / 5},
		"critical recall": {CriticalRecall, 1.0 / 2},
		// a: P=1 R=1/2 F1=2/3; b: P=1/2 R=1 F1=2/3; c: P=1 R=1/2 F1=2/3
		"macro f1": {MacroF1, 2.0 / 3},
		"p50":      {LatencyPercentile(50), 20},
		"p95":      {LatencyPercentile(95), 40},
		// 1000 × 4/1e6 + 100 × 20/1e6 = 0.006 an answered ticket; the failed one is left out.
		"cost per 1k": {CostPer1k(Prices{InPerMTok: 4, OutPerMTok: 20}), 6},
	}
	for name, c := range cases {
		got, ok := c.s(sample, all)
		if !ok || !near(got, c.want) {
			t.Errorf("%s = %v (ok=%v), want %v", name, got, ok, c.want)
		}
	}
}

func TestUndefinedScores(t *testing.T) {
	noCritical := sample[:3]
	if _, ok := CriticalRecall(noCritical, All(3)); ok {
		t.Error("critical recall defined without critical tickets")
	}
	for name, s := range map[string]Stat{"accuracy": Accuracy, "macro f1": MacroF1, "p50": LatencyPercentile(50), "cost": CostPer1k(Prices{})} {
		if _, ok := s(nil, nil); ok {
			t.Errorf("%s defined on an empty set", name)
		}
	}
	if _, ok := LatencyPercentile(0)(sample, All(5)); ok {
		t.Error("p0 accepted")
	}
	if b := Bootstrap(noCritical, CriticalRecall, 100, 1); b.Defined {
		t.Errorf("bootstrap of an undefined score: %+v", b)
	}
}

func TestBootstrapIsReproducibleAndBracketsTheValue(t *testing.T) {
	var o []Outcome
	for i := range 400 {
		o = append(o, Outcome{Gold: "x", Pred: map[bool]string{true: "x", false: "y"}[i%4 != 0], OK: true})
	}
	a := Bootstrap(o, Accuracy, 1000, 42)
	b := Bootstrap(o, Accuracy, 1000, 42)
	if a != b {
		t.Fatalf("same seed, different intervals: %+v vs %+v", a, b)
	}
	if !a.Defined || !near(a.Value, 0.75) || a.Lo >= a.Value || a.Hi <= a.Value {
		t.Fatalf("interval %+v does not bracket 0.75", a)
	}
	// Binomial standard error sqrt(.75*.25/400) ≈ 0.0217, so the 95% half-width is ≈ 0.042.
	if w := a.Hi - a.Lo; w < 0.06 || w > 0.11 {
		t.Fatalf("interval width %v outside the expected range", w)
	}
	if c := Bootstrap(o, Accuracy, 1000, 7); c == a {
		t.Fatal("seed had no effect")
	}
}
