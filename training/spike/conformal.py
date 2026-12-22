"""Pure-Python split conformal and leakage checks for the fallback spike (#79).

No torch here, so `make test` can cover it. The Rust conformal crate (#28) must agree
with `prediction_set`: set = {y : 1 - p(y) <= q_hat}.
"""

from __future__ import annotations

import hashlib
import json
import math
from collections.abc import Sequence
from pathlib import Path

from prepare_data import LeakageError, Row, check_no_leakage, drop_test_duplicates, read_jsonl

# The leakage helpers live in prepare_data (#88) and are re-exported for the spike.
__all__ = [
    "LeakageError",
    "check_no_leakage",
    "conformal_qhat",
    "decision",
    "drop_test_duplicates",
    "load_splits",
    "prediction_set",
    "summarise",
]


def load_splits(splits_dir: Path) -> dict[str, list[Row]]:
    """Read train, calib and test after checking their SHA-256 against MANIFEST.json."""
    manifest = json.loads((splits_dir / "MANIFEST.json").read_text(encoding="utf-8"))
    out: dict[str, list[Row]] = {}
    for name in ("train", "calib", "test"):
        entry = manifest["files"][name]
        path = splits_dir / entry["path"]
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        if digest != entry["sha256"]:
            raise LeakageError(f"{name} does not match MANIFEST.json (sha256 {digest[:12]})")
        out[name] = read_jsonl(path)
    return out


def conformal_qhat(true_probs: Sequence[float], alpha: float) -> float:
    """Split-conformal threshold on scores 1 - p(true label).

    Uses the finite-sample rank ceil((n + 1)(1 - alpha)). If that rank exceeds n, the
    threshold is 1.0, so every label is in the set (no guarantee is possible).
    """
    if not 0 < alpha < 1:
        raise ValueError(f"alpha must be in (0, 1), got {alpha}")
    n = len(true_probs)
    if n == 0:
        raise ValueError("need at least one calibration score")
    scores = sorted(1.0 - p for p in true_probs)
    rank = math.ceil((n + 1) * (1 - alpha))
    return 1.0 if rank > n else scores[rank - 1]


def prediction_set(probs: Sequence[float], qhat: float) -> list[int]:
    """Labels whose score 1 - p(y) is at most q_hat."""
    return [i for i, p in enumerate(probs) if 1.0 - p <= qhat]


def summarise(
    probs: Sequence[Sequence[float]],
    labels: Sequence[int],
    qhat: float,
    critical: set[int],
) -> dict[str, float]:
    """Kept, rule and LLM shares, error on kept tickets, coverage and critical recall.

    A ticket is kept by the small model when its set has exactly one label and that label
    is not critical. Critical routing follows the fixed rule: the top intent or any intent
    in the set is critical -> handoff. Critical recall is the share of truly critical
    tickets that the rule hands off.
    """
    kept = kept_wrong = covered = crit_total = crit_caught = to_rule = 0
    for p, y in zip(probs, labels, strict=True):
        pset = prediction_set(p, qhat)
        top = max(range(len(p)), key=p.__getitem__)
        covered += y in pset
        to_human = top in critical or any(i in critical for i in pset)
        to_rule += to_human
        if y in critical:
            crit_total += 1
            crit_caught += to_human
        if len(pset) == 1 and not to_human:
            kept += 1
            kept_wrong += pset[0] != y
    n = len(labels)
    return {
        "n": n,
        "kept_share": kept / n,
        "kept_error": kept_wrong / kept if kept else 0.0,
        "rule_share": to_rule / n,
        "llm_share": (n - kept - to_rule) / n,
        "coverage": covered / n,
        "critical_recall": crit_caught / crit_total if crit_total else float("nan"),
    }


def decision(llm_share: float, critical_recall: float) -> str:
    """Provisional go / adjust / stop at ε = 0.02 against docs/cost-model.md.

    Savings of at least 30% need f <= 0.70 - r, where r = C_small / C_llm. Any critical
    recall below 1.0 is stated as a known gap: the design sends every critical ticket to
    a human, and the fixed rule only sees the model's top label and set.
    """
    if llm_share <= 0.60:
        verdict = (
            f"**Go (provisional).** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets. "
            "That meets the 30% savings rule for any small-model cost share r ≤ "
            f"{0.70 - llm_share:.2f}, which Phase 3 must confirm by measuring C_small."
        )
    elif llm_share <= 0.70:
        verdict = (
            f"**Adjust.** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets. Savings reach 30% "
            f"only if r ≤ {0.70 - llm_share:.2f}; measure C_small early and try a better small "
            "model before building the Rust serving path."
        )
    else:
        verdict = (
            f"**Stop or rethink.** At ε = 0.02 the LLM gets {llm_share:.1%} of tickets, above "
            "the 70% ceiling: the router cannot save 30% against Opus 5.5 at any server cost. "
            "Try a larger ε with stated risk or a better small model, or say so in the README."
        )
    if critical_recall < 1.0:
        verdict += (
            f"\n\n**Known gap: critical recall is {critical_recall:.1%}, not 100%.** The fixed "
            "rule fires only when a critical intent is the top label or in the prediction set, "
            "so a critical ticket the model confidently misreads as a non-critical intent is "
            "kept or sent to the LLM instead of a human. This breaks the design rule that "
            "critical intents always reach a human, and must be mitigated in Phase 4 (#29), "
            "for example with a lower threshold for critical-adjacent intents or critical "
            "keywords checked on the redacted text."
        )
    return verdict
