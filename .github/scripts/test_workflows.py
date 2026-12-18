"""Invariants every workflow must keep: pinned actions, no default permissions, no stored
credentials, and a CI status job that waits for every stage."""

import json
import re
from pathlib import Path

import pytest
import yaml

ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = sorted((ROOT / ".github" / "workflows").glob("*.yml"))
PINNED = re.compile(r"^[\w.-]+/[\w./-]+@[0-9a-f]{40}$")


def load(path: Path) -> dict:
    return yaml.safe_load(path.read_text(encoding="utf-8"))


def steps(workflow: dict):
    for job in workflow["jobs"].values():
        yield from job.get("steps", [])


@pytest.mark.parametrize("path", WORKFLOWS, ids=lambda p: p.name)
def test_every_action_is_pinned_to_a_commit(path: Path) -> None:
    for step in steps(load(path)):
        if "uses" in step:
            assert PINNED.match(step["uses"]), f"{path.name}: {step['uses']} is not SHA-pinned"


@pytest.mark.parametrize("path", WORKFLOWS, ids=lambda p: p.name)
def test_workflow_permissions_are_never_write(path: Path) -> None:
    assert set(load(path)["permissions"].values()) <= {"read"}, path.name


@pytest.mark.parametrize("path", WORKFLOWS, ids=lambda p: p.name)
def test_checkout_never_keeps_credentials(path: Path) -> None:
    for step in steps(load(path)):
        if step.get("uses", "").startswith("actions/checkout@"):
            assert step.get("with", {}).get("persist-credentials") is False, path.name


@pytest.mark.parametrize("path", WORKFLOWS, ids=lambda p: p.name)
def test_no_self_hosted_runners(path: Path) -> None:
    for job in load(path)["jobs"].values():
        assert "self-hosted" not in str(job.get("runs-on", "")), path.name


def test_ci_status_needs_every_stage_and_runs_always() -> None:
    jobs = load(ROOT / ".github" / "workflows" / "ci.yml")["jobs"]
    status = jobs["ci-status"]
    stages = set(jobs) - {"ci-status", "sonarcloud"}
    assert set(status["needs"]) == stages
    assert status["if"] == "always()"


def test_claude_review_has_no_comment_trigger_and_skips_forks() -> None:
    wf = load(ROOT / ".github" / "workflows" / "claude-product-review.yml")
    # PyYAML reads the `on:` key as True.
    assert set(wf[True]) == {"pull_request"}
    condition = wf["jobs"]["review"]["if"]
    assert "head.repo.full_name == github.repository" in condition
    assert "vars.CLAUDE_REVIEW == 'true'" in condition


def test_ruleset_requires_review_and_ci_status() -> None:
    ruleset = json.loads((ROOT / ".github" / "rulesets" / "main-merge-rules.json").read_text())
    rules = {r["type"]: r.get("parameters", {}) for r in ruleset["rules"]}
    assert {"deletion", "non_fast_forward"} <= set(rules)
    assert rules["pull_request"]["required_approving_review_count"] >= 1
    assert rules["pull_request"]["dismiss_stale_reviews_on_push"] is True
    contexts = {c["context"] for c in rules["required_status_checks"]["required_status_checks"]}
    assert {"CI status", "pr-title"} <= contexts


def test_claude_review_is_read_only() -> None:
    wf = load(ROOT / ".github" / "workflows" / "claude-product-review.yml")
    job = wf["jobs"]["review"]
    assert job["permissions"]["contents"] == "read"
    args = next(s for s in job["steps"] if "claude-code-action" in s.get("uses", ""))["with"][
        "claude_args"
    ]
    allowed = args.split("--allowedTools", 1)[1].split("\n", 1)[0]
    # No shell beyond the listed gh/script commands, and no file writes.
    for tool in ("Edit", "Write", "Bash(*", "Bash(make", "Bash(cargo", "Bash(go ", "Bash(uv"):
        assert tool not in allowed, tool
    assert "Read(./**)" in allowed
    disallowed = args.split("--disallowedTools", 1)[1]
    for tool in ("Edit", "Write", "WebFetch", "Read(/proc/**)"):
        assert tool in disallowed, tool


def test_fuzz_uses_a_dated_nightly() -> None:
    job = load(ROOT / ".github" / "workflows" / "fuzz.yml")["jobs"]["redact"]
    assert re.fullmatch(r"nightly-\d{4}-\d{2}-\d{2}", job["env"]["NIGHTLY"])
    runs = " ".join(step.get("run", "") for step in job["steps"])
    assert "+nightly " not in runs and "install nightly" not in runs


def test_release_uses_the_bot_app_token() -> None:
    job = load(ROOT / ".github" / "workflows" / "release.yml")["jobs"]["release-please"]
    assert job["permissions"] == {"contents": "read"}
    steps = job["steps"]
    app = next(s for s in steps if "create-github-app-token" in s.get("uses", ""))
    assert app["with"]["private-key"] == "${{ secrets.BOT_APP_KEY }}"
    assert app["with"]["repositories"] == "${{ github.event.repository.name }}"
    release = next(s for s in steps if "release-please-action" in s.get("uses", ""))
    # The credential must come from the app-token step's output, not a stored secret.
    assert "steps.app.outputs." in release["with"]["token"]
    assert "secrets." not in release["with"]["token"]
    assert (
        "RELEASE_PLEASE_TOKEN" not in (ROOT / ".github" / "workflows" / "release.yml").read_text()
    )
