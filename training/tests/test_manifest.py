"""Checks the committed, frozen splits against MANIFEST.json on every test run."""

import json

import pytest

import prepare_data as pd

SPLITS = pd.SPLITS_DIR
CRITICAL_INTENTS = [
    "lost_or_stolen_card",
    "compromised_card",
    "card_payment_not_recognised",
    "cash_withdrawal_not_recognised",
    "transaction_charged_twice",
    "request_refund",
    "card_swallowed",
    "direct_debit_payment_not_recognised",
]


@pytest.fixture(scope="module")
def manifest() -> dict:
    return json.loads((SPLITS / "MANIFEST.json").read_text(encoding="utf-8"))


@pytest.mark.parametrize("name", ["train", "calib", "test", "labels"])
def test_file_hash_matches_manifest(manifest: dict, name: str) -> None:
    entry = manifest["files"][name]
    assert pd.sha256_file(SPLITS / entry["path"]) == entry["sha256"]


@pytest.mark.parametrize("name", ["train", "calib", "test"])
def test_row_count_matches_manifest(manifest: dict, name: str) -> None:
    rows = pd.read_jsonl(SPLITS / f"{name}.jsonl")
    assert len(rows) == manifest["files"][name]["rows"]


def test_manifest_pins_dataset(manifest: dict) -> None:
    assert manifest["dataset"] == pd.DATASET
    assert manifest["revision"] == pd.REVISION
    assert manifest["seed"] == pd.SEED


def test_split_sizes_match_banking77() -> None:
    train = pd.read_jsonl(SPLITS / "train.jsonl")
    calib = pd.read_jsonl(SPLITS / "calib.jsonl")
    test = pd.read_jsonl(SPLITS / "test.jsonl")
    assert len(test) == 3080
    # Upstream train has 10,003 rows; the texts also in test are dropped (#88).
    assert len(train) + len(calib) == 10003 - 7


def test_manifest_records_the_dropped_test_duplicates(manifest: dict) -> None:
    assert manifest["dropped_test_duplicates"] == 7


def test_test_split_is_unchanged(manifest: dict) -> None:
    sha = "1df800d558a3b1b701bf414006c4ebf15ee3f91fb68770d1d0683546012334b7"
    assert manifest["files"]["test"]["sha256"] == sha
    assert pd.sha256_file(SPLITS / "test.jsonl") == sha


def test_no_test_text_in_train_or_calib() -> None:
    pd.check_no_leakage(
        pd.read_jsonl(SPLITS / "train.jsonl"),
        pd.read_jsonl(SPLITS / "calib.jsonl"),
        pd.read_jsonl(SPLITS / "test.jsonl"),
    )


def test_no_row_in_two_splits() -> None:
    ids = {
        name: {r.id for r in pd.read_jsonl(SPLITS / f"{name}.jsonl")}
        for name in ("train", "calib", "test")
    }
    assert ids["train"].isdisjoint(ids["calib"])
    assert ids["train"].isdisjoint(ids["test"])
    assert ids["calib"].isdisjoint(ids["test"])


def test_every_label_is_in_calib() -> None:
    labels = json.loads((SPLITS / "labels.json").read_text(encoding="utf-8"))
    calib_labels = {r.label for r in pd.read_jsonl(SPLITS / "calib.jsonl")}
    assert calib_labels == set(labels)


def test_labels_has_77_names_including_critical() -> None:
    labels = json.loads((SPLITS / "labels.json").read_text(encoding="utf-8"))
    assert len(labels) == 77
    assert len(set(labels)) == 77
    assert [c for c in CRITICAL_INTENTS if c not in labels] == []


def test_rows_label_matches_label_id() -> None:
    labels = json.loads((SPLITS / "labels.json").read_text(encoding="utf-8"))
    for name in ("train", "calib", "test"):
        for row in pd.read_jsonl(SPLITS / f"{name}.jsonl"):
            assert labels[row.label_id] == row.label
