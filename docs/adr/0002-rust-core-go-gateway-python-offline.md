# 0002. Rust core, Go gateway, Python offline only

- Status: Accepted
- Date: 2026-12-17

## Context

Every ticket passes through redaction, small-model inference, the conformal gate, the policy guard and an audit write. This hot path handles raw customer text, including card numbers and Aadhaar IDs, and must be fast and memory-safe. Separately, the service needs an HTTP API, rate limits, a spend cap and an LLM client. Training and calibration need the Python ML ecosystem but run only offline.

## Decision

- **Rust core** (`crates/`): redaction, ONNX inference, conformal gate, policy guard, audit log. Raw text never leaves this process.
- **Go gateway** (`go/`): public API, rate limit, daily USD cap, LLM client, eval harness. It sees only redacted text.
- **Python** (`training/`): fine-tuning, calibration and ONNX export, offline. Nothing in Python runs at serve time.

## Options considered

- **Rust + Go, Python offline (chosen):** memory-safe hot path, simple network edge, ML tooling where it is strongest.
- **All Python (FastAPI + PyTorch at serve time):** rejected. PII would be handled at serve time in a larger runtime with a large dependency surface, and the interpreter's concurrency limits apply to the hot path.
- **All Rust:** rejected. Building the HTTP edge, the eval harness and the LLM client is slower than in Go, and the official Anthropic SDK targets Go, not Rust.
- **All Go:** rejected. Go's ONNX and tokenizer bindings are less mature than Rust's `ort` and `tokenizers` crates.

## Consequences

- Two languages in production and a third offline; contributors need three toolchains (`make setup`).
- The two services need a strict contract (see [0004](0004-grpc-buf-contract.md)).
- Model outputs must match between Python and Rust; shared test vectors check this.
