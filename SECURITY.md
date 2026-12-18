# Security policy

CascadeGuard handles customer support text that can contain card numbers, Aadhaar and PAN numbers, UPI IDs and phone numbers. We take reports about it seriously.

## Supported versions

The project is pre-1.0. Only the latest commit on `main` receives security fixes.

| Version | Supported |
|---|---|
| `main` (latest) | Yes |
| Older commits and tags | No |

## Reporting a vulnerability

**Do not open a public issue, pull request or discussion for a security problem.**

Report it privately with GitHub's **[Report a vulnerability](https://github.com/Kishor-git22/Cascade-Guard/security/advisories/new)** button (Security tab → Advisories). Only the maintainer can see the report.

Please include:

- the affected component (Rust core, Go gateway, redaction, policy guard, audit log, CI workflow, training scripts)
- steps to reproduce, using **fake data only**
- the impact you expect (for example, raw text reaching the LLM or logs, a critical ticket not handed to a person, audit tampering not detected, spend cap bypassed)
- the commit you tested

## What to expect

| Step | Target |
|---|---|
| Acknowledge the report | within 7 days |
| Confirm and assess severity | within 14 days |
| Fix or mitigation plan for high and critical issues | within 30 days |

You will be kept informed. Once a fix is released, the issue is disclosed in a GitHub Security Advisory, with credit if you want it.

## Scope

In scope:

- the Rust core (`crates/`): redaction, model inference, conformal gate, policy guard, audit log
- the Go gateway and tools (`go/`): API, rate limit, spend cap, LLM client
- the gRPC contract (`proto/`), CI workflows (`.github/`) and training scripts (`training/`)

Out of scope:

- vulnerabilities in third-party services or dependencies with no CascadeGuard-specific impact (report those upstream)
- denial-of-service or load testing against the public demo
- findings that need physical access or an already-compromised machine

## Safe harbour

Good-faith research that follows this policy is welcome, and we will not take action against it. Never use real customer data, never access data that is not yours, and stop and report as soon as you find a problem.

This is a portfolio project, not a production banking service.
