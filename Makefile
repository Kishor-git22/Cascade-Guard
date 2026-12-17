# CascadeGuard developer commands. CI calls these same targets.
.DEFAULT_GOAL := help
SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

SEMGREP_CONFIGS := --config p/secrets --config p/owasp-top-ten --config p/python --config p/golang --config p/rust

.PHONY: help setup proto build test test-rust test-go test-python \
        lint lint-rust lint-go lint-python security ci \
        data train export eval serve

help: ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'

setup: ## Install toolchains and dependencies
	rustup show active-toolchain
	cd go && go mod download
	cd training && uv sync --locked

proto: ## Lint and format-check the gRPC contract
	cd proto && buf lint && buf format -d --exit-code

build: ## Build the Rust core and Go binaries
	cd crates && cargo build --locked
	cd go && go build ./...

test: test-rust test-go test-python ## Run every test suite

test-rust: ## Rust tests
	cd crates && cargo test --locked

test-go: ## Go tests (race detector on)
	cd go && go test -race ./...

test-python: ## Python tests
	cd training && uv run pytest

lint: lint-rust lint-go lint-python proto ## Run every linter and format check

lint-rust: ## rustfmt + clippy
	cd crates && cargo fmt --all --check
	cd crates && cargo clippy --all-targets --locked -- -D warnings

lint-go: ## gofmt + go vet + golangci-lint
	@cd go && unformatted="$$(gofmt -l .)" && if [ -n "$$unformatted" ]; then echo "Files need gofmt:"; echo "$$unformatted"; exit 1; fi
	cd go && go vet ./...
	cd go && golangci-lint run

lint-python: ## ruff check + format
	cd training && uv sync --locked
	cd training && uv run ruff check
	cd training && uv run ruff format --check

security: ## gitleaks, semgrep, pip-audit
	gitleaks git . --redact
	semgrep scan $(SEMGREP_CONFIGS) --error --metrics off
	cd training && uv run pip-audit --strict --progress-spinner off

ci: lint test security ## Everything CI runs

data: ## Download and freeze splits (#12)
	@echo "make data: not implemented yet, see issue #12" >&2; exit 1

train: ## Fine-tune the small model (#22)
	@echo "make train: not implemented yet, see issue #22" >&2; exit 1

export: ## Export the model to ONNX (#24)
	@echo "make export: not implemented yet, see issue #24" >&2; exit 1

eval: ## Run the eval harness (#21)
	@echo "make eval: not implemented yet, see issue #21" >&2; exit 1

serve: ## Run the gateway and core (#20)
	@echo "make serve: not implemented yet, see issue #20" >&2; exit 1
