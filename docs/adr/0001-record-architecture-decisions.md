# 0001. Record architecture decisions

- Status: Accepted
- Date: 2026-12-17

## Context

CascadeGuard makes several choices that a reviewer will question: the language split, the routing threshold, the audit store, the safety rule. The reasons live in conversations and PR threads, where they are hard to find and drift over time.

## Decision

Record each significant decision as an Architecture Decision Record (ADR) in `docs/adr/`, using the [MADR](https://adr.github.io/madr/) layout: context, decision, options considered, consequences.

- Files are numbered (`NNNN-title.md`) and listed in [`README.md`](README.md).
- An accepted ADR is not rewritten. A later decision gets a new ADR that marks the old one "Superseded by NNNN".
- Each ADR fits on one page and names at least one rejected option with the reason.

## Options considered

- **ADRs in the repo (chosen):** versioned with the code, reviewed in PRs, readable offline.
- **Decisions only in PR descriptions or issues:** rejected. They are scattered, hard to search and not tied to the code they explain.
- **A wiki:** rejected. It is versioned separately from the code and goes stale unnoticed.

## Consequences

- Every architectural change comes with an ADR in the same PR.
- Reviewers can follow why the system looks the way it does without the original discussion.
