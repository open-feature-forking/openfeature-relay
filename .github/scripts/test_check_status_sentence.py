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


if __name__ == "__main__":
    unittest.main()
