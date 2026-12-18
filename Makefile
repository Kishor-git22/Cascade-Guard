# CascadeGuard developer commands. CI calls these same targets.
.DEFAULT_GOAL := help
SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

SEMGREP_CONFIGS := --config p/secrets --config p/owasp-top-ten --config p/python --config p/golang --config p/rust

.PHONY: help setup proto build test test-rust test-go test-python \
        lint lint-rust lint-go lint-python security deps \
        coverage coverage-rust coverage-go coverage-python ci \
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

test: test-rust test-go test-python test-ci ## Run every test suite

test-rust: ## Rust tests
	cd crates && cargo test --locked

test-go: ## Go tests (race detector on)
	cd go && go test -race ./...

test-python: ## Python tests
	cd training && uv run pytest

test-ci: ## CI helper script tests (.github/scripts)
	mkdir -p coverage
	cd training && uv run pytest -q ../.github/scripts --cov=../.github/scripts --cov-report=xml:../coverage/ci.xml --cov-report=term

lint: lint-rust lint-go lint-python lint-ci proto ## Run every linter and format check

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

lint-ci: ## ruff on the CI helper scripts
	cd training && uv run ruff check ../.github/scripts
	cd training && uv run ruff format --check ../.github/scripts

security: ## gitleaks, semgrep, pip-audit
	gitleaks git . --redact
	semgrep scan $(SEMGREP_CONFIGS) --error --metrics off
	cd training && uv run pip-audit --strict --progress-spinner off

deps: ## Dependency checks: cargo-deny, govulncheck, pip-audit (allow-list with expiry)
	cd crates && cargo deny check
	cd go && govulncheck ./...
	mkdir -p coverage
	cd training && uv export --locked --format requirements-txt --no-emit-project -q -o ../coverage/requirements-audit.txt
	cd training && uv run pip-audit -r ../coverage/requirements-audit.txt --disable-pip --progress-spinner off -f json -o ../coverage/audit.json || true
	python3 .github/scripts/check_audit.py coverage/audit.json .audit-allowlist.json

coverage: coverage-rust coverage-go coverage-python ## Coverage reports in coverage/

coverage-rust: ## Rust coverage (lcov)
	mkdir -p coverage
	cd crates && cargo llvm-cov --locked --workspace --lcov --output-path ../coverage/rust.lcov

coverage-go: ## Go coverage (coverprofile)
	mkdir -p coverage
	cd go && go test -race -covermode=atomic -coverprofile=../coverage/go.out ./...

coverage-python: ## Python coverage (xml)
	mkdir -p coverage
	cd training && uv run pytest --cov=. --cov-report=xml:../coverage/python.xml --cov-report=term

ci: lint test security deps coverage ## Everything CI runs

data: ## Download Banking77 and freeze train/calib/test splits
	cd training && uv run --locked python prepare_data.py

train: ## Fine-tune the small model (#22)
	@echo "make train: not implemented yet, see issue #22" >&2; exit 1

export: ## Export the model to ONNX (#24)
	@echo "make export: not implemented yet, see issue #24" >&2; exit 1

eval: ## Run the eval harness (#21)
	@echo "make eval: not implemented yet, see issue #21" >&2; exit 1

serve: ## Run the gateway and core (#20)
	@echo "make serve: not implemented yet, see issue #20" >&2; exit 1
