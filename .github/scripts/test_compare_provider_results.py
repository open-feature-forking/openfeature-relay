#!/usr/bin/env python3
"""Tests of compare-provider-results.py: python3 .github/scripts/test_compare_provider_results.py"""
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
