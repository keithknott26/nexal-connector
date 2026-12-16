"""Direct tests for the scalar contract helpers in security.py.

integer, schema_is and exact_keys gate every config, admission and receipt
field. They were only exercised through larger fixtures, so a regression that
let a JSON `true` or `1.0` through (Python compares both equal to 1) would not
have been pinned to the helper that is meant to refuse it.
"""

import unittest

from nexal_mlx.security import Rejected, digest, exact_keys, integer, schema_is


class IntegerTests(unittest.TestCase):
    def test_bounds_are_inclusive(self):
        self.assertEqual(integer(0), 0)
        self.assertEqual(integer(1 << 50), 1 << 50)
        self.assertEqual(integer(4, 4, 9), 4)
        self.assertEqual(integer(9, 4, 9), 9)

    def test_one_past_either_bound_is_refused(self):
        for value, low, high in ((-1, 0, 1 << 50), ((1 << 50) + 1, 0, 1 << 50), (3, 4, 9), (10, 4, 9)):
            with self.subTest(value=value):
                with self.assertRaisesRegex(Rejected, "approved bounds"):
                    integer(value, low, high)

    def test_non_int_spellings_are_refused_even_when_equal_in_python(self):
        for value in (True, False, 1.0, 4.0, "4", None, [4]):
            with self.subTest(value=value):
                with self.assertRaises(Rejected):
                    integer(value, 0, 9)

    def test_int_subclasses_other_than_bool_are_refused(self):
        class Wide(int):
            pass

        with self.assertRaises(Rejected):
            integer(Wide(4), 0, 9)


class SchemaIsTests(unittest.TestCase):
    def test_only_the_exact_integer_version_matches(self):
        self.assertTrue(schema_is(1))
        self.assertTrue(schema_is(2, 2))
        for value in (True, 1.0, "1", None, 0, 2):
            with self.subTest(value=value):
                self.assertFalse(schema_is(value))
        self.assertFalse(schema_is(1, 2))


class ExactKeysTests(unittest.TestCase):
    def test_exact_set_passes_regardless_of_order(self):
        exact_keys({"b": 1, "a": 2}, {"a", "b"})
        exact_keys({}, set())

    def test_missing_or_extra_fields_are_refused(self):
        for value in ({"a": 1}, {"a": 1, "b": 2, "c": 3}, {"a": 1, "c": 3}, {}):
            with self.subTest(value=value):
                with self.assertRaisesRegex(Rejected, "contract fields"):
                    exact_keys(value, {"a", "b"})


class DigestTests(unittest.TestCase):
    def test_lowercase_hex_sha256(self):
        self.assertEqual(digest(b""), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
        self.assertEqual(digest(b"abc"), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad")


if __name__ == "__main__":
    unittest.main()
