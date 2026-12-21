# Threat model

This is the threat model for CascadeGuard, a conformal LLM cascade for a fintech support desk ([design](design.md)). It uses STRIDE for each trust boundary. Each threat lists its mitigation and the proof: a test or CI check that exists today, or the open issue that will add it. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

It is a living document. When a planned mitigation lands, replace its issue number with the test that proves it.

STRIDE: **S**poofing, **T**ampering, **R**epudiation, **I**nformation disclosure, **D**enial of service, **E**levation of privilege.

## Data flow and trust boundaries

```mermaid
flowchart LR
  C[Client / dashboard] -->|B1: HTTP, untrusted text| G[Go gateway]
  G -->|B2: gRPC, raw ticket text| R[Rust core<br/>redact · model · conformal · policy]
  R -->|redacted text only| G
  G -->|B3: HTTPS, redacted text| L[LLM API]
  L -->|untrusted answer| G
  G -->|Finalize| R
  R -->|B4| A[(Audit DB<br/>hash chain)]
  R -->|B5: read at start| M[/model.onnx, tokenizer,<br/>threshold_vN.json, policy.yaml/]
  CI[B6: GitHub Actions, dependencies] -.builds.-> G & R & M
```

| Boundary | What crosses it | Trust |
|---|---|---|
| B1 client → gateway | ticket text, mode | Untrusted input |
| B2 gateway ↔ core | raw text in, decisions and redacted text out | Internal. Raw text never leaves the core. |
| B3 gateway ↔ LLM | redacted text out, JSON answer in | The LLM's answer is untrusted |
| B4 core → audit DB | decisions, hashes | Must be tamper-evident |
| B5 files → core | model, thresholds, policy | Must be the reviewed versions |
| B6 supply chain | crates, modules, wheels, Actions | Third-party code |

**Status:** ✅ = tested today, 🔜 = planned, with the issue that will add it.

