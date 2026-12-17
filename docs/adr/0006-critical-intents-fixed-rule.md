# 0006. Critical intents routed by a fixed rule

- Status: Accepted
- Date: 2026-12-17

## Context

Some tickets are about fraud or loss: a stolen card, an unrecognised payment, a double charge, a refund dispute. Handling one of these wrongly can cost a customer money. A model can be confidently wrong, so its confidence must not decide whether these tickets reach a person.

## Decision

Keep a fixed list of critical intents in `policy/policy.yaml`. In the Rust core, if the small model's top intent **or any intent in its prediction set** is critical, the ticket goes to `handoff_human` with route `rule`, before any confidence check. The same rule runs again on the LLM's answer in `Finalize`. The rule is plain, tested Rust code.

## Options considered

- **Fixed rule on the intent and the prediction set (chosen):** simple, testable, and it cannot be argued away by a high score.
- **Confidence-gated handoff (send to a human only when confidence is low):** rejected. A confident misclassification of a fraud ticket is exactly the failure that matters most.
- **Let the LLM decide the action for critical tickets:** rejected. LLM output can be wrong or manipulated by text in the ticket (prompt injection); the policy must not depend on it.

## Consequences

- Some non-critical tickets that merely include a critical intent in their prediction set go to a person; this costs agent time and is accepted.
- Critical-intent recall is a merge gate: it must not drop below the LLM-only baseline.
- Changes to the critical list go through `policy.yaml` review and its tests.
