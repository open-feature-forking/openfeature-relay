#!/usr/bin/env python3
"""Tests of compare-provider-results.py: python3 .github/scripts/test_compare_provider_results.py"""
import contextlib
import importlib.util
import io
import json
import os
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("cpr", os.path.join(os.path.dirname(os.path.abspath(__file__)), "compare-provider-results.py"))
cpr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cpr)

JUNIT = """<testsuites><testsuite>
<testcase classname="a.B" name="one"/>
<testcase classname="a.B" name="two"><failure message="x"/></testcase>
<testcase classname="a.B" name="three"><skipped/></testcase>
<testcase classname="a.B" name="four"><error message="x"/></testcase>
</testsuite></testsuites>"""


class Test(unittest.TestCase):
    def write(self, text):
        handle = tempfile.NamedTemporaryFile("w", delete=False, encoding="utf-8")
        handle.write(text)
        handle.close()
        self.addCleanup(os.unlink, handle.name)
        return handle.name

    def test_junit_results(self):
        self.assertEqual(sorted(cpr.junit(self.write(JUNIT))),
                         [("a.B::four", "failed"), ("a.B::one", "passed"), ("a.B::three", "skipped"), ("a.B::two", "failed")])

    def test_jest_results(self):
        report = {"testResults": [{"name": "/x/rpc.spec.ts", "assertionResults": [
            {"fullName": "f s", "status": "passed"}, {"fullName": "g", "status": "failed"}, {"fullName": "h", "status": "pending"}]}]}
        self.assertEqual(cpr.jest(self.write(json.dumps(report))),
                         [("rpc.spec.ts::f s", "passed"), ("rpc.spec.ts::g", "failed"), ("rpc.spec.ts::h", "skipped")])

    def test_scenarios_with_one_name_are_counted_and_merged(self):
        self.assertEqual(cpr.grouped([("a", "passed"), ("a", "failed"), ("b", "passed"), ("b", "passed")]),
                         [("a [2]", "failed"), ("b [2]", "passed")])

    def test_passed_and_skipped_rows_of_an_outline_are_mixed_not_failed(self):
        self.assertEqual(cpr.grouped([("a", "passed"), ("a", "skipped"), ("b", "skipped"), ("c", "failed"), ("c", "skipped")]),
                         [("a [2]", "mixed"), ("b [1]", "skipped"), ("c [2]", "failed")])

    def cases(self, *rows):
        body = "<testsuite>" + "".join(
            '<testcase classname="c" name="%s">%s</testcase>' % (n, "<failure/>" if r == "failed" else "<skipped/>" if r == "skipped" else "")
            for n, r in rows) + "</testsuite>"
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            cpr.main(["", "cases", "junit", self.write(body)])
        return self.write(out.getvalue())

    def test_one_failed_row_of_an_outline_is_a_difference(self):
        upstream = self.cases(("o", "passed"), ("o", "passed"))
        relay = self.cases(("o", "passed"), ("o", "failed"))
        self.assertEqual(cpr.compare(upstream, relay, io.StringIO()), 1)

    def test_a_different_number_of_rows_is_a_difference(self):
        upstream = self.cases(("o", "passed"), ("o", "passed"), ("o", "passed"))
        relay = self.cases(("o", "passed"), ("o", "passed"))
        self.assertEqual(cpr.compare(upstream, relay, io.StringIO()), 1)
        self.assertNotEqual(open(upstream).read(), open(relay).read())

    def test_skipped_against_passed_is_a_difference(self):
        upstream = self.cases(("a", "passed"), ("b", "passed"))
        relay = self.cases(("a", "passed"), ("b", "skipped"))
        self.assertEqual(cpr.compare(upstream, relay, io.StringIO()), 1)

    def run_compare(self, upstream, relay):
        out = io.StringIO()
        status = cpr.compare(self.write(upstream), self.write(relay), out)
        return status, out.getvalue()

    def test_identical_pass_sets_are_green_even_with_the_same_failure(self):
        status, _ = self.run_compare("c\ta\tpassed\nc\tb\tfailed\n", "c\ta\tpassed\nc\tb\tfailed\n")
        self.assertEqual(status, 0)

    def test_a_scenario_that_passes_on_one_side_only_is_a_difference_either_way(self):
        status, text = self.run_compare("c\ta\tpassed\nc\tb\tpassed\n", "c\ta\tpassed\nc\tb\tfailed\n")
        self.assertEqual(status, 1)
        self.assertIn("not on the relay testbed: c\tb", text)
        status, text = self.run_compare("c\ta\tpassed\nc\tb\tfailed\n", "c\ta\tpassed\nc\tb\tpassed\n")
        self.assertEqual(status, 1)
        self.assertIn("not on the upstream image: c\tb", text)

    def test_a_run_that_passed_nothing_fails(self):
        status, text = self.run_compare("", "")
        self.assertEqual(status, 1)
        self.assertIn("upstream image run passed no scenario", text)
        self.assertIn("relay testbed run passed no scenario", text)


if __name__ == "__main__":
    unittest.main()
