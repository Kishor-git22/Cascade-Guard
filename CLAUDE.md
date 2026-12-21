# CascadeGuard: project instructions

The full design is in `docs/design.md` and the engineering rules are in `CONTRIBUTING.md`; read the section for the current issue before coding. The global `~/.claude/CLAUDE.md` rules (approval, tests, OWASP security, git safety) still apply. This file adds the project-specific parts.

## Stack
- **Rust core** (`crates/`): redact, model, conformal, policy, audit, core-server (tokio, tonic, ort, tokenizers, rusqlite, sha2).
- **Go** (`go/`): gateway, eval, replay; `internal/` llm, limits, modes, metrics.
- **Python offline only** (`training/`, uv, Python 3.12): data prep, fine-tune, calibrate, ONNX export.
- **Dashboard** (`dashboard/`): TypeScript, React, Vite.
- **Contract**: `proto/cascadeguard.proto`, generated with `buf`.

## Commands
- `make test`: every test suite (Rust, Go, Python). Must pass before handover.
- Rust: `cargo fmt --check`, `cargo clippy --all-targets -- -D warnings`, `cargo test` (run in `crates/`).
- Go: `go vet ./...`, `golangci-lint run`, `go test ./...` (run in `go/`).
- Python: `uv sync --locked`, `uv run ruff check`, `uv run ruff format --check`, `uv run pytest` (run in `training/`).
- Proto: `buf lint`, `buf format -d --exit-code`.
- Security: `gitleaks detect`, `semgrep --config p/secrets --config p/owasp-top-ten`, `zizmor .github/`, `actionlint`.
- Rust lives at `/opt/homebrew/opt/rustup/bin`; add it to PATH if `cargo` is not found.

## Tickets and branches
- **Tickets are GitHub issues** on `Kishor-git22/Cascade-Guard`. No Linear, no DEV-XXXX ids.
- Board: https://github.com/users/Kishor-git22/projects/6 (Todo → In Progress → Review → Done).
- Milestones are the spec phases (Phase 0 to Phase 6). Work the **oldest unblocked issue** first; skip issues with `Blocked by` that are still open.
- **One issue per branch**, from the latest main:
  `git fetch origin && git switch --no-track -c <type>/<issue#>-<slug> origin/main`
  Types: `feat/ fix/ chore/ docs/ test/ ci/`.
- Stop after each issue for the owner's review. Stop after each phase with a summary and check results.

## Before handover
1. Run every CI step locally, the way CI runs it (clean state, no local data). Check every exit code.
2. Run reviewers one at a time: the domain reviewer first (`rust-reviewer`, `go-reviewer`, `python-reviewer`, `react-reviewer` or `security-reviewer`), then `code-reviewer`. Fix the real findings in one round.
3. Hand over: commit message, then one block with add/commit/push/`gh pr create`, then a PR body file. Check the branch's PR isn't already merged. The owner runs these; Claude never commits or pushes.

## Commits and PRs
- Conventional commits (`feat:`, `fix:`, `chore:`, `docs:`, `test:`, `ci:`), which release-please reads.
- PR title: conventional prefix + summary. Body: `Closes #N`, labels, project, milestone.
- PR body: mermaid Flow Before/After and Sequence diagrams where they apply; always the Security Impact block, Security Checklist and Security Scans & OWASP section, with real results only.
- No Linear links and no AI attribution lines.
- Merge only with **Merge pull request** (merge commit); squash and rebase merging are disabled.
- **Never delete merged branches**, locally or on GitHub. Auto-delete on merge is off; handover blocks never include `git branch -D` or `git push --delete`.

## Project rules (from the spec)
- Never put a number in the README or docs that did not come from a run in `results/`.
- Never commit secrets, `.env`, `data/raw` or model weights. The LLM API key (if the configured provider needs one) is read from the environment variable named in `llm.api_key_env`, and only in the Go gateway. The project must cost nothing to run: default to a local or free model (BYOK).
- Raw (unredacted) customer text never leaves the Rust core and is never logged or stored.
- Critical intents are routed by a fixed rule, never by a confidence score.
- Cache every LLM call. Print the estimated cost and wait for approval before any run with more than 200 LLM calls.
- Verify `ort`, `tokenizers`, `tonic`, `anthropic-sdk-go`, the OpenAI-compatible chat API and the mmBERT ONNX export from current docs (Context7) before writing code against them; pin versions.
- Rust: no `unwrap()`/`expect()` in server code paths; clippy clean. Go: wrap errors with context; golangci-lint clean.
- Rust and Python must agree on shared test vectors (model outputs, conformal sets).
- Never train or calibrate on the frozen test split.
