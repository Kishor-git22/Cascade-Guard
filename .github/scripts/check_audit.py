"""Fail on any known vulnerability in our dependencies that is not on the allow-list.

    pip-audit -r requirements.txt -f json -o audit.json
    python .github/scripts/check_audit.py audit.json .audit-allowlist.json

The allow-list is for advisories with no fix available yet. Each entry needs an `added`
and an `expires` date at most 30 days apart, so nothing is waved through indefinitely:

    {"allowlist": {"GHSA-xxxx-xxxx-xxxx": {"added": "2026-11-10", "expires": "2026-12-01",
                                           "reason": "no fixed release yet"}}}

Fails closed: a missing or malformed report is a failure, never a pass.
"""

import json
import sys
from datetime import date
from pathlib import Path

MAX_ALLOW_DAYS = 30


def load_report(path: Path) -> list[dict]:
    """The dependencies listed in a pip-audit JSON report. Raises if it is not one."""
    report = json.loads(path.read_text())
    dependencies = report.get("dependencies") if isinstance(report, dict) else None
    if not isinstance(dependencies, list):
        raise ValueError("not a pip-audit report")
    return dependencies


def problem_with_allowance(entry: dict | None, today: date) -> str | None:
    """Why an allow-list entry does not cover an advisory, or None if it does."""
    if not entry or "added" not in entry or "expires" not in entry:
        return "not on the allow-list"
    added, expires = date.fromisoformat(entry["added"]), date.fromisoformat(entry["expires"])
    if (expires - added).days > MAX_ALLOW_DAYS:
        return f"allowed for more than {MAX_ALLOW_DAYS} days ({added} to {expires})"
    if today > expires:
        return f"allowance expired on {expires}"
    return None


def check(dependencies: list[dict], allowlist: dict, today: date) -> tuple[list[str], list[str]]:
    """Return (blocked, allowed) messages, one per vulnerable package and advisory."""
    blocked, allowed = [], []
    for dependency in dependencies:
        for vulnerability in dependency.get("vulns", []):
            ids = [vulnerability["id"], *vulnerability.get("aliases", [])]
            entry = next((allowlist[i] for i in ids if i in allowlist), None)
            label = f"{dependency['name']} {dependency.get('version', '?')}: {vulnerability['id']}"
            problem = problem_with_allowance(entry, today)
            if problem:
                fixes = ", ".join(vulnerability.get("fix_versions", [])) or "none yet"
                blocked.append(f"{label} ({problem}; fixed in {fixes})")
            else:
                allowed.append(f"{label} (allowed until {entry['expires']})")
    return blocked, allowed


def inside_workdir(arg: str) -> Path:
    """The path, resolved; refuses anything outside the current directory (path traversal)."""
    root = Path.cwd().resolve()
    path = (root / arg).resolve()
    if not path.is_relative_to(root):
        raise ValueError(f"{arg!r} is outside {root}")
    return path


def main(argv: list[str], today: date | None = None) -> int:
    try:
        report_path, allowlist_path = inside_workdir(argv[0]), inside_workdir(argv[1])
    except ValueError as exc:
        print(f"::error::refused path: {exc}")
        return 1
    try:
        dependencies = load_report(report_path)
    except (OSError, ValueError) as exc:
        print(f"::error::pip-audit did not produce a valid report ({exc}), so the audit fails")
        return 1
    allowlist = (
        json.loads(allowlist_path.read_text()).get("allowlist", {})
        if allowlist_path.exists()
        else {}
    )
    blocked, allowed = check(dependencies, allowlist, today or date.today())
    for message in allowed:
        print(f"Allowed: {message}")
    for message in blocked:
        print(f"::error::Vulnerable dependency: {message}")
    if blocked:
        return 1
    print(f"No unallowed vulnerabilities in {len(dependencies)} dependencies.")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
