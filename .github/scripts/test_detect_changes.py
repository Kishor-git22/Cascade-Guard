import json
import subprocess
import sys
from pathlib import Path

import pytest

from detect_changes import ALL_TARGETS, decide

SCRIPT = Path(__file__).with_name("detect_changes.py")


@pytest.mark.parametrize(
    ("files", "targets"),
    [
        (["crates/redact/src/lib.rs"], ["rust"]),
        (["go/cmd/gateway/main.go"], ["go"]),
        (["go/go.mod"], ["go", "proto"]),
        (["go/go.sum"], ["go", "proto"]),
        (["go/gen/cascadeguard/v1/cascadeguard.pb.go"], ["go", "proto"]),
        (["training/prepare_data.py"], ["python"]),
        ([".github/scripts/check_audit.py"], ["ci"]),
        (["proto/cascadeguard/v1/cascadeguard.proto"], ["go", "proto", "rust"]),
        (["crates/a.rs", "training/b.py"], ["python", "rust"]),
    ],
)
def test_modules_map_to_targets(files: list[str], targets: list[str]) -> None:
    assert decide(files) == (False, targets)


@pytest.mark.parametrize(
    "path",
    [
        "README.md",
        "docs/design.md",
        "crates/redact/README.md",
        "NOTICE",
        ".github/dependabot.yml",
        ".release-please-manifest.json",
        ".github/workflows/release.yml",
        ".github/rulesets/main-merge-rules.json",
    ],
)
def test_docs_and_release_files_are_ignored(path: str) -> None:
    assert decide([path]) == (False, [])


@pytest.mark.parametrize(
    "path",
    [
        "Makefile",
        "config.yaml",
        "policy/policy.yaml",
        "data/splits/MANIFEST.json",
        ".github/workflows/ci.yml",
        ".audit-allowlist.json",
        "somewhere/new.txt",
    ],
)
def test_shared_or_unknown_paths_run_everything(path: str) -> None:
    assert decide(["crates/a.rs", path]) == (True, list(ALL_TARGETS))


def test_full_flag_and_empty_input() -> None:
    assert decide([], full=True) == (True, list(ALL_TARGETS))
    assert decide(["", "  "]) == (False, [])


def test_cli_prints_github_outputs() -> None:
    out = subprocess.run(  # noqa: S603
        [sys.executable, str(SCRIPT)],
        input="crates/a.rs\n",
        capture_output=True,
        text=True,
        check=True,
    ).stdout.splitlines()
    assert out[0] == "run_full=false"
    assert json.loads(out[1].removeprefix("targets=")) == ["rust"]
