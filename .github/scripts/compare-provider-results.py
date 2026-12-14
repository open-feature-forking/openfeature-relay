#!/usr/bin/env python3
"""Per-scenario results of a flagd provider's own suites, and the comparison of two runs (#353).

usage: compare-provider-results.py cases junit|jest <report> > cases.tsv
       compare-provider-results.py compare <upstream.tsv> <relay.tsv>

`cases` turns a JUnit XML report (pytest, Maven surefire) or a jest JSON report into lines of "scenario<TAB>result", sorted,
where the result is passed, failed, skipped or mixed (some rows of a same-named outline passed, the rest were skipped). `compare` takes two such files (the Java script writes the same shape, with the
test class as a first column) and fails when the sets of passed scenarios differ, or when a run passed nothing. A scenario that
fails on both sides is no difference. The comparison keys on the whole line but the last field.
"""
import json
import sys
import xml.etree.ElementTree as ET


def junit(path):
    cases = []
    for case in ET.parse(path).getroot().iter("testcase"):
        result = "passed"
        for tag in ("failure", "error", "skipped"):
            if case.find(tag) is not None:
                result = "skipped" if tag == "skipped" else "failed"
                break
        cases.append((f"{case.get('classname', '')}::{case.get('name', '')}", result))
    return cases


def jest(path):
    with open(path, encoding="utf-8") as stream:
        report = json.load(stream)
    status = {"passed": "passed", "failed": "failed"}
    return [
        (f"{suite.get('name', '').rsplit('/', 1)[-1]}::{case.get('fullName') or case.get('title', '')}",
         status.get(case.get("status"), "skipped"))
        for suite in report.get("testResults", [])
        for case in suite.get("assertionResults", [])
    ]


def grouped(cases):
    """Merges scenarios that share a name (outline rows, retries): the key carries how many there are, and the result is
    passed only when every one passed, skipped when every one was, failed when one failed and mixed when some passed and the rest
    were skipped (outline rows that a tag filter skips), so the order of the report does not matter."""
    by_name = {}
    for name, result in cases:
        by_name.setdefault(name, []).append(result)
    return sorted(
        (f"{name} [{len(results)}]", "passed" if all(r == "passed" for r in results) else
         "skipped" if all(r == "skipped" for r in results) else
         "failed" if "failed" in results else "mixed")
        for name, results in by_name.items())


def read(path):
    """Returns the scenarios a tab separated results file passed and all it names."""
    passed, names = set(), set()
    with open(path, encoding="utf-8") as stream:
        for line in stream:
            fields = line.rstrip("\n").split("\t")
            if len(fields) < 2:
                continue
            name = "\t".join(fields[:-1])
            names.add(name)
            if fields[-1] == "passed":
                passed.add(name)
    return passed, names


def compare(upstream_path, relay_path, out=sys.stdout):
    (upstream, upstream_all), (relay, relay_all) = read(upstream_path), read(relay_path)
    print(f"- upstream image: {len(upstream)} of {len(upstream_all)} scenarios passed", file=out)
    print(f"- relay testbed: {len(relay)} of {len(relay_all)} scenarios passed", file=out)
    problems = []
    for side, ok in (("upstream image", upstream), ("relay testbed", relay)):
        if not ok:
            problems.append(f"the {side} run passed no scenario")
    for name in sorted(upstream - relay):
        problems.append(f"passes on the upstream image and not on the relay testbed: {name}")
    for name in sorted(relay - upstream):
        problems.append(f"passes on the relay testbed and not on the upstream image: {name}")
    for problem in problems:
        print(problem, file=out)
    return 1 if problems else 0


def main(argv):
    if len(argv) == 4 and argv[1] == "cases" and argv[2] in ("junit", "jest"):
        for name, result in grouped((junit if argv[2] == "junit" else jest)(argv[3])):
            print(f"{name}\t{result}")
        return 0
    if len(argv) == 4 and argv[1] == "compare":
        return compare(argv[2], argv[3])
    print(__doc__)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
