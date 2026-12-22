# CascadeGuard: design

The design for CascadeGuard: what it does, how it is built, and how it is measured. Engineering rules for contributors are in [`CONTRIBUTING.md`](../CONTRIBUTING.md).

---

## 1. What we are building

A support-desk AI agent for a bank or fintech, and a system that cuts what it costs to run.

- **The agent:** every customer message (English, Hindi, Hinglish) gets an **intent** (one of 77 Banking77 intents) and an **action**: `answer_faq`, `ask_details` or `handoff_human`.
- **The baseline:** an LLM does every ticket. It works, but cost and latency grow with volume.
- **The product (the router):** a small multilingual model answers the tickets it is provably sure about. Only unsure tickets go to the LLM. Fraud, stolen-card and dispute tickets always go to a human by a fixed rule.
- **The proof:** one command runs every system on the same frozen test sets and prints one results table.

**Headline sentence the project must produce (fill only from measured runs):**
"I cut cost per 1,000 tickets by X% and median latency from Y ms to Z ms, with accuracy within 1 point of the LLM and no drop in critical-intent recall."

If the small model cannot hold accuracy, report that honestly with the threshold that does. Never invent numbers.

---

## 2. Design principles (rules for every phase)

1. **Safety before savings.** Critical intents are routed by a fixed rule, never by a confidence score.
2. **Rules for policy, models for language.** Redaction, critical routing and "never ask for OTP/PIN/CVV/card number" are plain, tested Rust (the `redact` and `policy` crates). ML only reads the customer's words.
3. **A stated guarantee.** The threshold comes from conformal risk control with a written target error (default 2%), stated in the README.
4. **The LLM is the teacher.** LLM labels become training data for the small model, checked against a human-labelled gold set.
5. **Honest baselines.** Always compare LLM-only, small-only, router, and a **cost-matched random mix**, with 95% bootstrap intervals, sliced by language and intent.
6. **Ship like infrastructure.** Shadow, then 5% canary, then full, with automatic rollback.
7. **Every decision is replayable.** Hash-chained audit log; a script rebuilds any past decision.
8. **Frozen test sets.** Never train on test data. Splits are frozen on day 1 and checksummed.

---

## 3. Architecture

The live system is **Rust + Go**. Python is used only offline, once, to fine-tune and calibrate the small model and export it to ONNX.

```
                     ┌──────────────────────────────────────────┐
 browser / client ─► │  Go gateway  (cmd/gateway)               │
                     │  REST API · rate limit · daily USD cap   │
                     │  LLM client · replay mode · dashboard    │
                     └───────┬──────────────────────▲───────────┘
                             │ gRPC                 │ LLM fallback
                             ▼                      │ (only when core says "unsure")
                     ┌──────────────────────────────┴───────────┐
                     │  Rust core  (crates/core-server)         │
                     │  1 Redactor   PAN · Aadhaar · card · UPI │
                     │  2 Small model  mmBERT-small via ONNX    │
                     │  3 Conformal gate  set size 1 = sure     │
                     │  4 Policy guard  critical → human        │
                     │  5 Audit log  hash-chained, SQLite       │
                     └──────────────────────────────────────────┘

 offline, once:  Python (training/) → fine-tune → temperature + conformal calibration
                 → model.onnx + tokenizer.json + threshold_vN.json → loaded by Rust core
```

**Request flow**
1. Go gateway receives the ticket, applies rate limit and spend cap.
2. Go calls Rust core `Classify` over gRPC.
3. Rust core redacts, runs the small model, builds the conformal prediction set, applies the critical rule.
4. Rust returns either a final decision (route `small` or `rule`) or `NEEDS_LLM` with the **redacted** text.
5. On `NEEDS_LLM`, Go calls the LLM (structured JSON output, fixed intent list, no tools), then calls Rust `Finalize` so the policy guard and audit log run on the LLM's answer too.
6. Rust writes the audit entry; Go returns the decision.

The LLM key lives only in the Go gateway. Raw (unredacted) text never leaves the Rust core.

Modes: `llm_only`, `small_only`, `router`, `random_mix` (cost-matched baseline), `shadow`, `replay`.

---

## 4. Tech stack

