"""Direct tests for security.read_regular, the single gate every config,
admission, prompt and model-metadata read passes through."""

import os
from pathlib import Path
import tempfile
import unittest

from nexal_mlx.security import Rejected, read_regular


class ReadRegularTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()

    def file(self, data=b"abc", mode=0o600, name="input"):
        path = self.root / name
        path.write_bytes(data)
        path.chmod(mode)
        return path

    def test_reads_owner_file_up_to_the_exact_limit(self):
        self.assertEqual(read_regular(self.file(b"x" * 8), 8), b"x" * 8)
        self.assertEqual(read_regular(self.file(b"", name="empty"), 0), b"")

    def test_one_byte_over_the_limit_is_refused(self):
        with self.assertRaisesRegex(Rejected, "bounded regular file"):
            read_regular(self.file(b"x" * 9), 8)

    def test_group_or_world_writable_file_is_refused(self):
        for mode in (0o620, 0o602, 0o666):
            with self.subTest(mode=oct(mode)):
                with self.assertRaisesRegex(Rejected, "not writable by other users"):
                    read_regular(self.file(mode=mode), 64)

    def test_private_requires_no_group_or_other_access(self):
        self.assertEqual(read_regular(self.file(mode=0o600), 64, private=True), b"abc")
        self.assertEqual(read_regular(self.file(mode=0o400, name="ro"), 64, private=True), b"abc")
        for mode in (0o640, 0o604, 0o610):
            with self.subTest(mode=oct(mode)):
                with self.assertRaisesRegex(Rejected, "mode 0600"):
                    read_regular(self.file(mode=mode, name=f"m{mode:o}"), 64, private=True)
        # Without private, a world-readable (but not writable) file is fine.
        self.assertEqual(read_regular(self.file(mode=0o644, name="shared"), 64), b"abc")

    def test_directory_is_refused(self):
        directory = self.root / "dir"
        directory.mkdir(mode=0o700)
        # os.fdopen refuses a directory descriptor (EISDIR) before the
        # regular-file check runs; the CLI reports OSError as a rejection.
        with self.assertRaises(OSError):
            read_regular(directory, 64)

    @unittest.skipUnless(hasattr(os, "mkfifo"), "needs FIFOs")
    def test_fifo_is_refused_without_blocking_on_a_writer(self):
        # O_NONBLOCK lets the open return with no writer attached; without it
        # this test would hang instead of reaching the regular-file check.
        fifo = self.root / "fifo"
        os.mkfifo(fifo, 0o600)
        with self.assertRaisesRegex(Rejected, "bounded regular file"):
            read_regular(fifo, 64)

    @unittest.skipUnless(hasattr(os, "O_NOFOLLOW"), "needs O_NOFOLLOW")
    def test_final_symlink_is_not_followed(self):
        target = self.file()
        link = self.root / "link"
        link.symlink_to(target)
        # The open itself fails (ELOOP); the CLI reports OSError as a rejection.
        with self.assertRaises(OSError):
            read_regular(link, 64)


if __name__ == "__main__":
    unittest.main()
