#!/usr/bin/env python3
"""Fails when the spec says a status that is not the current one:

- a use case says "This use case is `X`" with an X that is not the first word of its **Status:** line;
- a page under the docs directory says "FR-027 stays `X`" (also NFR and C ids, "remains") and X is not the Status of
  that requirement in requirements.md. Only these two forms are checked, with the status in backticks; other
  phrasings ("is `X`", an unquoted status) are not.

Usage: check-status-sentence.py [docs-dir]   (default: docs)
spec_lint.py is vendored unmodified, so this check lives beside it.
"""
import pathlib
import re
import sys

STATUS = re.compile(r"^\*\*Status:\*\*\s*(\S+)", re.MULTILINE)
SENTENCE = re.compile(r"This use case is `([^`]+)`")
STAYS = re.compile(r"\b((?:N?FR|C)-\d+) (stays|remains) `([^`]+)`")
ROW = re.compile(r"^\|\s*((?:N?FR|C)-\d+)\s*\|.*\|\s*([^|]+?)\s*\|\s*$")


def requirement_statuses(text):
    """Maps each requirement id of the requirements table to its Status (the last cell of its row)."""
    found = {}
    for line in text.splitlines():
        row = ROW.match(line)
        if row:
            found[row.group(1)] = row.group(2).strip("*_`")
    return found


def stays_problems(path, text, statuses):
    out = []
    for number, line in enumerate(text.splitlines(), 1):
        for ident, verb, said in STAYS.findall(line):
            if ident in statuses and said != statuses[ident]:
                out.append(f"{path}:{number}: says {ident} {verb} `{said}`, but its Status in requirements.md is {statuses[ident]}")
    return out


def problems(path, text):
    status = STATUS.search(text)
    if not status:
        return []
    want = status.group(1).strip("*_`")
    out = []
    for number, line in enumerate(text.splitlines(), 1):
        for said in SENTENCE.findall(line):
            if said != want:
                out.append(f"{path}:{number}: says this use case is `{said}`, but its Status is {want}")
    return out


def main(argv):
    docs = pathlib.Path(argv[1] if len(argv) > 1 else "docs")
    found = []
    for path in sorted((docs / "use_cases").glob("UC-*.md")):
        found += problems(path, path.read_text(encoding="utf-8"))
    requirements = docs / "requirements.md"
    if requirements.exists():
        statuses = requirement_statuses(requirements.read_text(encoding="utf-8"))
        for path in sorted(docs.rglob("*.md")):
            if path != requirements:
                found += stays_problems(path, path.read_text(encoding="utf-8"), statuses)
    if found:
        print("\n".join(found))
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
