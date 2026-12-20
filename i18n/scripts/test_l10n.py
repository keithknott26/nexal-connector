import contextlib
import io
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import l10n  # noqa: E402


class ParseTests(unittest.TestCase):
    def test_roundtrip_with_escapes_and_comments(self):
        text = '/* note */\n"a \\"q\\"" = "b\\nline";\n// c\n"k" = "v";'
        e = l10n.parse_strings(text)
        self.assertEqual(e[0], ('a "q"', "b\nline", "note"))
        self.assertEqual(e[1], ("k", "v", ""))
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "x.lproj", "Localizable.strings")
            l10n.write_strings(p, e)
            self.assertEqual(sorted(l10n.read_strings(p)), sorted(e))

    def test_carriage_return_survives_a_write_and_read(self):
        # Written raw, a CR is folded into LF by the text-mode read: the key no longer
        # matches the Swift source and "\r\n" in a translation becomes two line breaks.
        e = l10n.parse_strings('"a\\rb" = "c\\r\\nd";')
        self.assertEqual(e, [("a\rb", "c\r\nd", "")])
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "x.lproj", "Localizable.strings")
            l10n.write_strings(p, e)
            with open(p, "rb") as f:
                self.assertNotIn(b"\r", f.read())
            self.assertEqual(l10n.read_strings(p), e)

    def test_surrogate_pair_escape_is_one_character(self):
        # .strings escapes are UTF-16 code units. Left as two lone surrogates the emoji
        # never matched the Swift key and write_strings died with UnicodeEncodeError.
        e = l10n.parse_strings('"Hi \\uD83D\\uDE00!" = "Salut \\Ud83d\\Ude00\\u00e9";')
        self.assertEqual(e, [("Hi \U0001F600!", "Salut \U0001F600é", "")])
        with tempfile.TemporaryDirectory() as d:
            p = os.path.join(d, "x.lproj", "Localizable.strings")
            l10n.write_strings(p, e)
            self.assertEqual(l10n.read_strings(p), e)

    def test_unpaired_surrogate_escape_is_reported_with_line(self):
        for bad in ('"\\uD83D"', '"\\uD83Dx\\uDE00"', '"\\uD83D\\u0041"', '"\\uDE00"', '"\\uD83D\\uD83D"'):
            with self.assertRaises(l10n.StringsError, msg=bad) as ctx:
                l10n.parse_strings('"k" = "v";\n' + bad + ' = "v";')
            self.assertIn(":2:", str(ctx.exception))

    def test_bad_syntax_is_reported_with_line(self):
        with self.assertRaises(l10n.StringsError) as ctx:
            l10n.parse_strings('"a" = "b"\n"c" = "d";')
        self.assertIn(":2:", str(ctx.exception))
        with self.assertRaises(l10n.StringsError):
            l10n.parse_strings('"a" = "unterminated;')


class ExtractTests(unittest.TestCase):
    def lit(self, swift):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "V.swift"), "w") as f:
                f.write(swift)
            return l10n.extract_swift([d], d)

    def test_finds_ui_literals_and_skips_non_ui(self):
        found = self.lit('''
        Text("Connected")
        Label("Mesh runtime out of date", systemImage: "exclamationmark")
        Button("Check Now") {}
        Text(verbatim: "raw")
        Text(variable)
        Text("•")
        Text("\\(a)")
        let x = String(localized: "Update failed")
        .help("Copy the address")
        view.accessibilityIdentifier("do-not-translate")
        ''')
        self.assertEqual(set(found), {"Connected", "Mesh runtime out of date", "Check Now", "Update failed", "Copy the address"})

    def test_interpolation_becomes_placeholders(self):
        found = self.lit('Text("Version \\(updater.currentVersion) on \\(peers.count) peers")\nText("Hi \\(name(first: "x"))")')
        self.assertIn("Version %@ on %lld peers", found)
        self.assertIn("Hi %@", found)

    def test_escapes_and_multiline_skipped(self):
        found = self.lit('Text("Say \\"hi\\"")\nText("""\nmulti\n""")')
        self.assertEqual(set(found), {'Say "hi"'})

    def test_unicode_escapes_decoded_and_malformed_ones_skipped(self):
        found = self.lit(
            'Text("Caf\\u{E9} \\u{1F600} ok")\n'
            '// Text("bad \\u{zz}")\n'
            'Text("open \\u{41")\n'
            'Text("huge \\u{110000}")\n'
            'Text("half \\u{D800}")\n'
            'Text("long \\u{000000041}")\n'
            'Text("After")\n')
        self.assertEqual(set(found), {"Caf\u00e9 \U0001F600 ok", "After"})

    def test_tests_and_thirdparty_dirs_skipped(self):
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, "Tests"))
            with open(os.path.join(d, "Tests", "T.swift"), "w") as f:
                f.write('Text("Only in tests")')
            self.assertEqual(l10n.extract_swift([d], d), {})


