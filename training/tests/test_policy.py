import json
from collections import Counter
from pathlib import Path

import pytest
import yaml

REPO_ROOT = Path(__file__).resolve().parent.parent.parent
POLICY_PATH = REPO_ROOT / "policy" / "policy.yaml"
LABELS_PATH = REPO_ROOT / "data" / "splits" / "labels.json"

SPEC_CRITICAL = {
    "lost_or_stolen_card",
    "compromised_card",
    "card_payment_not_recognised",
    "cash_withdrawal_not_recognised",
    "transaction_charged_twice",
    "request_refund",
    "card_swallowed",
    "direct_debit_payment_not_recognised",
}


@pytest.fixture(scope="module")
def policy() -> dict:
    return yaml.safe_load(POLICY_PATH.read_text(encoding="utf-8"))


@pytest.fixture(scope="module")
def labels() -> list[str]:
    return json.loads(LABELS_PATH.read_text(encoding="utf-8"))


def test_version_and_actions(policy: dict) -> None:
    assert policy["version"] == 1
    assert policy["actions"] == ["answer_faq", "ask_details", "handoff_human"]


def test_every_banking77_label_is_mapped_exactly(policy: dict, labels: list[str]) -> None:
    assert len(labels) == 77
    assert set(policy["intent_actions"]) == set(labels)


def test_no_duplicate_intent_keys() -> None:
    keys = [
        line.split(":")[0].strip().strip('"')
        for line in POLICY_PATH.read_text(encoding="utf-8").splitlines()
        if line.startswith('  "') and ":" in line
    ]
    assert [k for k, n in Counter(keys).items() if n > 1] == []


def test_every_critical_name_exists(policy: dict, labels: list[str]) -> None:
    critical = policy["critical_intents"]
    assert len(critical) == len(set(critical))
    assert set(critical) == SPEC_CRITICAL
    assert set(critical) <= set(labels)


def test_critical_intents_always_hand_off(policy: dict) -> None:
    for intent in policy["critical_intents"]:
        assert policy["intent_actions"][intent] == "handoff_human"


def test_only_declared_actions_are_used(policy: dict) -> None:
    assert set(policy["intent_actions"].values()) <= set(policy["actions"])
