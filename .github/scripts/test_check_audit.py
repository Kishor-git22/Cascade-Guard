import json
from datetime import date

import pytest

from check_audit import main

TODAY = date(2026, 11, 10)
VULNERABLE = {
    "dependencies": [
        {"name": "safe", "version": "1.0", "vulns": []},
        {
            "name": "risky",
            "version": "2.0",
            "vulns": [
                {"id": "PYSEC-2026-1", "aliases": ["GHSA-aaaa-bbbb-cccc"], "fix_versions": ["2.1"]}
            ],
        },
    ]
}


@pytest.fixture(autouse=True)
def in_tmp(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)


@pytest.fixture
def files(tmp_path):
    def write(report, allowlist=None):
        report_path = tmp_path / "audit.json"
        report_path.write_text(report if isinstance(report, str) else json.dumps(report))
        allowlist_path = tmp_path / "allow.json"
        if allowlist is not None:
            allowlist_path.write_text(json.dumps({"allowlist": allowlist}))
        return [str(report_path), str(allowlist_path)]

    return write


def test_no_vulnerabilities_passes(files, capsys):
    assert (
        main(files({"dependencies": [{"name": "safe", "version": "1", "vulns": []}]}), TODAY) == 0
    )
    assert "No unallowed vulnerabilities in 1 dependencies" in capsys.readouterr().out


def test_an_unlisted_vulnerability_fails_and_names_the_fix(files, capsys):
    assert main(files(VULNERABLE, {}), TODAY) == 1
    out = capsys.readouterr().out
    assert "risky 2.0: PYSEC-2026-1" in out
    assert "fixed in 2.1" in out


def test_a_missing_allowlist_file_is_treated_as_empty(files):
    assert main(files(VULNERABLE), TODAY) == 1


@pytest.mark.parametrize("key", ["PYSEC-2026-1", "GHSA-aaaa-bbbb-cccc"])
def test_an_allowed_advisory_passes_by_id_or_alias(files, capsys, key):
    allowlist = {key: {"added": "2026-11-01", "expires": "2026-11-20", "reason": "no fix yet"}}
    assert main(files(VULNERABLE, allowlist), TODAY) == 0
    assert "allowed until 2026-11-20" in capsys.readouterr().out


def test_an_expired_allowance_fails(files, capsys):
    allowlist = {"PYSEC-2026-1": {"added": "2026-10-20", "expires": "2026-11-09"}}
    assert main(files(VULNERABLE, allowlist), TODAY) == 1
    assert "allowance expired on 2026-11-09" in capsys.readouterr().out


def test_an_allowance_longer_than_30_days_fails(files, capsys):
    allowlist = {"PYSEC-2026-1": {"added": "2026-11-01", "expires": "2026-12-31"}}
    assert main(files(VULNERABLE, allowlist), TODAY) == 1
    assert "more than 30 days" in capsys.readouterr().out


def test_an_allowance_without_dates_fails(files):
    assert main(files(VULNERABLE, {"PYSEC-2026-1": {"reason": "trust me"}}), TODAY) == 1


@pytest.mark.parametrize(
    "report", ["", "not json", "[]", '{"error": "network"}', '{"dependencies": "x"}']
)
def test_an_invalid_report_fails_closed(files, capsys, report):
    assert main(files(report, {}), TODAY) == 1
    assert "did not produce a valid report" in capsys.readouterr().out


def test_a_missing_report_fails_closed(tmp_path):
    assert main([str(tmp_path / "absent.json"), str(tmp_path / "allow.json")], TODAY) == 1


@pytest.mark.parametrize("bad", ["../audit.json", "/etc/passwd"])
def test_paths_outside_the_workdir_are_refused(tmp_path, capsys, bad):
    (tmp_path / "allow.json").write_text("{}")
    assert main([bad, "allow.json"], TODAY) == 1
    assert main(["allow.json", bad], TODAY) == 1
    assert "refused path" in capsys.readouterr().out
