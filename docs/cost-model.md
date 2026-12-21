# Cost model

This page sets out the business case behind the headline number. CascadeGuard sends a ticket to the LLM only when the small model is not sure. The router is worth building only if it costs clearly less than sending every ticket to the LLM, at the same error target.

> **Status:** the formulas, prices and stop rule are final. Every dollar figure that depends on measured tokens or throughput is **pending**: the project puts a number in the docs only once it comes from a run in `results/`.
> - Tokens per ticket come from the eval CLI (#21), whose LLM calls are cached.
> - The fallback rate comes from the offline spike (#79).
> - The small-model server cost comes from Phase 3.

The formulas are implemented and tested in [`go/internal/metrics/cost.go`](../go/internal/metrics/cost.go). `config.yaml` leaves `server_cost_per_1k_usd` at 0.0 until Phase 3 measures it. The break-even and savings functions refuse a zero small-model cost (`ErrCostNotSet`), so a pending value can never produce a headline number.

## Inputs

| Input | Symbol | Source | Value |
|---|---|---|---|
| Baseline LLM (Anthropic reference case) | | `config.yaml` → `llm.model` when `provider: anthropic`; the repo default is a self-hosted model at $0 (BYOK) | `claude-opus-5-5` |
| LLM input price (reference case) | `P_in` | [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing), as of 2026-12-19 | $4.00 per million tokens |
| LLM output price (reference case) | `P_out` | same | $20.00 per million tokens |
| Input tokens per ticket (prompt + redacted ticket) | `T_in` | measured on 200 Banking77 tickets (#21) | pending |
| Output tokens per ticket (JSON `{intent, action, reason}`) | `T_out` | same run | pending |
| Small-model server cost per 1,000 tickets | `C_small` | instance price per hour ÷ tickets per hour at measured throughput (Phase 3) | pending |
| Fallback rate at ε = 2% | `f` | spike (#79), then the Phase 4 router eval | pending |
| Tickets per day | `N` | deployment choice | 1k / 10k / 100k scenarios |

Prices are the standard tier: no batch discount, no fast mode, and no prompt caching. Caching the fixed prompt (the 77-intent list) would lower `C_llm`. That would make the router's saving smaller, so ignoring caching here favours the router. Once `T_in` is measured, #21 should report the cost both with and without caching.

## Formulas

Cost of one LLM call, and LLM-only cost per 1,000 tickets:

```
c_call = (T_in × P_in + T_out × P_out) / 1,000,000
C_llm  = 1,000 × c_call
```

Router cost per 1,000 tickets: every ticket goes through the small model, and a share `f` also goes to the LLM.

```
C_router = f × C_llm + C_small
```

Saving compared with LLM-only, as a share of the LLM-only cost:

```
savings = 1 − C_router / C_llm = 1 − f − C_small / C_llm
```

**Break-even fallback rate.** At this rate the router costs exactly as much as LLM-only; above it, the router costs more:

```
f* = 1 − C_small / C_llm
```

Yearly cost at `N` tickets per day: `365 × N / 1,000 × C`.

## Savings table

Let `r = C_small / C_llm`, the small model's cost as a share of the LLM's. Savings depend only on `f` and `r`:

| Fallback rate `f` | Savings |
|---|---|
| 10% | `0.90 − r` |
| 20% | `0.80 − r` |
| 30% | `0.70 − r` |
| 50% | `0.50 − r` |

Yearly savings in USD, `365 × N / 1,000 × savings × C_llm`:

| `f` | 1k tickets per day | 10k tickets per day | 100k tickets per day |
|---|---|---|---|
| 10% | pending `C_llm`, `r` | pending | pending |
| 20% | pending | pending | pending |
| 30% | pending | pending | pending |
| 50% | pending | pending | pending |

The cells are filled from `results/` once #21 and Phase 3 report `T_in`, `T_out` and `C_small`, and the row for the measured `f` is highlighted.

## Sensitivity: a cheap LLM baseline

The same formulas apply with `claude-haiku-5-5` as the baseline. As of 2026-12-19 it costs $0.10 per million input tokens and $0.50 per million output tokens, for prompts up to 100,000 tokens. That is 40 times cheaper than Opus 5.5 on both inputs and outputs.

For the same tokens, `C_llm` is 40 times smaller, so `r` is 40 times larger and `f*` drops sharply. If `r` comes close to 1 against Haiku, the router has no room to save money against that baseline. The honest claim then becomes "matches a strong model's accuracy for less than the strong model costs", not "cheaper than any LLM". The Haiku row is filled from the same measured runs.

## Stop rule

The router ships as designed only if, at ε = 2% on the Banking77 test split, **savings against the Opus 5.5 baseline are at least 30%**. That needs `f ≤ 0.70 − r`. If savings fall short:

1. Try a larger ε, stating the extra risk, and only if critical-intent recall stays at its target. Critical intents are routed by the fixed rule, never by confidence, so this rule does not change.
2. Try a better small model or more training data (Phase 3).
3. Otherwise, stop and say so in the README, with the measured numbers.

The go, adjust or stop decision is recorded in the spike results (#79) and linked from [`design.md`](design.md).
