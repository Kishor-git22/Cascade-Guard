"""Decide which CI targets a pull request needs, from the files it changed.

    git diff --name-only BASE...HEAD | python3 .github/scripts/detect_changes.py
    python3 .github/scripts/detect_changes.py --full

Prints `run_full=` and `targets=` (a JSON list) lines for $GITHUB_OUTPUT.

Rules, in order, for each changed file:
  - docs and release bookkeeping that no test covers are ignored
  - a shared file (Makefile, CI, policy, data splits) forces a full run
  - crates/ -> rust; go/ -> go; training/ -> python; .github/scripts/ -> ci
  - proto/ -> proto, rust and go (both generate code from the contract)
  - anything else forces a full run: an unknown path is never silently left untested
Pushes to main always run everything.
"""

import json
import re
import sys

ALL_TARGETS = ("ci", "go", "proto", "python", "rust")

IGNORED = re.compile(
    r"(\.md$|^docs/|^LICENSE$|^NOTICE$|^\.gitignore$|^\.editorconfig$"
    r"|^\.pre-commit-config\.yaml$|^\.github/dependabot\.yml$|^\.github/ISSUE_TEMPLATE/"
    r"|^\.github/CODEOWNERS$|^\.github/rulesets/"
    r"|^\.release-please-manifest\.json$|^release-please-config\.json$|^CHANGELOG\.md$"
    r"|^\.github/workflows/(release|scorecard|claude-product-review|pr-title|fuzz)\.yml$)"
)
# Files every part of the build reads: change one and everything is tested.
SHARED = re.compile(
    r"^(Makefile$|config\.yaml$|\.env\.example$|\.audit-allowlist\.json$|sonar-project\.properties$"
    r"|policy/|data/splits/|\.github/workflows/ci\.yml$)"
)
MODULES = {
    "crates/": {"rust"},
    # Plugin versions and generated code: the proto check fails if go/gen is stale.
    "go/go.mod": {"go", "proto"},
    "go/go.sum": {"go", "proto"},
    "go/gen/": {"go", "proto"},
    "go/": {"go"},
    "training/": {"python"},
    ".github/scripts/": {"ci"},
    "proto/": {"proto", "rust", "go"},
}


def decide(files: list[str], full: bool = False) -> tuple[bool, list[str]]:
    """Return (run_full, targets) for a list of changed paths."""
    if full:
        return True, list(ALL_TARGETS)
    targets: set[str] = set()
    for path in (line.strip() for line in files):
        if not path or IGNORED.search(path):
            continue
        if SHARED.search(path):
            return True, list(ALL_TARGETS)
        module = next((names for prefix, names in MODULES.items() if path.startswith(prefix)), None)
        if module is None:
            return True, list(ALL_TARGETS)
        targets |= module
    return False, sorted(targets)


def main() -> None:
    full = "--full" in sys.argv[1:]
    files = [] if full else sys.stdin.read().splitlines()
    run_full, targets = decide(files, full)
    print(f"run_full={str(run_full).lower()}")
    print(f"targets={json.dumps(targets, separators=(',', ':'))}")


if __name__ == "__main__":
    main()