| Area | Choice | Why |
|---|---|---|
| Core service | **Rust** (stable), `tokio`, `tonic` (gRPC), `prost` | Fast, memory-safe hot path |
| Small-model inference | Rust `ort` crate (ONNX Runtime) + `tokenizers` crate, CPU | Runs mmBERT with no Python at serve time |
| Redaction | Rust `regex` + hand-written Luhn and Verhoeff checks | Replaces Presidio; tested on fake IDs |
| Conformal math | Rust, plain `f32` code, `ndarray` if needed | Small and testable |
| Audit log | Rust `rusqlite` + `sha2` + `serde_json` | Append-only hash chain |
| Gateway / API | **Go** 1.23+, `net/http` (or `chi`), `grpc-go`, `golang.org/x/time/rate` | Simple, fast network service |
| LLM client | Go, bring your own model: any OpenAI-compatible chat endpoint (Ollama, vLLM, a hosted provider) or Anthropic via `github.com/anthropics/anthropic-sdk-go`, behind one interface | Any organisation uses its own LLM; a local model costs nothing; the key stays in one place |
| Eval harness | **Go** CLI (`cmd/eval`): calls the gateway end to end, bootstrap CIs, writes Markdown + JSON | Measures the real deployed path |
| Training (offline only) | Python 3.12 with `uv`, PyTorch, `transformers`, `optimum` for ONNX export; run on Colab/Kaggle GPU | Training stays where the ML ecosystem is |
| Dashboard | TypeScript, React, Vite, served as static files by the Go gateway | |
| Contracts | `proto/cascadeguard.proto`, generated with `buf` | One source of truth for Rust and Go |
| Storage | SQLite (decisions + audit) | |
| Tests / lint | `cargo test`, `cargo clippy`, `cargo fmt`; `go test`, `golangci-lint`; `pytest` + `ruff` for training scripts | |
| CI | GitHub Actions: Rust, Go, proto lint, eval on a 500-ticket slice, `gitleaks` | |
| Deploy | Multi-stage Docker images (Rust core, Go gateway), `docker compose up` | |

---

## 5. Repo layout

```
cascadeguard/
├── docs/design.md
├── README.md
├── Makefile                    # setup, proto, data, train, export, build, eval, serve, test
├── config.yaml                 # models, prices, thresholds, caps (read by Go and Rust)
├── proto/
│   └── cascadeguard.proto      # Classify, Finalize, Health, VerifyAudit, Replay
├── policy/
│   └── policy.yaml             # intent → action, critical intents
├── crates/                     # Rust workspace
│   ├── Cargo.toml
│   ├── redact/                 # PAN, Aadhaar (Verhoeff), card (Luhn), UPI, phone
│   ├── model/                  # ort + tokenizers, temperature scaling
│   ├── conformal/              # prediction sets, risk-control threshold
│   ├── policy/                 # load policy.yaml, critical rule, reply checker
│   ├── audit/                  # hash-chained log, verify, replay
│   └── core-server/            # tonic gRPC server wiring it all
├── go/
│   ├── go.mod
│   ├── cmd/gateway/            # public HTTP API + dashboard
│   ├── cmd/eval/               # eval harness CLI
│   ├── cmd/replay/             # rebuild a past decision from the audit log
│   └── internal/
│       ├── llm/                # Provider interface, OpenAI-compatible and Anthropic impls, disk cache, cost
│       ├── limits/             # rate limit, daily USD cap
│       ├── modes/              # llm_only, router, random_mix, shadow, replay
│       ├── metrics/            # accuracy, F1, critical recall, cost, latency, bootstrap
│       └── gen/                # generated gRPC code
├── training/                   # Python, offline only
│   ├── pyproject.toml
│   ├── prepare_data.py         # download, split, freeze, SHA256 manifest
│   ├── make_hinglish.py        # LLM rewrite of 300 msgs → file for manual review
│   ├── train_small.py          # fine-tune mmBERT-small on Banking77
│   ├── calibrate.py            # temperature scaling + conformal threshold
│   └── export_onnx.py          # model.onnx + tokenizer.json; checks ONNX vs PyTorch outputs match
├── data/
│   ├── raw/                    # gitignored
│   ├── splits/                 # frozen splits + MANIFEST.json
│   └── hinglish_300.jsonl
├── models/                     # gitignored weights; threshold_vN.json committed
├── dashboard/                  # TypeScript + React + Vite
├── results/                    # committed result tables + plots
├── docker/
│   ├── core.Dockerfile
│   └── gateway.Dockerfile
├── docker-compose.yml
└── .github/workflows/ci.yml
```

