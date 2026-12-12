"""Tests of check-status-sentence.py."""
import importlib.util
import pathlib
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).parent / "check-status-sentence.py"
spec = importlib.util.spec_from_file_location("check_status_sentence", SCRIPT)
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)


class StatusSentence(unittest.TestCase):
    def test_matching_sentence_passes(self):
        text = "**Status:** Tested  \n\nThis use case is `Tested`: all of it.\n"
        self.assertEqual(check.problems("UC-1.md", text), [])

    def test_stale_sentence_fails(self):
        text = "**Status:** Tested  \n\nThis use case is `Implemented`: all of it.\n"
        found = check.problems("UC-1.md", text)
        self.assertEqual(len(found), 1)
        self.assertIn("UC-1.md:3", found[0])

    def test_status_with_suffix_uses_first_word(self):
        text = "**Status:** Draft — Deferred  \nThis use case is `Draft`.\n"
        self.assertEqual(check.problems("UC-1.md", text), [])

    def test_no_sentence_passes(self):
        self.assertEqual(check.problems("UC-1.md", "**Status:** Implemented  \n"), [])

    def test_main_reads_use_case_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = pathlib.Path(tmp) / "use_cases"
            folder.mkdir()
            (folder / "UC-001-x.md").write_text("**Status:** Tested\nThis use case is `Implemented`.\n", encoding="utf-8")
            self.assertEqual(check.main(["x", tmp]), 1)
            (folder / "UC-001-x.md").write_text("**Status:** Tested\nThis use case is `Tested`.\n", encoding="utf-8")
            self.assertEqual(check.main(["x", tmp]), 0)


REQUIREMENTS = "| FR-027 | Serve Vendor Flags | As an Operator, I want it. | Low | Implemented |\n| NFR-001 | Performance | No rise. | Performance | High | Verified |\n"


class StaysSentence(unittest.TestCase):
    def test_statuses_are_read_from_the_last_cell(self):
        self.assertEqual(check.requirement_statuses(REQUIREMENTS), {"FR-027": "Implemented", "NFR-001": "Verified"})

    def test_matching_stays_passes(self):
        statuses = check.requirement_statuses(REQUIREMENTS)
        self.assertEqual(check.stays_problems("p.md", "FR-027 stays `Implemented`.\n", statuses), [])

    def test_stale_stays_fails(self):
        statuses = check.requirement_statuses(REQUIREMENTS)
        found = check.stays_problems("p.md", "x\nNFR-001 stays `In Progress` until then.\n", statuses)
        self.assertEqual(len(found), 1)
        self.assertIn("p.md:2", found[0])

    def test_unknown_id_and_other_subjects_are_ignored(self):
        statuses = check.requirement_statuses(REQUIREMENTS)
        self.assertEqual(check.stays_problems("p.md", "FR-999 stays `X`. A test case stays `Draft`.\n", statuses), [])

    def test_main_checks_every_page_against_requirements(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = pathlib.Path(tmp)
            (root / "use_cases").mkdir()
            (root / "requirements.md").write_text(REQUIREMENTS, encoding="utf-8")
            page = root / "status.md"
            page.write_text("NFR-001 stays `In Progress`.\n", encoding="utf-8")
            self.assertEqual(check.main(["x", tmp]), 1)
            page.write_text("NFR-001 stays `Verified`.\n", encoding="utf-8")
            self.assertEqual(check.main(["x", tmp]), 0)


if __name__ == "__main__":
    unittest.main()
