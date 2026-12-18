import json

import pytest

import claude_threads as ct

SHA = "a" * 40
MINE_OPEN = "PRRT_claudeOpen1"
MINE_DONE = "PRRT_claudeDone1"
THEIRS = "PRRT_personOpen1"


def node(tid, login, resolved=False, body="🎯 Issue fit: missing X"):
    return {
        "id": tid,
        "isResolved": resolved,
        "path": "a.py",
        "line": 3,
        "comments": {"nodes": [{"body": body, "author": {"login": login}}]},
    }


NODES = [
    node(MINE_OPEN, "claude"),
    node(MINE_DONE, "claude", resolved=True),
    node(THEIRS, "Kishor-git22"),
]


@pytest.fixture
def github(monkeypatch):
    """Fake GitHub: records every GraphQL call; nothing goes over the network."""
    calls = []

    def fake(token, query, variables):
        calls.append((query, variables))
        if "reviewThreads" in query:
            return {
                "repository": {
                    "pullRequest": {
                        "reviewThreads": {"pageInfo": {"hasNextPage": False}, "nodes": NODES}
                    }
                }
            }
        return {}

    monkeypatch.setattr(ct, "graphql", fake)
    monkeypatch.setenv("GH_TOKEN", "test-token")
    monkeypatch.setenv("REPO", "Kishor-git22/image-regonization")
    monkeypatch.setenv("PR", "7")
    monkeypatch.setenv("SHA", SHA)
    return calls


def test_only_claudes_threads_are_listed_and_only_open_ones(github, capsys):
    assert ct.main(["list"]) == 0
    listed = json.loads(capsys.readouterr().out.split("\n]")[0] + "\n]")
    assert [t["id"] for t in listed] == [MINE_OPEN]
    assert listed[0]["finding"] == "🎯 Issue fit: missing X"


def test_resolve_replies_with_the_commit_then_resolves(github):
    assert ct.main(["resolve", MINE_OPEN]) == 0
    mutations = [(q, v) for q, v in github if "mutation" in q]
    assert [v for _, v in mutations] == [
        {"thread": MINE_OPEN, "body": "✅ Fixed in aaaaaaa."},
        {"thread": MINE_OPEN},
    ]
    assert (
        "addPullRequestReviewThreadReply" in mutations[0][0]
        and "resolveReviewThread" in mutations[1][0]
    )


def test_still_open_replies_with_a_cleaned_reason_and_does_not_resolve(github):
    assert ct.main(["still-open", MINE_OPEN, "needs <b>X</b>\nfor @someone"]) == 0
    mutations = [(q, v) for q, v in github if "mutation" in q]
    assert len(mutations) == 1 and "resolveReviewThread" not in mutations[0][0]
    assert mutations[0][1]["body"] == "⏳ Still open: needs &lt;b&gt;X&lt;/b&gt; for @​someone"


@pytest.mark.parametrize(
    "thread",
    [THEIRS, MINE_DONE, "PRRT_notOnThisPR", "x; rm -rf /", "PRRT_" + "a" * 200],
)
@pytest.mark.parametrize("command", ["resolve", "still-open"])
def test_other_peoples_closed_or_foreign_threads_are_refused(github, command, thread):
    args = [command, thread] + (["reason"] if command == "still-open" else [])
    with pytest.raises(SystemExit, match="refused"):
        ct.main(args)
    assert not [q for q, _ in github if "mutation" in q]


@pytest.mark.parametrize(
    "args", [[], ["list", "extra"], ["resolve"], ["still-open", MINE_OPEN], ["delete", MINE_OPEN]]
)
def test_anything_else_is_refused(github, args):
    with pytest.raises(SystemExit, match="usage"):
        ct.main(args)
    assert not [q for q, _ in github if "mutation" in q]


@pytest.mark.parametrize(("name", "value"), [("REPO", "a/b; echo"), ("SHA", "not-a-sha")])
def test_bad_environment_is_refused(github, monkeypatch, name, value):
    monkeypatch.setenv(name, value)
    with pytest.raises(SystemExit, match="unexpected REPO or SHA"):
        ct.main(["list"])


def test_values_go_as_variables_never_into_the_query():
    for query in (ct.THREADS, ct.REPLY, ct.RESOLVE):
        assert "$" in query and "{" in query
        assert "PRRT_" not in query and "Fixed in" not in query and "Still open" not in query


def test_an_empty_or_long_reason_is_handled():
    assert ct.clean("   ") == "not fixed yet"
    assert len(ct.clean("x" * 1000)) == ct.REASON_LIMIT


def test_list_follows_every_page(monkeypatch):
    pages = iter(
        [
            {
                "repository": {
                    "pullRequest": {
                        "reviewThreads": {
                            "pageInfo": {"hasNextPage": True, "endCursor": "c1"},
                            "nodes": [NODES[0]],
                        }
                    }
                }
            },
            {
                "repository": {
                    "pullRequest": {
                        "reviewThreads": {"pageInfo": {"hasNextPage": False}, "nodes": [NODES[2]]}
                    }
                }
            },
        ]
    )
    seen = []

    def fake(token, query, variables):
        seen.append(variables["after"])
        return next(pages)

    monkeypatch.setattr(ct, "graphql", fake)
    assert [n["id"] for n in ct.all_threads("t", "o", "r", 7)] == [MINE_OPEN, THEIRS]
    assert seen == [None, "c1"]