class CheckTests(unittest.TestCase):
    def make(self, d, code, entries):
        l10n.write_strings(os.path.join(d, f"{code}.lproj", "Localizable.strings"), entries)

    def run_check(self, en, es):
        with tempfile.TemporaryDirectory() as d:
            self.make(d, "en", en)
            self.make(d, "es", es)
            t = {"strings": d, "plist": None}
            return l10n.check_target("t", t, [{"code": "es"}])

    def test_clean(self):
        e, w = self.run_check([("Hello %@", "Hello %@", "")], [("Hello %@", "Hola %@", "")])
        self.assertEqual((e, w), ([], []))

    def test_placeholder_mismatch_missing_and_empty(self):
        e, _ = self.run_check([("Hello %@", "Hello %@", ""), ("Bye", "Bye", "")], [("Hello %@", "Hola", "")])
        joined = "\n".join(e)
        self.assertIn("placeholders differ", joined)
        self.assertIn("missing key 'Bye'", joined)
        e, _ = self.run_check([("Bye", "Bye", "")], [("Bye", " ", "")])
        self.assertIn("empty translation", "\n".join(e))

    def test_reordered_positional_placeholders_are_allowed(self):
        # The translator brief asks for positional form when the order changes; the check
        # used to compare spellings, so "%2$lld" never matched the key's "%lld".
        en = [("%@ of %lld", "%@ of %lld", "")]
        for ok in ("%2$lld de %1$@", "%1$@ de %2$lld", "%@ de %lld", "%1$@: %2$lld (%1$@), 100%%"):
            e, _ = self.run_check(en, [("%@ of %lld", ok, "")])
            self.assertEqual(e, [], ok)
        e, _ = self.run_check(en, [("%@ of %lld", "%@ de %@", "")])
        self.assertTrue(e)

    def test_reorder_that_changes_an_argument_type_is_an_error(self):
        # Without positions the first specifier still takes the first argument, so these
        # would format the string as an integer (and the integer as an object) at run time.
        en = [("%@ of %lld", "%@ of %lld", "")]
        for bad in ("%lld de %@", "%1$lld de %2$@", "%1$@ de %1$@", "%1$@ de %3$lld", "%2$lld"):
            e, _ = self.run_check(en, [("%@ of %lld", bad, "")])
            self.assertEqual(len(e), 1, bad)
            self.assertIn("placeholders differ", e[0])
        e, _ = self.run_check(en, [("%@ of %lld", "%lld de %@", "")])
        self.assertIn("['%1$@', '%2$lld'] vs ['%1$lld', '%2$@']", e[0])

    def test_precision_and_width_specifiers_are_compared(self):
        # "%.1f" used to be invisible to the check, so dropping or retyping it passed.
        self.assertEqual(l10n.specifiers("%.1f GB of %1$05lld"), {1: {"f", "lld"}})
        self.assertEqual(l10n.specifiers("100% done, 5% off"), {})
        en = [("%.1f GB", "%.1f GB", "")]
        for ok in ("%.1f Go", "%1$.2f Go"):
            e, _ = self.run_check(en, [("%.1f GB", ok, "")])
            self.assertEqual(e, [], ok)
        for bad in ("Go", "%@ Go", "%.1lld Go"):
            e, _ = self.run_check(en, [("%.1f GB", bad, "")])
            self.assertEqual(len(e), 1, bad)
            self.assertIn("placeholders differ", e[0])

    def test_todo_is_warning_not_error_and_sync_adds_missing(self):
        with tempfile.TemporaryDirectory() as d:
            self.make(d, "en", [("A", "A", ""), ("B", "B", "")])
            self.make(d, "es", [("A", "Á", "")])
            t = {"strings": d, "plist": None}
            with contextlib.redirect_stdout(io.StringIO()):
                l10n.sync_target("t", t)
            entries = {k: (v, c) for k, v, c in l10n.read_strings(l10n.lproj(t, "es"))}
            self.assertEqual(entries["B"], ("B", l10n.TODO))
            self.assertEqual(entries["A"], ("Á", ""))
            e, w = l10n.check_target("t", t, [{"code": "es"}])
            self.assertEqual(e, [])
            self.assertTrue(any("TODO-TRANSLATE" in x for x in w))

    def test_obsolete_todo_keys_are_not_counted_as_untranslated(self):
        # "Old" is no longer in English; it is reported as obsolete, not as a string still
        # to translate. Counting it gave "2 of 1 strings still marked TODO-TRANSLATE".
        e, w = self.run_check([("A", "A", "")], [("A", "A", l10n.TODO), ("Old", "Old", l10n.TODO)])
        self.assertEqual(e, [])
        self.assertIn(f"t/es: 1 of 1 strings still marked {l10n.TODO}", w)
        self.assertTrue(any("obsolete key 'Old'" in x for x in w))
        _, w = self.run_check([("A", "A", "")], [("A", "Á", ""), ("Old", "Old", l10n.TODO)])
        self.assertFalse(any(l10n.TODO in x for x in w), w)

    def run_plist_check(self, plist_text):
        with tempfile.TemporaryDirectory() as d:
            self.make(d, "en", [("A", "A", "")])
            plist = os.path.join(d, "Info.plist")
            with open(plist, "w", encoding="utf-8") as f:
                f.write(plist_text)
            e, _ = l10n.check_target("t", {"strings": d, "plist": plist}, [{"code": "es"}, {"code": "fr"}])
            return e

    def test_plist_localizations_are_read_from_the_array(self):
        head = '<?xml version="1.0" encoding="UTF-8"?>\n<plist version="1.0"><dict>'
        ok = head + "<key>CFBundleLocalizations</key><array><string>en</string><string>es</string>" \
                    "<string>fr</string></array></dict></plist>"
        self.assertEqual(self.run_plist_check(ok), [])
        # "es" appears only as another key's value; a substring search counted it as listed.
        elsewhere = head + "<key>CFBundleDevelopmentRegion</key><string>es</string>" \
                           "<key>CFBundleLocalizations</key><array><string>fr</string></array></dict></plist>"
        e = self.run_plist_check(elsewhere)
        self.assertEqual(len(e), 1, e)
        self.assertIn("CFBundleLocalizations is missing 'es'", e[0])
        for broken in (head + "<key>CFBundleName</key><string>es fr</string></dict></plist>",
                       head + "<key>CFBundleLocalizations</key><string>es fr</string></dict></plist>",
                       "<plist><dict><key>unterminated"):
            e = self.run_plist_check(broken)
            self.assertEqual(len(e), 1, broken)
            self.assertIn("no readable CFBundleLocalizations array", e[0])