---

## 6. Data

| Dataset | Use | Notes |
|---|---|---|
| `PolyAI/banking77` (HF) | Main ticket stream, training, gold test | 77 intents, 10,003 train / 3,080 test, CC BY 4.0 |
| `AmazonScience/massive` (HF), locales `hi-IN`, `ta-IN` (+ `en-US`) | Multilingual robustness test | 60 assistant intents, not banking. Evaluate the small model's language handling here with its own label space; state this limit in the README |
| `hinglish_300.jsonl` (ours) | Realistic India test | 300 Banking77 test messages rewritten by the LLM into Hindi and Hinglish, then checked line by line by me |

**Splits (frozen in Phase 1):**
- Banking77 train → 90% `train`, 10% `calib` (stratified, seed 42). Train texts that also appear in test (case and space folded) are dropped first, and the count is recorded in the manifest (#88). `calib` is used only for temperature scaling and conformal calibration.
- Banking77 test → `test` (never touched for training or calibration).
- Write `data/splits/MANIFEST.json` with row counts and SHA256 of each file. A test checks the manifest on every run.

**policy/policy.yaml** (shape):
```yaml
version: 1
actions: [answer_faq, ask_details, handoff_human]
critical_intents:        # always handoff_human, fast path
  - lost_or_stolen_card
  - compromised_card
  - card_payment_not_recognised
  - cash_withdrawal_not_recognised
  - transaction_charged_twice
  - request_refund
  - card_swallowed
  - direct_debit_payment_not_recognised
intent_actions:          # all 77 intents mapped
  activate_my_card: answer_faq
  card_arrival: answer_faq
  ...
```
Use the exact Banking77 label names from the dataset; check each critical name exists. Claude Code drafts the full mapping; I review it.

---

## 7. Components (contracts)

**proto/cascadeguard.proto** (shape)
```proto
service Core {
  rpc Classify(Ticket) returns (CoreResult);      // redact + small model + gate + rule
  rpc Finalize(LlmAnswer) returns (Decision);     // policy guard + audit on LLM answer
  rpc Health(Empty) returns (HealthStatus);
  rpc VerifyAudit(Empty) returns (AuditStatus);
}
message Ticket   { string ticket_id = 1; string text = 2; string mode = 3; }
message CoreResult {
  oneof result { Decision decision = 1; NeedsLlm needs_llm = 2; }
}
message NeedsLlm { string ticket_id = 1; string redacted_text = 2;
                   repeated string pred_set = 3; float confidence = 4; }
message LlmAnswer { string ticket_id = 1; string intent = 2; string action = 3;
                    string reason = 4; int32 tokens_in = 5; int32 tokens_out = 6;
                    float latency_ms = 7; bool valid = 8; }
message Decision {
  string ticket_id = 1; string intent = 2;
  string action = 3;          // answer_faq | ask_details | handoff_human
  string route = 4;           // small | llm | rule
  string reason = 5; float confidence = 6; repeated string pred_set = 7;
  string model_version = 8; string threshold_version = 9;
  float latency_ms = 10; double cost_usd = 11;
  int32 tokens_in = 12; int32 tokens_out = 13;
}
```

**Rust `redact` crate:** `fn redact(text: &str) -> (String, Vec<Entity>)`. Decimal digits from Indic, other Asian, full-width and mathematical scripts are read as ASCII first; entity ranges point into the original text. Patterns: PAN `[A-Z]{5}[0-9]{4}[A-Z]`; Aadhaar 12 digits with Verhoeff check; card 13–19 digits (spaces, dashes or dots allowed) with Luhn check; UPI `[\w.\-]+@[a-z]+`; Indian phone `((\+?91|0)[\s-]?)?[6-9]\d{9}`; IFSC `[A-Z]{4}0[A-Z0-9]{6}`; bank account 9–18 digits (spaces or dashes allowed) within 20 characters after `a/c`, `account` or `acct`, or near an IFSC; OTP, CVV and PIN 3–8 digits (spaces or dashes allowed) within 12 characters before or after `otp`, `one time password`, `verification`/`security`/`otp code`, `cvv`, `cvc`, `pin` or `mpin`, never across a clause break, placeholder or currency sign, and not for `pin code` (#80). Replace with `<PAN>`, `<AADHAAR>`, `<CARD>`, `<UPI>`, `<PHONE>`, `<IFSC>`, `<ACCOUNT>`, `<OTP>`, `<CVV>`, `<PIN>`. Unit tests with fake valid and invalid examples, including false positives (order numbers, amounts).

**Rust `model` crate:** load `model.onnx` and `tokenizer.json` with `ort` and `tokenizers`; return logits; divide by temperature `T` from `threshold_vN.json`; softmax. Session created once and shared. Report p50/p95 inference time in a bench (`cargo bench` or a simple timing test).

**Rust `conformal` crate:**
- Calibration happens offline in Python (`calibrate.py`) and is saved to `models/threshold_vN.json`: `{T, q_hat or lambda, alpha or target_error, n_calib, date, git_sha}`.
- Rust only applies it: prediction set = `{y : 1 - p(y) <= q_hat}`; `sure = set.len() == 1`.
- Keep a Python reference implementation and a shared test file of (probs → expected set) so Rust and Python must agree.

**Rust `policy` crate:** load `policy.yaml` with `serde_yaml`; `is_critical(intent)`; `action_for(intent)`; `check_reply(text) -> Result<(), Violation>` that blocks OTP / PIN / CVV / password / full card number requests.

**Rust core order of operations (Classify):**
1. Redact.
2. Small model → calibrated probs → prediction set.
3. If top intent is critical or any critical intent is in the set → `handoff_human`, route `rule`, audit, return Decision.
4. If mode is `small_only` or set size is 1 → small model's intent, route `small`, audit, return Decision.
5. Else → return `NeedsLlm` with redacted text.

**Finalize:** if the LLM answer is invalid or its intent is not in the list → `handoff_human`; if critical → `handoff_human`; else map with policy; audit; return Decision.

**Rust `audit` crate:** row = `{seq, ts, ticket_pseudo_id, redacted_text_sha256, decision_json, prev_hash, hash}` with `hash = sha256(prev_hash || canonical_json(row_without_hash))`. The redacted text is stored only as its SHA-256; SQLite triggers reject `UPDATE` and `DELETE`. `verify_chain()` reports the first broken row (#17). `replay(seq)` re-runs a decision with the stored model and threshold versions and compares; it needs the redacted text kept somewhere, which #33 decides.

**Go `internal/llm`:** `type Provider interface { Classify(ctx, redactedText string) (LlmAnswer, error) }`. Two implementations, picked by `llm.provider`: any OpenAI-compatible chat endpoint (Ollama, vLLM, hosted), and Anthropic with the official Go SDK; prompt lists the 77 intents and asks for JSON `{intent, action, reason}`; validate against the fixed list. Disk cache keyed by sha256(provider, base_url and model + prompt_version + prompt fingerprint + redacted text) so evals cost money once. Cost = tokens × prices from `config.yaml`.

**Go `internal/modes`:** `random_mix` sends a random share p of tickets to the LLM, where p = the router's measured fallback rate; the rest use the small model's top-1. `shadow` runs the router but returns the LLM's answer, logging both.

**Go gateway HTTP API:** `POST /v1/classify?mode=router` → Decision JSON. `GET /health` (also checks Rust core). `GET /metrics` (counts, fallback rate, cost per mode). `GET /v1/replay/stream` (server-sent events for the dashboard). Rate limit per IP and daily USD cap from `config.yaml`; when the cap is hit, live mode serves replay.

---

## 8. Evals

`make eval` runs the Go eval CLI (`go run ./go/cmd/eval`) against the running gateway for `llm_only`, `small_only` (mmBERT and Laya), `router`, `random_mix` on: Banking77 `test`, `hinglish_300`, MASSIVE `hi-IN`/`ta-IN` (small-model language check). Writes `results/YYYY-MM-DD_<sha>.md` and `.json`. The sweep plot is drawn by a small Python script in `training/plot_sweep.py` from that JSON (or with `gonum/plot` in Go).

Metrics per system per test set, with 95% paired bootstrap CIs (1,000 resamples):
- intent accuracy, macro-F1
- action accuracy (vs policy)
- **critical-intent recall** (share of critical tickets ending in `handoff_human`)
- cost per 1,000 tickets (real tokens × prices in config + fixed small-model server cost per 1,000)
- p50 / p95 latency
- fallback rate
- empirical error on small-routed tickets (must be ≤ ε)
- slices: by language, by intent group

**Merge gates (CI fails if broken):**
1. Router accuracy within 1 point of LLM-only on every test set.
2. Critical recall ≥ LLM-only (target 100%).
3. Cost per 1,000 does not rise vs last committed result.
4. Router beats `random_mix` at the same cost, or the README says so plainly.

**Threshold sweep:** recalibrate offline for ε from 0.005 to 0.10, run each through the Rust core, (and a raw max-prob sweep 0.5–0.99 for comparison) → plot accuracy vs cost per 1,000 → `results/sweep.png`. Pick the cheapest point that passes all gates.

**Failure analysis:** after Phase 3, sample 50 router errors, group them (ambiguous wording, code-mixed, two intents in one message, label noise), fix the biggest group, write `results/failure_analysis.md`.

---

## 9. Build phases

Stop after each phase, show the checks, wait for my review.

**Phase 0 — Scaffold**
- Rust workspace with the 6 crates (empty but compiling), Go module with `cmd/gateway`, `cmd/eval`, `training/` uv project, `proto/` with `buf` config, Makefile, `config.yaml`, `.env.example` (the key variable, if any), `.gitignore`.
- CI: `cargo fmt --check`, `cargo clippy -D warnings`, `cargo test`, `go vet`, `golangci-lint`, `go test`, `buf lint`, `ruff`, `pytest`, `gitleaks`.
- Check: `make test` passes locally; CI green.

**Phase 1 — Data, policy, redaction**
- `training/prepare_data.py`: download, split, freeze, MANIFEST.json.
- Draft `policy.yaml` with all 77 intents; a test checks every Banking77 label is present.
- Rust `redact` and `policy` crates with tests (Luhn, Verhoeff, false positives, reply checker).
- Check: all tests pass; manifest check passes.

**Phase 2 — Go gateway + LLM baseline (week 1)**
- Proto file and generated code for Rust and Go.
- Rust `core-server` with `Classify` stub that only redacts and returns `NeedsLlm`; `Finalize`; `audit` crate with `verify_chain`. Built in #18: `Finalize` accepts only tickets the core sent to the LLM, once per `Classify`, within 10 minutes; the policy (not the LLM) picks the action, critical intents go to a human by rule, and an invalid or unknown answer goes to a human. A pending ticket is never replaced (the same text is a retry; different text is refused), and a failed audit write returns `Unavailable` and keeps the ticket for a retry. The audit row's ticket ID is `HMAC-SHA256(CG_AUDIT_ID_KEY, ticket_id)`. The listener is loopback by default and has no TLS or caller authentication yet (#36, #37).
- Go gateway: `/v1/classify?mode=llm_only`, `/health`, LLM client with cache and cost.
- Go eval CLI v1: accuracy, macro-F1, action accuracy, critical recall, cost per 1,000, p50/p95 on Banking77 test.
- Check: first results table committed for LLM only; audit chain verifies.

**Phase 3 — Small model (week 2)**
- Offline spike (#79) gave a provisional **go**: see [`results/spike_fallback_2026-12-19.md`](../results/spike_fallback_2026-12-19.md) for the fallback rate at each ε and the stop-rule check against [`cost-model.md`](cost-model.md).
- `training/train_small.py` (Colab/Kaggle steps printed), `calibrate.py`, `export_onnx.py` with an output-match check (max abs diff on 100 samples).
- Rust `model` crate: ONNX inference + temperature; parity test against Python outputs on the same 100 samples.
- `make_hinglish.py` → `hinglish_300_draft.jsonl` for my manual review.
- Check: `small_only` results table; ECE before/after temperature; Rust inference latency reported.

**Phase 4 — Router and headline number (week 3)**
- Rust `conformal` crate + shared test vectors with Python; full `Classify` logic.
- Go modes: `router`, `random_mix`, `shadow`.
- Threshold sweep + plot, merge gates in the Go eval CLI, CI eval on a fixed 500-ticket slice using cached LLM answers.
- `cmd/replay`; failure analysis write-up.
- Check: gates pass or failures are explained; headline sentence filled from `results/`.

**Phase 5 — Dashboard and deploy (week 4)**
- TypeScript dashboard: live ticket feed, two cost meters (LLM-only vs router), latency, fallback rate, critical-recall tile, mode toggle, "Type your own ticket" box, "You're chatting with an AI assistant" notice, "Talk to a person" button.
- Replay by default (zero spend); live mode behind rate limit and daily cap.
- Multi-stage Dockerfiles for Rust core and Go gateway; `docker compose up`.
- Check: `docker compose up` works on a clean machine; replay works with no API key.

**Phase 6 — Story**
- README, demo GIF placeholder, `docs/compliance.md` (RBI FREE-AI mapping, DPDP purpose line, breach runbook), `docs/case_study.md`, and a short "Why Rust and Go" note with measured numbers (e.g. Rust core p50 latency and memory vs a Python prototype, if you built one).

**Week-5 extras (optional):** online cascade learning (retrain on LLM-labelled escalations, keep a random LLM audit share), shadow → 5% canary with automatic rollback in the Go gateway, drift checks (fallback rate, coverage, language mix).

---

## 10. Fintech and compliance features

- Critical intents always `handoff_human`, with a reply that tells the customer how to block the card.
- Outgoing-reply checker blocks any text asking for OTP, PIN, CVV, password or full card number (regex + tests).
- Redaction (Rust) before the LLM **and** before logs; card numbers never stored; raw text never leaves the Rust core.
- Retention: raw text not stored; only redacted text and hashes.
- RBI FREE-AI (Aug 2025): human override (handoff), AI disclosure line, "talk to a person" button, audit log.
- DPDP Rules 2025: purpose line in a consent notice, one-page breach runbook in `docs/`.
- Prompt injection: LLM sees redacted text only, has no tools, must return an intent from the fixed list; anything else → human.
- State in README: portfolio design, not legal advice.

---

## 11. Config (`config.yaml` shape)

```yaml
llm:
  provider: openai_compatible    # or anthropic
  base_url: http://127.0.0.1:11434/v1   # https, or http on loopback only
  api_key_env: ""                # name of the env var holding the key; empty sends none
  model: "<set me>"              # the big model used as baseline
  price_per_mtok_in: 0.0         # 0 for self-hosted; else from the provider pricing page on the day
  price_per_mtok_out: 0.0
  prompt_version: v1
small_model:
  name: jhu-clsp/mmBERT-small
  checkpoint: models/mmbert_banking77_v1
  server_cost_per_1k_usd: 0.0    # fixed CPU server cost, estimated
router:
  target_error: 0.02
  threshold_file: models/threshold_v1.json
serving:
  default_mode: replay
  daily_usd_cap: 1.0
  per_ip_per_min: 10
```

---

## 12. README order

1. One line + headline sentence with real numbers.
2. 20-second GIF of the cost meter dropping; links to live demo and 2-minute video.
3. Results table (from `results/`, with date and commit).
4. Architecture diagram.
5. "What broke and how I fixed it" (failure analysis + threshold choice).
6. Run it yourself: `docker compose up`, `make eval`.
7. Limits and next steps (e.g. MASSIVE intents are assistant tasks, not banking; Hinglish set is LLM-rewritten then human-checked).

---

## 13. References

- FrugalGPT (LLM cascades): https://arxiv.org/abs/2305.05176
- Online Cascade Learning (ICML 2024): https://arxiv.org/html/2402.04513v3
- CP-Router (conformal routing): https://arxiv.org/html/2505.19970v1
- Conformal Risk Control: https://arxiv.org/abs/2208.02814
- RouteNLP (closed loop, Banking77): https://arxiv.org/pdf/2604.23577
- RouteLLM: https://arxiv.org/abs/2406.18665v4
- Smart Model Routing (random-mix baseline): https://arxiv.org/pdf/2611.15911
- mmBERT: https://huggingface.co/blog/mmbert
- Laya: https://github.com/NandhaKishorM/laya
- ONNX Runtime Rust bindings (ort): https://ort.pyke.io/
- Hugging Face tokenizers (Rust): https://github.com/huggingface/tokenizers
- Anthropic Go SDK: https://github.com/anthropics/anthropic-sdk-go
- OpenAI chat completions (structured outputs): https://platform.openai.com/docs/api-reference/chat
- Ollama OpenAI compatibility: https://docs.ollama.com/api/openai-compatibility
- Banking77: https://huggingface.co/datasets/PolyAI/banking77
- MASSIVE: https://huggingface.co/datasets/AmazonScience/massive
- RBI FREE-AI report: https://rbi.org.in/Scripts/PublicationReportDetails.aspx?ID=1306
- DPDP Rules 2025: https://pib.gov.in/PressReleasePage.aspx?PRID=2190655
- Canary releases (Google SRE): https://sre.google/workbook/canarying-releases/