## B1: client → gateway

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| D | Cost denial of service: floods of tickets exhaust the LLM budget | Per-client rate limit and a daily USD spend cap; every LLM call is cached on disk, keyed by model, prompt version and redacted text | ✅ #19 `go/internal/llm/cache_test.go::TestCacheHitSkipsTheNetwork`, `TestInvalidAnswersAreCached`; ✅ #20 per-IP token bucket from the connection address, not `X-Forwarded-For`, with a bounded IP table (`go/cmd/gateway/server_test.go::TestRateLimitIs429PerIP`, `TestForwardedHeaderIsNotTrusted`, `go/internal/limits/rate_test.go::TestIPTableIsBounded`); the daily USD cap reserves each call's worst-case cost first, so a burst cannot overshoot it; the reservation is made before the cache lookup, so near the cap even a cached answer is refused (the safe side) (`TestCapHitIs503AndStopsLLMCalls`, `budget_test.go::TestConcurrentReservationsNeverOvershoot`); identical calls in flight are paid once (`cache_test.go::TestConcurrentIdenticalCallsPayOnce`) |
| D | Huge or crafted input slows redaction (ReDoS, quadratic scans) | The `regex` crate runs in linear time; overlap resolution is O(n log n) | ✅ `crates/redact/tests/props.rs::many_matches_run_in_linear_time`, `keyword_secrets_and_indic_digits_run_in_linear_time`; ✅ nightly fuzzing (`crates/redact/fuzz`, `.github/workflows/fuzz.yml`) |
| D | Oversized or malformed requests tie up the gateway | 32 KiB body cap, 16 KiB text cap (the core's limit), strict JSON with no unknown fields, raw body checked as UTF-8; server read, write and header timeouts are set | ✅ #20 `go/cmd/gateway/server_test.go::TestBadRequestsAre400`, `main_test.go::TestServeStopsWhenContextEnds` |
| S | Callers impersonate the dashboard or skip the gateway | The core listens only to the gateway; replay by default, live mode behind caps | 🔜 #36, #37 |
| I | Error messages echo the customer's text | Errors carry kinds, never text | ✅ `crates/policy/src/lib.rs::violation_message_never_contains_reply_text`; ✅ #20 the gateway answers with fixed error codes and never logs the text or the client IP (`TestClassifyReturnsTheDecision`, `TestCoreErrorIs502AndLLMErrorIsAHandoff`) |

## B2: gateway ↔ Rust core

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| I | PII and secrets (card, Aadhaar, PAN, UPI, phone, bank account, IFSC, OTP, CVV, PIN) reach the LLM, logs, traces or metric labels, including when written in Indic or full-width digits | Redaction in Rust before anything leaves the core. Digits from Indic and full-width scripts are read as ASCII first, with ranges mapped back to the original text. Card and Aadhaar numbers are checked with Luhn and Verhoeff; OTP, CVV, PIN and account numbers need a keyword (or an IFSC) nearby. Entities keep only a kind and a byte range, never the value. | ✅ `crates/redact/src/lib.rs` unit tests (for example `redacts_valid_cards_in_all_formats`, `issue_80_probe_rows_are_redacted`, `secret_keywords_and_hinglish`, `accounts_need_a_keyword_or_ifsc`, `indic_digit_ranges_point_into_the_original_text`). ✅ `props.rs::luhn_valid_cards_are_always_removed`, `verhoeff_valid_aadhaar_is_always_removed`, `valid_card_followed_by_any_text_is_removed`, `indic_digits_redact_like_ascii`. ✅ #18 `crates/core-server/tests/grpc.rs::no_raw_text_leaves_the_core` (responses, error messages and the audit DB file hold no raw identifier); 🔜 #44 (no PII in telemetry) |
| T | Redaction fails silently (for example, a pattern fails to build) | Fails closed: the whole text becomes `<REDACTED>` | ✅ the `REDACTED_ALL` path in `crates/redact/src/lib.rs`; ✅ `props.rs::no_valid_identifier_survives_in_a_message`, `text_without_identifiers_is_unchanged` |
| D | Input that panics the core | No `unwrap`/`expect` in library code (clippy deny); property test on arbitrary input | ✅ `props.rs::never_panics`; ✅ clippy `unwrap_used`/`expect_used` = deny in CI stage 2 |

## B3: gateway ↔ LLM

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| D | An eval run spends far more than intended | A run of more than 200 tickets refuses to start without `-approve-usd` at or above the printed estimate (a model priced at 0 has a $0 estimate; prices must be 0 or more and finite, so a paid model must be priced honestly in config.yaml); `-estimate` calls nothing; the gateway's daily cap still applies and stops the run | ✅ #21 `go/cmd/eval/main_test.go::TestLargeRunsNeedAnApprovedBudget`, `TestEstimateMakesNoCalls`, `TestCapStopsTheRun`; ✅ #100 `TestFreeModelNeedsNoApproval`, `TestBadPricesAreRefused` |
| E | Whoever runs the gateway raises the daily cap without limit | `serving.daily_usd_cap` and `CG_DAILY_USD_CAP` are operator-controlled but must be above 0 and at most $100; anything else stops startup | ✅ #21 `go/cmd/gateway/config_test.go::TestEnvironmentOverrides`, `TestBadConfigIsRefused` |
| E/T | Prompt injection in ticket text tries to change the intent or the action | The LLM sees redacted text only and has no tools. Its answer must be an intent from the fixed list, or the ticket goes to a human. Critical intents go to `handoff_human` by a fixed rule, never by a score. | ✅ `crates/policy/src/lib.rs::every_critical_intent_is_critical_and_hands_off`, `rejects_invalid_policies`; ✅ `training/tests/test_policy.py`; ✅ #18 `Finalize` takes the action from the policy, never the LLM, drops the LLM's free-text reason, and only accepts tickets the core is waiting on, once: `guard_uses_the_policy_action_not_the_llm_action`, `every_critical_intent_goes_to_a_human_by_rule`, `invalid_answers_go_to_a_human`, `grpc.rs::finalize_needs_a_pending_ticket_and_works_once`; 🔜 #29 |
| T | The LLM returns an intent or action outside the fixed lists, or extra fields | A JSON schema limits the reply, and the Go client checks it again: unknown fields, unknown intents or actions, and over-long reasons make the answer invalid, which the core hands to a human | ✅ #19 `TestInvalidRepliesAreNotValid`; ✅ #18 `invalid_llm_answer_goes_to_a_human` |
| I | The LLM cache leaks ticket text | Cache files hold only the answer, never the text, in a 0700 directory with 0600 files written atomically | ✅ #19 `TestCacheFilesArePrivateAndHoldNoText` |
| I | The LLM's reply asks the customer for an OTP, PIN, CVV, password or card number, or contains a card number | The `check_reply` guard blocks these before anything is sent | ✅ `crates/policy/src/lib.rs::blocks_requests_for_secrets`, `blocks_full_card_number_in_reply`, `allows_safe_replies`; ✅ #18 `Finalize` runs `check_reply` on the LLM's reason and hands off on a violation (`unsafe_llm_reason_goes_to_a_human`); the contract has no reply text yet, so replies are checked where they are written |
| I | API key leaks (logs, repo, other processes) | Read from the environment only (the variable `llm.api_key_env` names; `ANTHROPIC_API_KEY` by default for Anthropic), and only in the Go gateway; never committed. Errors carry the status code only, never the key or the reply body. Accepted risk: the HTTP client honours `HTTPS_PROXY`, which some organisations need, so whoever sets it sees the redacted tickets and the key; it is operator-controlled like `base_url` | ✅ gitleaks and Semgrep `p/secrets` in CI stage 3; ✅ `.env` is gitignored; ✅ #19 the client ignores other environment defaults that could redirect it, and keeps the key out of errors (`go/internal/llm/anthropic_test.go::TestKeyComesOnlyFromTheEnvironment`, `TestAPIErrorsAreReturnedWithoutTheKey`); ✅ #100 `openai_test.go::TestOpenAIRequestCarriesSchemaTextAndKey`, `TestOpenAINoKeyEnvSendsNoKey`, `TestOpenAINamedKeyMustBeSet`, `TestOpenAIRetriesThenFailsWithoutLeaks` |
| I/S | A configured LLM endpoint sends redacted tickets or the key somewhere unintended (plain HTTP, a redirect, credentials in the URL) | `llm.base_url` is operator config, not request input. It must be https, or http on loopback only; userinfo, query and fragment are refused; redirects are never followed; replies are capped at 1 MiB. Accepted risk: https to any host, private addresses included, is allowed, because only the operator sets it | ✅ #100 `openai_test.go::TestBaseURLRules`, `TestOpenAIRedirectsAreNotFollowed`, `TestOpenAIOversizedReplyIsRefused` |
| T/I | Answers cached for one endpoint are replayed for another that serves a model of the same name, so results are wrong | The cache key includes the provider and `base_url` (never the key) | ✅ #100 `cache_test.go::TestCacheIdentitySeparatesEndpoints` |
| D | A paid remote model is configured at price 0, so the eval guard and the daily cap count nothing | Prices of 0 are accepted only for an OpenAI-compatible endpoint on loopback; anything remote must be priced | ✅ #100 `config_test.go::TestSelfHostedProviderLoads`, `TestBadConfigIsRefused`; `main_test.go::TestBadPricesAreRefused`; a priced reply without positive token counts is an error, so the gateway charges the full hold (`openai_test.go::TestPricedReplyWithoutUsageIsAnError`) |
| D | The LLM is slow or down | Timeouts; a ticket goes to a human when no valid answer arrives | ✅ #19 30 s per-attempt timeout, 2 retries, 1,024 output tokens; a refusal, a cut-off or an off-list reply is `Valid=false` (`TestInvalidRepliesAreNotValid`); ✅ #20 an LLM error is finalized as an invalid answer, so the core hands the ticket to a human and audits it (`TestCoreErrorIs502AndLLMErrorIsAHandoff`) |

## B4: core → audit DB

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| T/R | Audit records are edited, deleted or reordered | A hash chain over every decision, checked by `verify_chain` and the `VerifyAudit` RPC (#18, `grpc.rs::classify_then_finalize_is_audited`); SQLite triggers also reject `UPDATE` and `DELETE` | ✅ #17 `tampering_with_any_field_is_detected`, `deleting_a_middle_row_is_detected`, `swapping_two_rows_is_detected`, `any_single_edit_is_detected`, `triggers_reject_update_and_delete` |
| T/R | The newest records are deleted, or the whole DB is replaced (a hash chain alone cannot see this) | The chain head (latest hash and row count) is anchored in a separate append-only checkpoint that `verify_chain` checks | 🔜 #71 |
| I | Raw text stored in the audit log | The audit row holds only the SHA-256 of the redacted text, never the text. The decision and ticket ID are stored as given, so the caller must keep text out of the decision and pass a pseudonymous ID | ✅ #17 `text_is_stored_only_as_a_hash`; ✅ #18 the core builds the decision from fixed fields and reason codes and stores a keyed HMAC of the ticket ID (`grpc.rs::no_raw_text_leaves_the_core`, `pseudo_id_is_a_short_keyed_hash`) |
| R | A decision can't be explained later | Each decision records the model and threshold versions; `cmd/replay` rebuilds it | 🔜 #33 |

## B5: model, threshold and policy files → core

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| T | The data splits are swapped or edited, or the test split leaks into training | `MANIFEST.json` pins the SHA-256 and row count of every split; the splits share no rows | ✅ `training/tests/test_manifest.py::test_file_hash_matches_manifest`, `test_no_row_in_two_splits`, `test_manifest_pins_dataset` |
| T | The raw dataset is tampered with during download | Pinned dataset revision; SHA-256 checked before any write; 50 MB cap | ✅ `training/tests/test_prepare_data.py::test_download_rejects_tampered_file_and_writes_nothing`, `test_download_rejects_oversized_body_and_writes_nothing` |
| T | `policy.yaml` is edited to send a critical intent to the LLM or an FAQ | Fail-closed loading: a critical intent must map to `handoff_human`; unknown fields, unknown actions and duplicate keys are rejected | ✅ `crates/policy/src/lib.rs::rejects_invalid_policies`; ✅ `training/tests/test_policy.py` |
| T | `model.onnx` or `threshold_vN.json` is swapped | Version and hash checked at load; ONNX output matched against PyTorch; Rust and Python agree on shared test vectors | 🔜 #23, #24, #25, #28 |

## B6: supply chain and CI/CD

| STRIDE | Threat | Mitigation | Proof |
|---|---|---|---|
| T/E | A compromised or moved GitHub Action | Every action is pinned to a commit SHA; `permissions: {}` by default; no stored checkout credentials; no self-hosted runners | ✅ `.github/scripts/test_workflows.py`; ✅ zizmor and actionlint in CI stage 2; ✅ OpenSSF Scorecard (weekly) |
| T | A vulnerable or malicious dependency | cargo-deny, govulncheck, pip-audit (allow-list entries expire after at most 30 days); Dependabot with a 7-day cooldown; uv `exclude-newer` | ✅ CI stage 3; ✅ `.github/scripts/test_check_audit.py` |
| T | Code merged without review or checks | The "main merge rules" ruleset: 1 approval, CI status, pr-title and the SonarCloud gate, conversations resolved, no force-push | ✅ `.github/rulesets/main-merge-rules.json`, checked by `test_workflows.py::test_ruleset_requires_review_and_ci_status` |
| E | Prompt injection against the Claude PR reviewer (it approves PRs) | Same-repo PRs only, no comment triggers, an allow-list of commands, PR text treated as data; the action refuses a workflow file that differs from `main` | ✅ `test_workflows.py::test_claude_review_has_no_comment_trigger_and_skips_forks` |
| I | Secrets in the repo | gitleaks on every PR's commits; Semgrep `p/secrets`; SonarCloud through OIDC, so no stored token | ✅ CI stage 3 |
| T | Release artifacts are tampered with | SBOM, image scanning and signed releases | 🔜 #47 |

## Residual risks

- **The reply checker is keyword-based.** It can miss creative wording, and it allows a clause that contains a negation word: "no problem just send your OTP" passes, while "No problem, send your OTP" is blocked. It is one layer. The fixed critical rule and human handoff protect critical intents only, so for non-critical tickets this gap stays open until the negation fix in #72.
- **Redaction is pattern- and keyword-based.** It covers the patterns in the design (§7), in ASCII, Indic and full-width digits. It does not catch:
  - an OTP, CVV, PIN or account number with no keyword nearby (`482913 is the number`), or further from it than the pattern allows (12 characters for secrets, 20 for accounts, or across a comma or full stop);
  - numbers written out in words (`four eight two nine`);
  - digit scripts outside its table.

  Email addresses are not a separate kind: their local part is over-redacted as UPI. Keyword matches can over-redact a nearby number (`otp hai 4829 rupees`). Over-redaction is the accepted trade-off; `pin code` and bare `code` are excluded because they are usually not secrets.
- **Audit tail truncation:** until #71 anchors the chain head outside the DB, deleting the newest audit rows (or the whole DB) is not detected. The chain hash is not keyed, so anyone who can write the DB file can also rebuild the whole chain; the external anchor in #71 closes this too, provided whoever can write the DB cannot also rewrite the anchor. The text hash is unsalted, so someone with the DB can confirm a guess at a short redacted message by hashing it; the text is already redacted, and a keyed hash can replace it if that matters.
- **The core's gRPC port is unauthenticated and unencrypted.** It listens on loopback by default, and anything that can reach the port can call it. mTLS or a Unix socket comes with #36 and #37. Pending tickets live in memory, so a restart drops them, and their `Finalize` calls then fail with `NotFound` (the gateway hands those tickets to a human, #20). A non-loopback address is refused unless `CG_CORE_ALLOW_REMOTE=1` (`only_loopback_is_allowed_by_default`), and the audit file is forced to mode 0600 (`audit_file_is_made_owner_only`). `VerifyAudit` scans the whole chain while holding the audit lock, so repeated calls slow `Finalize`; a separate read connection comes with the auth work. A ticket ID can be classified and finalized again after it has been finalized, which adds a second audit row for the same pseudonym. The audit ID is `HMAC-SHA256(CG_AUDIT_ID_KEY, ticket_id)`, so it cannot be reversed without the key; whoever holds the key can still link rows to ticket IDs. `Finalize` finishes its audit write even if the request is cancelled or times out (`a_cancelled_finalize_still_completes_its_audit_write`), so the log and the pending table stay consistent; the caller then has no decision and a retry gets `NotFound`, so the gateway hands the ticket to a human (#20).
- **Admin bypass of the merge rules** exists for emergencies. GitHub records each use on the pull request.
- **Most runtime mitigations are planned (🔜).** This document states only what is tested today as ✅.
