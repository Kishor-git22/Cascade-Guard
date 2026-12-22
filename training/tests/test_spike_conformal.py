import json

import pytest

from prepare_data import Row
from spike.conformal import (
    LeakageError,
    check_no_leakage,
    conformal_qhat,
    decision,
    drop_test_duplicates,
    load_splits,
    prediction_set,
    summarise,
)


def test_qhat_uses_finite_sample_rank():
    # n = 9, alpha = 0.2 -> rank ceil(10 * 0.8) = 8 -> 8th smallest score.
    true_probs = [0.9, 0.8, 0.7, 0.6, 0.5, 0.4, 0.3, 0.2, 0.1]
    assert conformal_qhat(true_probs, 0.2) == pytest.approx(0.8)


def test_qhat_is_one_when_rank_exceeds_n():
    assert conformal_qhat([0.9, 0.8], 0.01) == 1.0


@pytest.mark.parametrize("alpha", [0.0, 1.0, -0.1])
def test_qhat_rejects_bad_alpha(alpha):
    with pytest.raises(ValueError):
        conformal_qhat([0.5], alpha)


def test_qhat_rejects_empty():
    with pytest.raises(ValueError):
        conformal_qhat([], 0.1)


def test_prediction_set_matches_rust_rule():
    assert prediction_set([0.7, 0.2, 0.1], 0.5) == [0]
    assert prediction_set([0.45, 0.45, 0.1], 0.6) == [0, 1]
    assert prediction_set([0.5, 0.5], 0.5) == [0, 1]  # boundary is inclusive


def test_summarise_keeps_sure_non_critical_and_routes_critical():
    probs = [
        [0.9, 0.05, 0.05],  # sure, label 0, correct -> kept
        [0.9, 0.05, 0.05],  # sure, label 0, true 1 -> kept but wrong
        [0.4, 0.35, 0.25],  # unsure -> fallback
        [0.05, 0.05, 0.9],  # sure, critical 2 -> handoff
        [0.5, 0.1, 0.4],  # critical 2 in the set -> handoff
    ]
    labels = [0, 1, 0, 2, 2]
    s = summarise(probs, labels, qhat=0.65, critical={2})
    assert s["kept_share"] == pytest.approx(2 / 5)
    assert s["kept_error"] == pytest.approx(1 / 2)
    assert s["critical_recall"] == 1.0
    assert s["coverage"] == pytest.approx(4 / 5)
    assert s["rule_share"] == pytest.approx(2 / 5)
    assert s["llm_share"] == pytest.approx(1 / 5)


def _row(i, text):
    return Row(id=f"r{i}", text=text, label="x", label_id=0)


def test_leakage_is_refused_with_case_and_space_folding():
    train = [_row(1, "Where is my card?")]
    test = [_row(2, "where  is my CARD?")]
    with pytest.raises(LeakageError, match="train"):
        check_no_leakage(train, [], test)
    check_no_leakage([_row(3, "other")], [_row(4, "else")], test)


def test_load_splits_refuses_a_changed_file(tmp_path):
    files = {}
    for name in ("train", "calib", "test"):
        (tmp_path / f"{name}.jsonl").write_text(
            json.dumps({"id": name, "text": name, "label": "x", "label_id": 0}) + "\n",
            encoding="utf-8",
        )
        files[name] = {"path": f"{name}.jsonl", "sha256": "0" * 64}
    (tmp_path / "MANIFEST.json").write_text(json.dumps({"files": files}), encoding="utf-8")
    with pytest.raises(LeakageError, match="MANIFEST"):
        load_splits(tmp_path)


def test_real_splits_pass_manifest_and_leakage_checks():
    from pathlib import Path

    splits = load_splits(Path(__file__).resolve().parents[2] / "data" / "splits")
    train, dropped = drop_test_duplicates(splits["train"], splits["test"])
    assert dropped == 0  # prepare_data already drops the 7 upstream duplicates (#88)
    check_no_leakage(train, splits["calib"], splits["test"])


def test_drop_test_duplicates_removes_only_overlapping_rows():
    rows = [_row(1, "Where is my card?"), _row(2, "keep me")]
    kept, dropped = drop_test_duplicates(rows, [_row(3, "where is my  card?")])
    assert dropped == 1
    assert [r.text for r in kept] == ["keep me"]


def test_summarise_counts_a_missed_critical_ticket():
    # True label 2 is critical, but the model is sure of label 0: the rule never fires.
    s = summarise([[0.9, 0.05, 0.05], [0.05, 0.05, 0.9]], [2, 2], qhat=0.5, critical={2})
    assert s["critical_recall"] == pytest.approx(1 / 2)
    assert s["kept_share"] == pytest.approx(1 / 2)
    assert s["kept_error"] == 1.0


@pytest.mark.parametrize(
    ("llm_share", "verdict"),
    [
        (0.0, "**Go"),
        (0.60, "**Go"),
        (0.6001, "**Adjust"),
        (0.70, "**Adjust"),
        (0.7001, "**Stop"),
        (1.0, "**Stop"),
    ],
)
def test_decision_boundaries(llm_share, verdict):
    assert decision(llm_share, 1.0).startswith(verdict)


def test_decision_states_the_critical_gap_only_below_full_recall():
    assert "Known gap" not in decision(0.2, 1.0)
    gap = decision(0.2, 0.991)
    assert "Known gap: critical recall is 99.1%" in gap
    assert "#29" in gap