class StatusTests(unittest.TestCase):
    def test_unsynced_and_obsolete_keys_do_not_count_as_translated(self):
        # es is missing "B" (never synced) and carries an obsolete "Old" key. Progress
        # used to be total minus TODO entries, which reported this file as 3/3 (100%).
        with tempfile.TemporaryDirectory() as d:
            for code, entries in (("en", [("A", "A", ""), ("B", "B", ""), ("C", "C", "")]),
                                  ("es", [("A", "Á", ""), ("C", "C", l10n.TODO), ("Old", "Viejo", "")])):
                l10n.write_strings(os.path.join(d, f"{code}.lproj", "Localizable.strings"), entries)
            t = {"strings": d, "sources": [], "plist": None}
            out = io.StringIO()
            orig_targets, orig_langs = l10n.load_targets, l10n.load_languages
            l10n.load_targets = lambda: {"t": t}
            l10n.load_languages = lambda: [{"code": "es", "name": "Spanish"}]
            try:
                with contextlib.redirect_stdout(out):
                    self.assertEqual(l10n.cmd_status(None), 0)
            finally:
                l10n.load_targets, l10n.load_languages = orig_targets, orig_langs
            self.assertIn("t: 3 strings", out.getvalue())
            self.assertIn("1/3 (33%)", out.getvalue())


class AddLanguageTests(unittest.TestCase):
    def run_add(self, code, with_en):
        with tempfile.TemporaryDirectory() as d:
            i18n = os.path.join(d, "i18n")
            os.makedirs(i18n)
            langs_path = os.path.join(i18n, "languages.json")
            with open(langs_path, "w", encoding="utf-8") as f:
                f.write('{"languages": []}\n')
            strings = os.path.join(d, "Resources")
            os.makedirs(strings)
            t = {"strings": strings, "sources": [], "plist": None}
            if with_en:
                l10n.write_strings(l10n.lproj(t, "en"), [("A", "A", "")])
            orig = l10n.I18N, l10n.ROOT, l10n.load_targets
            l10n.I18N, l10n.ROOT, l10n.load_targets = i18n, d, (lambda: {"t": t})
            try:
                with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
                    rc = l10n.main(["add-language", code])
            finally:
                l10n.I18N, l10n.ROOT, l10n.load_targets = orig
            with open(langs_path, encoding="utf-8") as f:
                langs = [l["code"] for l in json.load(f)["languages"]]
            created = sorted(n for n in os.listdir(strings) if n != "en.lproj")
            escaped = sorted(n for n in os.listdir(d) if n not in ("i18n", "Resources"))
            return rc, langs, created, escaped

    def test_adds_language_and_scaffolds_todo_file(self):
        for code in ("es", "pt-BR", "zh-Hans", "es-419"):
            self.assertEqual(self.run_add(code, True), (0, [code], [f"{code}.lproj"], []), code)

    def test_missing_en_changes_nothing(self):
        # languages.json used to gain the entry before the en.lproj check failed.
        self.assertEqual(self.run_add("es", False), (1, [], [], []))

    def test_bad_codes_are_refused_before_writing(self):
        for code in ("../evil", "es/../../x", "", "en", "ES", "e", "es_ES", "es-"):
            self.assertEqual(self.run_add(code, True), (2, [], [], []), code)


if __name__ == "__main__":
    unittest.main()
