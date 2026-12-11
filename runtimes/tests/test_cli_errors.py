"""The CLI's stderr contract: fixed error codes, no paths, prompts or tracebacks."""

import contextlib
import io
import json
import unittest
from unittest.mock import patch

from nexal_mlx import cli


def run(argv):
    stdout, stderr = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
        code = cli.main(argv)
    return code, stdout.getvalue(), stderr.getvalue()


class CLIErrorRedaction(unittest.TestCase):
    SECRET = "/Users/owner/private/prompt-SECRET.txt"

    def assert_error(self, argv, want_code, want_error, want_message):
        code, stdout, stderr = run(argv)
        self.assertEqual(code, want_code)
        self.assertEqual(stdout, "", "no partial result on failure")
        self.assertEqual(stderr.count("\n"), 1, "exactly one JSON line, no traceback")
        error = json.loads(stderr)["error"]
        self.assertEqual(error["code"], want_error)
        self.assertEqual(error["message"], want_message)
        self.assertNotIn("SECRET", stderr)
        self.assertNotIn("Traceback", stderr)

    def test_os_error_is_a_rejection_without_its_path(self):
        error = FileNotFoundError(2, "No such file or directory", self.SECRET)
        with patch.object(cli, "probe", side_effect=error):
            self.assert_error(["probe"], 2, "RUNTIME_REJECTED",
                              "local input or runtime unavailable")

    def test_unicode_error_is_a_rejection_without_its_input(self):
        error = UnicodeDecodeError("utf-8", b"SECRET\xff", 6, 7, "invalid start byte")
        with patch.object(cli, "probe", side_effect=error):
            self.assert_error(["probe"], 2, "RUNTIME_REJECTED",
                              "local input or runtime unavailable")

    def test_unexpected_exception_is_a_generic_failure(self):
        with patch.object(cli, "infer", side_effect=RuntimeError("leaked " + self.SECRET)):
            self.assert_error(["infer", "--config", "/c", "--admission", "/a",
                               "--prompt-file", self.SECRET], 3, "RUNTIME_FAILED",
                              "approved runtime failed; inspect locally without customer data")

    def test_ring_smoke_without_opt_in_is_rejected_before_reading_files(self):
        with patch("nexal_mlx.ring.validate_hostfile") as validate:
            self.assert_error(["ring-smoke", "--config", self.SECRET, "--hostfile", self.SECRET,
                               "--hostfile-sha256", "0" * 64, "--rank", "0"], 2,
                              "RUNTIME_REJECTED",
                              "explicit experimental trusted-LAN opt-in is required")
        validate.assert_not_called()

    def test_infer_forwards_only_the_parsed_arguments(self):
        with patch.object(cli, "infer", return_value={"ok": True}) as infer:
            code, stdout, stderr = run(["infer", "--config", "/c", "--admission", "/a",
                                        "--prompt-file", "/p", "--max-tokens", "7"])
        self.assertEqual((code, stderr), (0, ""))
        self.assertEqual(json.loads(stdout), {"ok": True})
        infer.assert_called_once_with("/c", "/a", "/p", 7)


if __name__ == "__main__":
    unittest.main()
