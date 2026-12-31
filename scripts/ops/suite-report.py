#!/usr/bin/env python3
"""Report the size of the test suite and the node time spent in test gates.

Prints one JSON object: go_tests and bats_tests (tests at --ref, in the git
repository of the current directory), gate_hours and arb_hours (hours of
completed node executions of ARB-* workflows) and gate_share (gate over ARB,
0 when there is no node time). Dates are UTC days: a node execution counts
when it started on or after --from and before --to (--to is excluded).
The database is only read. A bad input exits 2.
"""

import argparse
import datetime
import json
import pathlib
import sqlite3
import subprocess
import sys

GATE_NODES = ("gates", "gates-part", "gates-full", "gates-red", "repeat-base", "repeat-head")


def fail(message):
    print(f"suite-report: {message}", file=sys.stderr)
    sys.exit(2)


def day(text):
    """text, if it is a YYYY-MM-DD date."""
    try:
        if datetime.date.fromisoformat(text).isoformat() == text:
            return text
    except ValueError:
        pass
    fail(f"not a YYYY-MM-DD date: {text!r}")


def git(*args):
    return subprocess.run(["git", *args], capture_output=True)


def count_lines(commit, pattern, files):
    """The number of lines matching pattern in the files of commit."""
    found = git("grep", "-a", "-h", "--no-color", "-E", pattern, commit, "--", f":(top){files}")
    if found.returncode not in (0, 1):  # 1: no match
        fail(f"git grep failed for {files}")
    return found.stdout.count(b"\n")


def node_hours(path, start, end):
    """(gate hours, all hours) of the ARB-* nodes started in [start, end)."""
    uri = pathlib.Path(path).resolve().as_uri() + "?mode=ro"
    marks = ",".join("?" * len(GATE_NODES))
    query = f"""
        SELECT TOTAL(CASE WHEN n.node_id IN ({marks}) THEN seconds END), TOTAL(seconds)
        FROM (SELECT node_id, instance_id, started_at,
                     (julianday(completed_at) - julianday(started_at)) * 86400 AS seconds
              FROM node_executions WHERE completed_at IS NOT NULL) AS n
        JOIN instances AS i ON i.id = n.instance_id
        WHERE substr(i.workflow_name, 1, 4) = 'ARB-'
          AND substr(n.started_at, 1, 10) >= ? AND substr(n.started_at, 1, 10) < ?"""
    try:
        db = sqlite3.connect(uri, uri=True)
        try:
            gate, total = db.execute(query, (*GATE_NODES, start, end)).fetchone()
        finally:
            db.close()
    except sqlite3.Error as error:
        fail(f"cannot read the database {path}: {error}")
    return gate / 3600, total / 3600


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--ref", required=True, help="git ref whose tests are counted")
    parser.add_argument("--db", required=True, help="Arbitron SQLite database file")
    parser.add_argument("--from", dest="start", metavar="DATE", required=True, help="first UTC day, YYYY-MM-DD")
    parser.add_argument("--to", dest="end", metavar="DATE", required=True, help="UTC day after the last, YYYY-MM-DD")
    args = parser.parse_args()
    start, end = day(args.start), day(args.end)

    resolved = git("rev-parse", "--verify", "--quiet", "--end-of-options", args.ref + "^{commit}")
    if resolved.returncode != 0:
        fail(f"unknown ref (or not a git repository): {args.ref!r}")
    commit = resolved.stdout.decode().strip()
    gate, total = node_hours(args.db, start, end)
    print(json.dumps({
        "go_tests": count_lines(commit, "^func Test", "*_test.go"),
        "bats_tests": count_lines(commit, "^@test", "*.bats"),
        "gate_hours": round(gate, 1),
        "arb_hours": round(total, 1),
        "gate_share": round(gate / total, 2) if total else 0,
    }))


if __name__ == "__main__":
    main()
