# Architecture decision records

Why CascadeGuard is built the way it is. Each record follows the [MADR](https://adr.github.io/madr/) layout and is never rewritten; a later decision gets a new record. See [0001](0001-record-architecture-decisions.md) for the process.

| # | Decision | Status |
|---|---|---|
| [0001](0001-record-architecture-decisions.md) | Record architecture decisions | Accepted |
| [0002](0002-rust-core-go-gateway-python-offline.md) | Rust core, Go gateway, Python offline only | Accepted |
| [0003](0003-conformal-risk-control-threshold.md) | Conformal risk control for the routing threshold | Accepted |
| [0004](0004-grpc-buf-contract.md) | gRPC with a buf-managed proto as the Rust ↔ Go contract | Accepted |
| [0005](0005-sqlite-hash-chained-audit-log.md) | SQLite hash-chained audit log | Accepted |
| [0006](0006-critical-intents-fixed-rule.md) | Critical intents routed by a fixed rule | Accepted |
