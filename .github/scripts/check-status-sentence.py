#!/usr/bin/env python3
"""Fails when a use case says "This use case is `X`" with an X that is not the first word of its **Status:** line.

Usage: check-status-sentence.py [docs-dir]   (default: docs)
spec_lint.py is vendored unmodified, so this check lives beside it.
"""
import pathlib
import re
import sys

STATUS = re.compile(r"^\*\*Status:\*\*\s*(\S+)", re.MULTILINE)
SENTENCE = re.compile(r"This use case is `([^`]+)`")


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
    if found:
        print("\n".join(found))
    return 1 if found else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
