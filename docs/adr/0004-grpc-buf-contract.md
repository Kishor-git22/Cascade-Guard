# 0004. gRPC with a buf-managed proto as the Rust ↔ Go contract

- Status: Accepted
- Date: 2026-12-17

## Context

The Go gateway and the Rust core are separate services (see [0002](0002-rust-core-go-gateway-python-offline.md)). They exchange tickets, prediction sets, LLM answers and decisions. A silent mismatch, such as a renamed field, could drop the safety route or the audit data without any error.

## Decision

Define the interface once in `proto/cascadeguard/v1/cascadeguard.proto` and generate Rust (`tonic`/`prost`) and Go (`grpc-go`) code from it with `buf`. CI runs `buf lint` and `buf format`; `buf breaking` is added once the full contract exists.

## Options considered

- **gRPC + buf (chosen):** one typed schema for both languages, generated code, lint and breaking-change checks in CI.
- **REST/JSON between the services:** rejected. Each side would define its own structs, and nothing would catch a mismatch at build time.
- **One process over FFI (Go calling Rust through C bindings):** rejected. It adds `unsafe` code and cgo, complicates builds and Docker images, and removes the process boundary that keeps raw text inside the Rust core.

## Consequences

- Changing the contract means editing the proto, regenerating code and passing `buf` checks.
- Breaking changes need a new package version (`cascadeguard.v2`).
- Generated code lives in the repo and is excluded from linting by its `DO NOT EDIT` header.
