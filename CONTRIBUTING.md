# Contributing to CascadeGuard

The design is in [`docs/design.md`](docs/design.md). Read the section for your issue before you start.

## Setup and checks

```bash
make setup      # toolchains and dependencies
make lint       # rustfmt, clippy, gofmt, go vet, golangci-lint, ruff, buf
make test       # Rust, Go and Python test suites
make security   # gitleaks, semgrep, pip-audit
make ci         # everything CI runs
```

CI runs the same `make` targets. A PR can merge only when every required check passes and the branch is up to date with `main`.

## Branches and commits

- Work is tracked in GitHub issues. One issue per branch, from the latest `main`:
  `git fetch origin && git switch --no-track -c <type>/<issue>-<slug> origin/main`
- Types: `feat`, `fix`, `chore`, `docs`, `test`, `ci`, `perf`.
- Commits and PR titles use [Conventional Commits](https://www.conventionalcommits.org/) (`feat: ...`, `fix: ...`); release-please reads them.
- PRs say `Closes #N` and are merged with **Merge pull request**. New issues use the forms in `.github/ISSUE_TEMPLATE/`; PRs use `.github/pull_request_template.md`.
- Report security problems privately as described in [`SECURITY.md`](SECURITY.md), never in a public issue.
- Optional: `uvx pre-commit install` runs formatting and basic checks before each commit.

## CI and merge rules

CI (`.github/workflows/ci.yml`) is a chain of stages: **1 Detect changes → 2 Lint & format → 3 Security → 4 Tests → CI status → 5 SonarCloud**. A pull request runs only the targets it touched (`.github/scripts/detect_changes.py`); pushes to `main` run everything. Security always runs in full.

A pull request merges into `main` only when the **main merge rules** ruleset (`.github/rulesets/main-merge-rules.json`) holds:

- **CI status**, **pr-title** and **SonarCloud Code Analysis** passed.
- **One approval** on the latest commit; approvals are dismissed on every push. On the owner's PRs this is the `claude[bot]` review (`.github/workflows/claude-product-review.yml`). It checks issue fit, product, flow and business, and security, correctness, tests, performance and maintainability. Each finding is marked Blocking or Suggestion, and small fixes come as one-click suggestions. Claude approves when no Blocking finding is open; Suggestions still need to be applied or resolved, because every conversation must be resolved. Claude is read-only: it never runs code from the PR or pushes commits. The owner approves bot PRs (release-please, Dependabot) by hand.
- All review conversations resolved; the branch is up to date with `main`; merge commits only.
- No force-push to `main` and no deleting branches (the separate "Never delete branches" ruleset).

The repository admin can bypass in an emergency (Claude or SonarCloud down); GitHub records each bypass on the PR.

**Dependency advisories** with no fix yet can be allowed for at most 30 days in `.audit-allowlist.json` (`.github/scripts/check_audit.py` explains the format). An expired entry fails CI.

**Releases:** release-please keeps a `chore: release x.y.z` PR open on `main`; merging it tags the release and writes `CHANGELOG.md`. The release PR is opened by the `cascade-guard-bot` GitHub App (a one-hour, repo-only token), so CI runs on it; the owner approves it, since Claude skips bot PRs.

## Engineering rules

- **Tests with every change.** Small, tested functions; a test with every module.
- **Rust:** no `unwrap()` or `expect()` in server code paths (enforced by clippy); `clippy -D warnings` clean.
- **Go:** wrap errors with context; `golangci-lint` clean.
- **Pinned versions.** Check crate and module APIs (`ort`, `tokenizers`, `tonic`, `anthropic-sdk-go`, the mmBERT ONNX export) against their current docs before writing code, and pin versions.
- **Shared test vectors.** Rust and Python must agree numerically on shared test files (model outputs, conformal prediction sets).
- **Real numbers only.** Never put a number in the README or docs that did not come from a run in `results/`.
- **LLM spend.** Cache every LLM call. Print the estimated cost and get approval before any run that would call the LLM more than 200 times.
- **Secrets.** Never commit secrets, `.env`, `data/raw` or model weights. The API key is read only from the environment, and only in the Go gateway.
- **Privacy.** Raw (unredacted) customer text never leaves the Rust core and is never logged or stored.
- **Safety.** Critical intents are routed by a fixed rule, never by a confidence score.
- **Frozen test sets.** Never train or calibrate on the test split.
