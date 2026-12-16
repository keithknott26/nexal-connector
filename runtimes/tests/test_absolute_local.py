"""Direct tests for absolute_local in security.py.

absolute_local admits every config, grant, prompt, receipt, hostfile and model
path. Only relative and URL-shaped strings were tested. The type, empty and NUL
checks matter on their own: without them Path() raises TypeError and resolve()
raises a plain ValueError for an embedded NUL, and the CLI reports neither as
the rejection it is.
"""

import os
from pathlib import Path
import tempfile
import unittest

from nexal_mlx.security import Rejected, absolute_local


class AbsoluteLocalTests(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        # realpath: on macOS the temporary directory sits behind /var -> /private/var.
        self.root = Path(os.path.realpath(self._tmp.name))
        self.file = self.root / "config.json"
        self.file.write_bytes(b"{}")

    def tearDown(self):
        self._tmp.cleanup()

    def test_canonical_existing_path_is_returned(self):
        self.assertEqual(absolute_local(str(self.file)), self.file)
        self.assertEqual(absolute_local(str(self.root)), self.root)

    def test_non_string_empty_and_nul_are_refused_as_rejections(self):
        for value in (None, 0, b"/tmp", self.file, [str(self.file)], "", str(self.file) + "\x00"):
            with self.subTest(value=value):
                with self.assertRaisesRegex(Rejected, "local absolute path is required"):
                    absolute_local(value)

    def test_traversal_inside_an_absolute_path_is_refused(self):
        (self.root / "sub").mkdir()
        with self.assertRaisesRegex(Rejected, "without symlinks or traversal"):
            absolute_local(f"{self.root}/sub/../config.json")

    def test_symlink_anywhere_in_the_path_is_refused(self):
        link = self.root / "link.json"
        link.symlink_to(self.file)
        linked_dir = self.root / "linked"
        linked_dir.symlink_to(self.root)
        for path in (link, linked_dir / "config.json"):
            with self.subTest(path=path):
                with self.assertRaisesRegex(Rejected, "without symlinks or traversal"):
                    absolute_local(str(path))

    def test_missing_path_raises_os_error_not_a_silent_pass(self):
        with self.assertRaises(FileNotFoundError):
            absolute_local(str(self.root / "absent.json"))


if __name__ == "__main__":
    unittest.main()
