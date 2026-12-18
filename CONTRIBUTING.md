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
- Report security problems privately through the repository's "Report a vulnerability" button, never in a public issue.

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
