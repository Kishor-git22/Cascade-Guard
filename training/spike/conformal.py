"""Pure-Python split conformal and leakage checks for the fallback spike (#79).

No torch here, so `make test` can cover it. The Rust conformal crate (#28) must agree
with `prediction_set`: set = {y : 1 - p(y) <= q_hat}.
"""

from __future__ import annotations

import hashlib
import json
import math
from collections.abc import Iterable, Sequence
from pathlib import Path

from prepare_data import Row, read_jsonl, shared_texts


class LeakageError(RuntimeError):
    """The frozen test split overlaps the data used to train or calibrate."""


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


def _norm(text: str) -> str:
    return " ".join(text.lower().split())


def drop_test_duplicates(rows: Iterable[Row], test: Iterable[Row]) -> tuple[list[Row], int]:
    """Remove rows whose text (case and space folded) also appears in test.

    Banking77's upstream train and test share a few texts; the test split stays frozen,
    so the duplicates are dropped from the training side.
    """
    rows = list(rows)
    test_texts = {_norm(r.text) for r in test}
    kept = [r for r in rows if _norm(r.text) not in test_texts]
    return kept, len(rows) - len(kept)


def check_no_leakage(train: Iterable[Row], calib: Iterable[Row], test: Iterable[Row]) -> None:
    """Refuse to run if any test text also appears in train or calib."""
    test = list(test)
    for name, rows in (("train", train), ("calib", calib)):
        overlap = shared_texts(rows, test)
        if overlap:
            raise LeakageError(f"{overlap} test texts also appear in {name}")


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
