"""Claude's own review threads on one pull request: list, mark fixed, mark still open.

Called by Claude in the "Claude product review" workflow on every push, so it can re-check the
inline findings it posted before: a fixed one gets a "✅ Fixed in <commit>" reply and is resolved,
an unfixed one gets a "⏳ Still open: <reason>" reply. Claude approves only when `list` is empty.

Usage (PR, REPO and SHA come from the workflow step's environment, never from Claude; the token
is the one the Claude action already gives its gh commands, so replies come from claude[bot]):
    python3 .github/scripts/claude_threads.py list
    python3 .github/scripts/claude_threads.py resolve <thread-id>
    python3 .github/scripts/claude_threads.py still-open <thread-id> <reason>

It only ever touches threads that claude[bot] started on this pull request; anything else is
refused. Values reach GitHub as GraphQL variables, never pasted into the query.
"""

from __future__ import annotations

import json
import os
import re
import sys
import urllib.request

GRAPHQL = "https://api.github.com/graphql"
CLAUDE = "claude"  # GraphQL login of claude[bot]
THREAD_ID = re.compile(r"PRRT_[A-Za-z0-9_-]{4,80}")
REASON_LIMIT = 300

THREADS = """
query($owner: String!, $name: String!, $pr: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $pr) {
      reviewThreads(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved path line
          comments(first: 1) { nodes { body author { login } } }
        }
      }
    }
  }
}"""
REPLY = """
mutation($thread: ID!, $body: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $thread, body: $body}) {
    comment { id }
  }
}"""
RESOLVE = """
mutation($thread: ID!) {
  resolveReviewThread(input: {threadId: $thread}) { thread { isResolved } }
}"""


def clean(text: str, limit: int = REASON_LIMIT) -> str:
    """Claude's reason as plain one-line text: no control characters, mentions or markup."""
    value = re.sub(r"[\x00-\x1f\x7f]+", " ", text).strip()[:limit]
    value = value.replace("<", "&lt;").replace(">", "&gt;").replace("@", "@​")
    return value or "not fixed yet"


def claude_threads(nodes: list[dict]) -> list[dict]:
    """The threads claude[bot] started: open and closed."""
    found = []
    for node in nodes:
        first = (node.get("comments", {}).get("nodes") or [{}])[0]
        if (first.get("author") or {}).get("login") == CLAUDE:
            found.append(
                {
                    "id": node["id"],
                    "resolved": bool(node.get("isResolved")),
                    "path": node.get("path"),
                    "line": node.get("line"),
                    "finding": first.get("body", ""),
                }
            )
    return found


def check_thread(thread_id: str, mine: list[dict]) -> None:
    """Refuse a thread id that isn't an open Claude thread on this pull request."""
    if not THREAD_ID.fullmatch(thread_id):
        raise SystemExit(f"refused: {thread_id!r} is not a review thread id")
    if not any(t["id"] == thread_id and not t["resolved"] for t in mine):
        raise SystemExit("refused: not an open claude[bot] thread on this pull request")


def graphql(token: str, query: str, variables: dict) -> dict:
    body = json.dumps({"query": query, "variables": variables}).encode()
    headers = {
        "Authorization": f"Bearer {token}",
        "Content-Type": "application/json",
        "User-Agent": "cascadeguard-ci",
    }
    request = urllib.request.Request(GRAPHQL, data=body, headers=headers, method="POST")
    # GRAPHQL is a fixed https URL; nothing from the input reaches it.
    with urllib.request.urlopen(request, timeout=30) as response:  # noqa: S310  # nosec B310
        data = json.loads(response.read())
    if data.get("errors"):
        raise SystemExit(
            f"GitHub refused the request: {data['errors'][0].get('message', 'unknown error')}"
        )
    return data["data"]


def all_threads(token: str, owner: str, name: str, pr: int) -> list[dict]:
    nodes, after = [], None
    while True:
        page = graphql(token, THREADS, {"owner": owner, "name": name, "pr": pr, "after": after})
        threads = page["repository"]["pullRequest"]["reviewThreads"]
        nodes += threads["nodes"]
        if not threads["pageInfo"]["hasNextPage"]:
            return nodes
        after = threads["pageInfo"]["endCursor"]


def main(argv: list[str]) -> int:
    token = os.environ.get("GH_TOKEN") or os.environ["GITHUB_TOKEN"]
    repo, pr, sha = os.environ["REPO"], int(os.environ["PR"]), os.environ["SHA"]
    if not re.fullmatch(r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", repo) or not re.fullmatch(
        r"[0-9a-f]{40}", sha
    ):
        raise SystemExit("unexpected REPO or SHA")
    owner, name = repo.split("/")
    mine = claude_threads(all_threads(token, owner, name, pr))

    command = argv[0] if argv else ""
    if command == "list" and len(argv) == 1:
        open_threads = [t for t in mine if not t["resolved"]]
        print(json.dumps(open_threads, ensure_ascii=False, indent=1))
        print(f"{len(open_threads)} open claude[bot] thread(s)", file=sys.stderr)
        return 0
    if command == "resolve" and len(argv) == 2:
        check_thread(argv[1], mine)
        graphql(token, REPLY, {"thread": argv[1], "body": f"✅ Fixed in {sha[:7]}."})
        graphql(token, RESOLVE, {"thread": argv[1]})
        print("resolved")
        return 0
    if command == "still-open" and len(argv) == 3:
        check_thread(argv[1], mine)
        graphql(token, REPLY, {"thread": argv[1], "body": f"⏳ Still open: {clean(argv[2])}"})
        print("replied")
        return 0
    raise SystemExit(
        "usage: claude_threads.py list | resolve <thread-id> | still-open <thread-id> <reason>"
    )


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
