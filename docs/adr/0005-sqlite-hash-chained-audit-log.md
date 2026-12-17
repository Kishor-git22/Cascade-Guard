# 0005. SQLite hash-chained audit log

- Status: Accepted
- Date: 2026-12-17

## Context

Every routing decision must be recorded so it can be checked and replayed later, as RBI's FREE-AI report expects of AI systems in finance. The log must show if a row was changed or removed, and it must never store raw customer text.

## Decision

Write an append-only audit log in SQLite from the Rust core. Each row stores `seq`, timestamp, a pseudonymous ticket ID, the SHA-256 of the redacted text, the decision JSON, the previous row's hash and its own hash:
`hash = sha256(prev_hash || canonical_json(row_without_hash))`.
`verify_chain()` recomputes every hash; `replay(seq)` re-runs a stored decision with the stored model and threshold versions.

## Options considered

- **SQLite hash chain (chosen):** tampering breaks the chain and is detectable; no extra server; runs inside the core.
- **Postgres with row history (temporal tables or triggers):** rejected. It records changes, but a database admin can rewrite history and triggers without leaving a trace, and it adds a server to run.
- **A managed ledger or cloud audit service:** rejected. It ties the project to one vendor, adds cost, and is harder to run locally and in CI.

## Consequences

- The chain detects tampering; it does not prevent deletion of the whole file. Backups and, later, publishing periodic chain heads are the mitigations.
- One writer at a time; this fits a single core instance and must be revisited before scaling out.
- Only redacted text hashes are stored, so the log holds no raw PII.
