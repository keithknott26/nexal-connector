"""All tests use stdlib only; fixture weights are not an actual MLX model."""

import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch
from types import SimpleNamespace

from nexal_mlx import cli, runtime
from nexal_mlx.ring import smoke, validate_hostfile
from nexal_mlx.security import (
    Rejected, absolute_local, check_metadata, digest, strict_json, verify_model,
)


class LocalFixture(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.model = self.root / "model"
        self.model.mkdir(mode=0o700)
        self.files = {
            "config.json": b'{"model_type":"llama"}',
            "tokenizer_config.json": b'{"tokenizer_class":"PreTrainedTokenizerFast"}',
            "tokenizer.json": b'{"version":"1.0"}',
            "model.safetensors": b"FIXTURE ONLY NOT REAL WEIGHTS",
        }
        self.manifest = {
            "schema_version": 1, "model_id": "unit-test-only", "revision": "a" * 40,
            "license": "unit-test-fixture", "model_type": "llama", "files": {},
            "memory": {"weights_bytes": 1024, "kv_bytes_per_token": 2,
                       "activation_bytes": 100, "buffer_bytes": 100,
                       "load_peak_bytes": 2000, "safety_bytes": 256},
        }
        self.pin_model()

    def write(self, path, data):
        path.write_bytes(data)
        path.chmod(0o600)
        return str(path)

    def jsonfile(self, name, value):
        return self.write(self.root / name, json.dumps(value, sort_keys=True).encode())

    def pin_model(self):
        for name, value in self.files.items():
            self.write(self.model / name, value)
        self.manifest["files"] = {name: digest(value) for name, value in self.files.items()}
        data = json.dumps(self.manifest, sort_keys=True).encode()
        self.write(self.model / "nexal-model-manifest.json", data)
        self.model_hash = digest(data)

    def verify(self):
        return verify_model(str(self.model), self.model_hash)

    def admission(self, **overrides):
        grant = {
            "schema_version": 1, "attempt_id": "test-attempt",
            "model_manifest_sha256": self.model_hash,
            "reserved_bytes": 100_000, "available_bytes": 120_000,
            "owner_reserve_bytes": 10_000,
            "observed_at_unix": 1000, "expires_at_unix": 1100,
        }
        grant.update(overrides)
        return self.jsonfile("admission.json", grant)


class SecurityTests(LocalFixture):
    def test_valid_pinned_fixture(self):
        self.assertEqual(self.verify()["model_id"], "unit-test-only")

    def test_digest_corruption(self):
        self.write(self.model / "model.safetensors", b"corrupted")
        with self.assertRaises(Rejected):
            self.verify()

    def test_unpinned_file(self):
        self.write(self.model / "extra.json", b"{}")
        with self.assertRaises(Rejected):
            self.verify()

    def test_arbitrary_python_not_allowed_even_if_pinned(self):
        self.files["model.py"] = b"raise SystemExit('not executed')"
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()

    def test_symlink_refused(self):
        target = self.model / "model.safetensors"
        target.unlink()
        target.symlink_to(self.root / "outside")
        self.write(self.root / "outside", self.files["model.safetensors"])
        with self.assertRaises(Rejected):
            self.verify()

    def test_manifest_digest_mismatch(self):
        with self.assertRaises(Rejected):
            verify_model(str(self.model), "0" * 64)

    def test_remote_and_relative_paths_refused(self):
        for path in ("https://example.test/model", "organization/model", "../model"):
            with self.subTest(path=path), self.assertRaises(Rejected):
                absolute_local(path)

    def test_remote_code_metadata_refused(self):
        for extra in ({"auto_map": {"AutoModel": "custom.Code"}},
                      {"nested": {"trust_remote_code": True}},
                      {"model_file": "model.py"}, {"vocab_file": "/etc/passwd"},
                      {"_name_or_path": "remote/model"}):
            with self.subTest(extra=extra):
                self.files["config.json"] = json.dumps({"model_type": "llama", **extra}).encode()
                self.pin_model()
                with self.assertRaises(Rejected):
                    self.verify()

    def test_wrong_architecture_or_tokenizer_refused(self):
        self.files["config.json"] = b'{"model_type":"custom"}'
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()
        self.files["config.json"] = b'{"model_type":"llama"}'
        self.files["tokenizer_config.json"] = b'{"tokenizer_class":"CustomTokenizer"}'
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()

    def test_weight_index_external_reference_refused(self):
        self.files["model.safetensors.index.json"] = b'{"weight_map":{"x":"../../evil.safetensors"}}'
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()

    def test_weight_index_must_map_only_to_pinned_weights(self):
        # The index decides which files MLX opens for tensors, so every target
        # must be a weight file pinned in this same manifest. A pinned file that
        # is not a weight, a weight-shaped name that is not pinned, and an index
        # that maps nothing at all are each refused.
        index = "model.safetensors.index.json"
        self.files[index] = json.dumps({"weight_map": {"lm_head.weight": "model.safetensors"}}).encode()
        self.pin_model()
        self.assertEqual(self.verify()["model_id"], "unit-test-only")
        for body in ({"weight_map": {"lm_head.weight": "config.json"}},
                     {"weight_map": {"lm_head.weight": "model-00002-of-00002.safetensors"}},
                     {"weight_map": {}}, {"weight_map": []}, {"weight_map": None}, {}):
            with self.subTest(index=body):
                self.files[index] = json.dumps(body).encode()
                self.pin_model()
                with self.assertRaisesRegex(Rejected, "weight index references an unpinned file"):
                    self.verify()

    def test_wrongly_typed_fields_are_rejected_not_crashed_on(self):
        # A list or object where a string belongs used to raise TypeError out of a
        # set/dict membership test or a regex, which the CLI reports as an
        # unexplained RUNTIME_FAILED rather than the RUNTIME_REJECTED it is.
        for value in (["PreTrainedTokenizerFast"], {"PreTrainedTokenizerFast": 1}, 5, None):
            with self.subTest(tokenizer_class=value):
                self.files["tokenizer_config.json"] = json.dumps({"tokenizer_class": value}).encode()
                self.pin_model()
                with self.assertRaises(Rejected):
                    self.verify()
        self.files["tokenizer_config.json"] = b'{"tokenizer_class":"PreTrainedTokenizerFast"}'
        for value in (["model.safetensors"], {"model.safetensors": 1}, 5, None):
            with self.subTest(weight_map_target=value):
                self.files["model.safetensors.index.json"] = json.dumps({"weight_map": {"x": value}}).encode()
                self.pin_model()
                with self.assertRaises(Rejected):
                    self.verify()
        del self.files["model.safetensors.index.json"]
        (self.model / "model.safetensors.index.json").unlink()
        for value in (["llama"], {"llama": 1}, 5, None):
            with self.subTest(model_type=value):
                self.manifest["model_type"] = value
                self.pin_model()
                with self.assertRaises(Rejected):
                    self.verify()
        self.manifest["model_type"] = "llama"
        self.pin_model()
        for value in (5, None, [self.model_hash], {self.model_hash: 1}):
            with self.subTest(manifest_sha256=value), self.assertRaises(Rejected):
                verify_model(str(self.model), value)
        self.verify()  # The fixture is valid again, so the rejections above were the bad field.

    def test_cli_reports_wrongly_typed_manifest_digest_as_a_rejection(self):
        config = self.jsonfile("config.json", {
            "schema_version": 1, "model_directory": str(self.model),
            "model_manifest_sha256": [self.model_hash], "dependency_receipt": "/invalid",
            "dependency_receipt_sha256": "0" * 64,
        })
        errors = io.StringIO()
        with contextlib.redirect_stderr(errors):
            self.assertEqual(cli.main(["verify-model", "--config", config]), 2)
        self.assertEqual(json.loads(errors.getvalue())["error"]["code"], "RUNTIME_REJECTED")

    def test_schema_version_must_be_the_integer_one(self):
        # `true == 1` and `1.0 == 1` in Python, so a bare `!= 1` accepted both,
        # while the Go supervisor refuses them when it decodes the same files.
        for value in (True, 1.0, "1", 2, None):
            with self.subTest(manifest=value):
                self.manifest["schema_version"] = value
                self.pin_model()
                with self.assertRaises(Rejected):
                    self.verify()
            with self.subTest(config=value), self.assertRaises(Rejected):
                runtime.config_from_file(self.jsonfile("config.json", {
                    "schema_version": value, "model_directory": str(self.model),
                    "model_manifest_sha256": self.model_hash, "dependency_receipt": "/invalid",
                    "dependency_receipt_sha256": "0" * 64,
                }))
            with self.subTest(admission=value), self.assertRaises(Rejected):
                runtime.verify_admission(self.admission(schema_version=value), 1000,
                                         self.model_hash, now=1001)
        self.manifest["schema_version"] = 1
        self.pin_model()
        self.verify()  # The fixture is valid again, so the rejections above were the bad field.

    def test_duplicate_json_and_non_finite_numbers(self):
        for value in (b'{"a":1,"a":2}', b'{"a":NaN}', b'{"a":Infinity}', b"[]"):
            with self.subTest(value=value), self.assertRaises(Rejected):
                strict_json(value)

    def test_json_must_be_utf8_without_a_byte_order_mark(self):
        text = '{"a":"\u00e9"}'
        self.assertEqual(strict_json(text.encode("utf-8")), {"a": "\u00e9"})
        for encoding in ("utf-8-sig", "utf-16", "utf-16-le", "utf-16-be",
                         "utf-32", "utf-32-le", "utf-32-be", "latin-1"):
            with self.subTest(encoding=encoding), self.assertRaises(Rejected):
                strict_json(text.encode(encoding))
        # End to end: a config the Go supervisor would refuse is refused here too.
        body = json.dumps({
            "schema_version": 1, "model_directory": str(self.model),
            "model_manifest_sha256": self.model_hash,
            "dependency_receipt": "/invalid", "dependency_receipt_sha256": "0" * 64,
        })
        config = self.write(self.root / "config.json", body.encode("utf-8"))
        self.assertEqual(runtime.config_from_file(config)["schema_version"], 1)
        for encoding in ("utf-8-sig", "utf-16"):
            self.write(self.root / "config.json", body.encode(encoding))
            with self.subTest(config=encoding), self.assertRaises(Rejected):
                runtime.config_from_file(config)

    def test_deeply_nested_json_is_rejected_not_a_crash(self):
        # Far past any interpreter's parser depth: RecursionError, not ValueError.
        depth = 1_000_000
        for value in (b'{"a":' + b"[" * depth + b"]" * depth + b"}",
                      b'{"a":' * depth + b"1" + b"}" * depth):
            with self.subTest(value=value[:8]), self.assertRaises(Rejected):
                strict_json(value)
        # The same outcome whatever depth a given interpreter gives up at.
        with patch("nexal_mlx.security.json.loads", side_effect=RecursionError), \
                self.assertRaises(Rejected):
            strict_json(b'{"a":[[1]]}')

    def test_metadata_walk_survives_nesting_deeper_than_the_call_stack(self):
        # Built directly rather than parsed, so the depth does not depend on
        # where this interpreter's JSON parser stops. It is far more frames
        # than Python allows, which is what the recursive walk ran out of.
        def nested(leaf, depth=20000):
            for level in range(depth):
                leaf = [leaf] if level % 2 else {"a": leaf}
            return leaf

        check_metadata(nested(1))
        for key in ("trust_remote_code", "weights_path"):
            with self.subTest(key=key), self.assertRaises(Rejected):
                check_metadata(nested({key: 1}))

    def test_metadata_walk_reports_the_first_violation_in_document_order(self):
        with self.assertRaisesRegex(Rejected, "redirect local file loading"):
            check_metadata({"a": [{"x_path": 1}], "auto_map": {}})
        with self.assertRaisesRegex(Rejected, "custom model code"):
            check_metadata({"auto_map": {"x_path": 1}})

    def test_manifest_revision_is_immutable(self):
        self.manifest["revision"] = "main"
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()

    def test_low_memory_estimate_refused(self):
        self.manifest["memory"]["weights_bytes"] = 1
        self.pin_model()
        with self.assertRaises(Rejected):
            self.verify()

    def test_metadata_is_parsed_from_the_bytes_that_were_hashed(self):
        # A config.json replaced after its digest was checked must not be the
        # one that gets validated. Patching read_regular stands in for that
        # swap: the pinned file stays on disk, and the read that feeds the
        # parser returns different content, which must fail the pin.
        from nexal_mlx import security
        real = security.read_regular
        swapped = b'{"model_type":"llama","auto_map":{}}'

        def read(path, limit, **kwargs):
            if Path(path).name == "config.json":
                return swapped
            return real(path, limit, **kwargs)

        with patch.object(security, "read_regular", read):
            with self.assertRaisesRegex(Rejected, "integrity check failed"):
                self.verify()

    def test_world_writable_model_refused(self):
        (self.model / "config.json").chmod(0o666)
        with self.assertRaises(Rejected):
            self.verify()

    @unittest.skipUnless(hasattr(os, "mkfifo"), "needs FIFOs")
    def test_fifo_swapped_in_after_is_file_is_refused_without_blocking(self):
        # The is_file() check and the open are separate steps, so a FIFO can
        # take a pinned file's place between them. Patching is_file stands in
        # for that race; the open must return and the descriptor check refuse
        # it, not wait forever for a writer.
        weights = self.model / "model.safetensors"
        weights.unlink()
        os.mkfifo(weights, 0o600)
        outcome = []

        def run():
            try:
                self.verify()
                outcome.append(None)
            except Exception as error:  # reported below
                outcome.append(error)

        with patch.object(Path, "is_file", lambda path: True):
            worker = threading.Thread(target=run, daemon=True)
            worker.start()
            worker.join(10)
        if worker.is_alive():
            # Release the blocked open so the daemon thread can finish.
            os.close(os.open(weights, os.O_WRONLY | os.O_NONBLOCK))
            self.fail("verify_model blocked opening a FIFO")
        self.assertEqual(len(outcome), 1)
        self.assertIsInstance(outcome[0], Rejected)
        self.assertIn("unsafe model file permissions", str(outcome[0]))


class AdmissionTests(LocalFixture):
    def test_memory_includes_all_components_and_load_peak(self):
        self.assertEqual(runtime.memory_required(self.manifest, 100, 10), 2256)
        self.assertEqual(runtime.memory_required(self.manifest, 4096, 128), 9928)

    def test_memory_estimate_refuses_token_counts_outside_the_approved_window(self):
        # Both edges of each window are accepted.
        for context, output in ((1, 1), (4096, 512)):
            with self.subTest(context=context, output=output):
                runtime.memory_required(self.manifest, context, output)
        # `True` and `4096.0` compare equal to integers in Python, so only an
        # exact int type check keeps them out of the estimate.
        for context, output in ((0, 1), (4097, 1), (True, 1), (4096.0, 1), ("1", 1),
                                (1, 0), (1, 513), (1, True), (1, 1.0), (1, None)):
            with self.subTest(context=context, output=output), \
                    self.assertRaisesRegex(Rejected, "outside approved bounds"):
                runtime.memory_required(self.manifest, context, output)

    def test_grant_accepts_fresh_headroom(self):
        grant = runtime.verify_admission(self.admission(), 1000, self.model_hash, now=1001)
        self.assertEqual(grant["attempt_id"], "test-attempt")

    def test_grant_rejects_expired_future_or_stale(self):
        for override in ({"expires_at_unix": 1000}, {"observed_at_unix": 999},
                         {"observed_at_unix": 1016}, {"expires_at_unix": 99999}):
            with self.subTest(override=override), self.assertRaises(Rejected):
                runtime.verify_admission(self.admission(**override), 1000, self.model_hash, now=1015)

    def test_grant_bound_to_model_and_owner_memory(self):
        for override in ({"model_manifest_sha256": "0" * 64}, {"reserved_bytes": 999},
                         {"available_bytes": 10999}, {"owner_reserve_bytes": 120001},
                         {"reserved_bytes": True}, {"available_bytes": -1}):
            with self.subTest(override=override), self.assertRaises(Rejected):
                runtime.verify_admission(self.admission(**override), 1000, self.model_hash, now=1001)

    def test_grant_must_be_private(self):
        path = self.admission()
        Path(path).chmod(0o644)
        with self.assertRaises(Rejected):
            runtime.verify_admission(path, 1000, self.model_hash, now=1001)


class CLITests(LocalFixture):
    def test_probe_does_not_import_mlx(self):
        with patch.object(runtime.importlib, "import_module") as importer:
            result = runtime.probe()
            importer.assert_not_called()
        self.assertFalse(result["backend_imported"])
        self.assertEqual(result["distributed_execution"], "disabled")

    def test_cli_probe_clean_json(self):
        output = io.StringIO()
        with contextlib.redirect_stdout(output):
            self.assertEqual(cli.main(["probe"]), 0)
        self.assertEqual(json.loads(output.getvalue())["schema_version"], 1)

    def test_rejects_unallowlisted_flags_and_abbreviations(self):
        for extra in ("--model", "--trust-remote-code", "--adapter-path", "--max-t"):
            with self.subTest(extra=extra), contextlib.redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit):
                    cli.parser().parse_args(["infer", "--config", "/tmp/a", "--admission",
                                             "/tmp/b", "--prompt-file", "/tmp/c", extra, "x"])

    def test_isolated_entrypoint_runs_without_pythonpath(self):
        entry = Path(__file__).resolve().parents[1] / "nexal_mlx_entry.py"
        result = subprocess.run([sys.executable, "-I", str(entry), "probe"],
                                capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(json.loads(result.stdout)["backend_imported"])

    def test_dependency_gate_rejects_linux_without_importing_mlx(self):
        with patch.object(runtime.platform, "system", return_value="Linux"):
            with self.assertRaises(Rejected):
                runtime.verify_dependencies({})

    def test_infer_rejects_missing_model_without_importing_mlx(self):
        config = self.jsonfile("config.json", {
            "schema_version": 1, "model_directory": str(self.model),
            "model_manifest_sha256": "0" * 64, "dependency_receipt": "/invalid",
            "dependency_receipt_sha256": "0" * 64,
        })
        with patch.object(runtime.importlib, "import_module") as importer:
            with self.assertRaises(Rejected):
                runtime.infer(config, "/invalid", "/invalid")
            importer.assert_not_called()

    def test_infer_refuses_max_tokens_outside_bounds_before_reading_inputs(self):
        # The token bound is checked first: no config, model or admission file
        # is opened, and MLX is never imported, for an out-of-range request.
        with patch.object(runtime.importlib, "import_module") as importer, \
                patch.object(runtime, "config_from_file") as load_config:
            for value in (0, 513, True, 128.0, "128", None):
                with self.subTest(max_tokens=value), \
                        self.assertRaisesRegex(Rejected, "outside approved bounds"):
                    runtime.infer("/invalid", "/invalid", "/invalid", max_tokens=value)
            load_config.assert_not_called()
            importer.assert_not_called()


class RingTests(LocalFixture):
    def hosts(self, peers=None):
        data = json.dumps(peers or [["192.168.1.10:5100"], ["192.168.1.11:5100"]]).encode()
        path = self.write(self.root / "hosts.json", data)
        return path, digest(data)

    def test_hostfile_valid(self):
        path, sha = self.hosts()
        self.assertEqual(len(validate_hostfile(path, sha, 1)), 2)

    def test_public_wildcard_loopback_and_hostname_rejected(self):
        for host in ("0.0.0.0", "8.8.8.8", "127.0.0.1", "169.254.1.1", "host.local", "::1"):
            path, sha = self.hosts([[host + ":5100"], ["192.168.1.11:5100"]])
            with self.subTest(host=host), self.assertRaises(Rejected):
                validate_hostfile(path, sha, 0)

    def test_hostfile_rank_integrity_duplicates_and_port(self):
        path, sha = self.hosts()
        with self.assertRaises(Rejected):
            validate_hostfile(path, "0" * 64, 0)
        with self.assertRaises(Rejected):
            validate_hostfile(path, sha, 2)
        for peers in ([["192.168.1.10:22"], ["192.168.1.11:5100"]],
                      [["192.168.1.10:5100"], ["192.168.1.10:5100"]]):
            path, sha = self.hosts(peers)
            with self.assertRaises(Rejected):
                validate_hostfile(path, sha, 0)

    def test_malformed_hostfile_pin_is_not_reported_as_a_changed_file(self):
        # Only a well-formed pin can disagree with the file; anything else is a
        # bad argument, refused before the hostfile is even opened.
        path, sha = self.hosts()
        for pin in (sha.upper(), sha[:-1], sha + "0", " " + sha, "", None, [sha]):
            with self.subTest(pin=pin), \
                 patch("nexal_mlx.ring.read_regular") as read, \
                 self.assertRaisesRegex(Rejected, "pinned ring hostfile SHA-256") as caught:
                validate_hostfile(path, pin, 0)
            read.assert_not_called()
            self.assertNotIn("changed", str(caught.exception))
        with self.assertRaisesRegex(Rejected, "ring hostfile changed"):
            validate_hostfile(path, "0" * 64, 0)

    def test_hostfile_rank_must_be_a_plain_in_range_integer(self):
        # smoke() exports the rank as MLX_RANK with str(): True would pass a
        # bare range check (True == 1) yet export "True", and 1.0 would export
        # "1.0", so neither may stand in for a rank.
        path, sha = self.hosts()
        for rank in (-1, True, False, 1.0, "0", None):
            with self.subTest(rank=rank), self.assertRaises(Rejected):
                validate_hostfile(path, sha, rank)
        self.assertEqual(len(validate_hostfile(path, sha, 0)), 2)

    def test_hostfile_peer_count_entry_shape_and_port_edges(self):
        peer = ["192.168.1.11:5100"]
        rejected = {
            "one peer": [["192.168.1.10:5100"]],
            "nine peers": [[f"10.0.0.{n}:5100"] for n in range(1, 10)],
            "object": {"0": "192.168.1.10:5100"},
            "bare string entry": ["192.168.1.10:5100", peer],
            "two endpoints for one rank": [["192.168.1.10:5100", "192.168.1.12:5100"], peer],
            "non-string endpoint": [[5100], peer],
            "missing port": [["192.168.1.10"], peer],
            "port above range": [["192.168.1.10:65536"], peer],
            "port below 1024": [["192.168.1.10:1023"], peer],
            "signed port": [["192.168.1.10:+5100"], peer],
            "full-width port digits": [["192.168.1.10:５１００"], peer],
            "outside 172.16/12": [["172.32.0.1:5100"], peer],
            # int() accepts these, so only the isdecimal/isascii gate stops them.
            "underscore port": [["192.168.1.10:5_100"], peer],
            "whitespace port": [["192.168.1.10: 5100"], peer],
            # The planner never pads a port, and int() would read this as 5100.
            "zero-padded port": [["192.168.1.10:05100"], peer],
            # Only RFC1918 is approved: not loopback, CGNAT mesh, public or IPv6.
            "loopback": [["127.0.0.1:5100"], peer],
            "CGNAT mesh range": [["100.64.0.1:5100"], peer],
            "public address": [["8.8.8.8:5100"], peer],
            "IPv6 literal": [["[fe80::1]:5100"], peer],
            "zero-padded octet": [["192.168.01.10:5100"], peer],
            "hostname": [["nas.local:5100"], peer],
            # Distinctness is per address, so a second port on one host is not a new rank.
            "same address on another port": [["192.168.1.11:5101"], peer],
        }
        for name, peers in rejected.items():
            path, sha = self.hosts(peers)
            with self.subTest(name), self.assertRaises(Rejected):
                validate_hostfile(path, sha, 0)
        accepted = [["10.0.0.1:1024"], ["172.31.255.254:65535"]] + [[f"192.168.0.{n}:5100"] for n in range(1, 7)]
        path, sha = self.hosts(accepted)
        self.assertEqual(validate_hostfile(path, sha, 7), accepted)

    def test_hostfile_must_be_utf8_without_a_byte_order_mark(self):
        # The Go planner writes UTF-8 only; json.loads on bytes would also
        # accept these encodings, so the decode has to be explicit.
        text = json.dumps([["192.168.1.10:5100"], ["192.168.1.11:5100"]])
        for encoding in ("utf-8-sig", "utf-16", "utf-16-le", "utf-16-be",
                         "utf-32", "utf-32-le", "utf-32-be"):
            data = text.encode(encoding)
            path = self.write(self.root / "hosts.json", data)
            with self.subTest(encoding=encoding), self.assertRaises(Rejected):
                validate_hostfile(path, digest(data), 0)

    def test_deeply_nested_hostfile_is_rejected_not_a_crash(self):
        data = b"[" * 30000 + b"]" * 30000
        path = self.write(self.root / "hosts.json", data)
        with self.assertRaises(Rejected):
            validate_hostfile(path, digest(data), 0)

    def test_smoke_requires_opt_in_before_loading_anything(self):
        with self.assertRaises(Rejected):
            smoke("/none", "/none", "0" * 64, 0)

    def fake_mlx(self, size, rank, total):
        """A stand-in mlx.core whose ring reports the given membership and sum."""
        world = SimpleNamespace(size=lambda: size, rank=lambda: rank)
        calls = []

        def init(strict, backend):
            calls.append(("init", strict, backend))
            return world

        def all_sum(value, group):
            calls.append(("all_sum", value, group is world))
            return SimpleNamespace(item=lambda: total)

        core = SimpleNamespace(
            int32="int32", array=lambda values, dtype: (tuple(values), dtype),
            eval=lambda value: calls.append(("eval",)),
            distributed=SimpleNamespace(init=init, all_sum=all_sum))
        return core, calls

    def run_smoke(self, core, path, sha, rank):
        from nexal_mlx import ring
        with patch.object(ring, "config_from_file", return_value={"fixture": True}) as load, \
             patch.object(ring, "verify_dependencies") as verify, \
             patch.dict(sys.modules, {"mlx": SimpleNamespace(core=core), "mlx.core": core}), \
             patch.dict(os.environ, {}, clear=False):
            result = smoke("/config.json", path, sha, rank, experimental_trusted_lan=True)
            env = (os.environ["MLX_RANK"], os.environ["MLX_HOSTFILE"])
        return result, load, verify, env

    def test_smoke_rejects_changed_hostfile_before_loading_config(self):
        path, _ = self.hosts()
        core, calls = self.fake_mlx(2, 0, 3)
        with self.assertRaises(Rejected):
            self.run_smoke(core, path, "0" * 64, 0)
        self.assertEqual(calls, [])

    def test_smoke_sums_ranks_over_ring_with_fixed_environment(self):
        path, sha = self.hosts()
        core, calls = self.fake_mlx(2, 1, 3)
        result, load, verify, env = self.run_smoke(core, path, sha, 1)
        self.assertEqual(result, {"schema_version": 1, "experimental": True, "backend": "ring",
                                  "rank": 1, "world_size": 2, "sum": 3,
                                  "distributed_inference_enabled": False})
        load.assert_called_once_with("/config.json")
        verify.assert_called_once_with({"fixture": True})
        self.assertEqual(env, ("1", path))
        self.assertEqual(calls, [("init", True, "ring"), ("all_sum", ((2,), "int32"), True), ("eval",)])

    def test_smoke_rejects_membership_mismatch_and_wrong_sum(self):
        path, sha = self.hosts()
        for name, (size, rank, total) in {"world size": (3, 0, 3), "rank": (2, 1, 3),
                                          "sum": (2, 0, 4)}.items():
            core, _ = self.fake_mlx(size, rank, total)
            with self.subTest(name), self.assertRaises(Rejected):
                self.run_smoke(core, path, sha, 0)


class DependencyGateTests(LocalFixture):
    def receipt(self, **overrides):
        value = {
            "schema_version": 1, "macos_hardware_smoke_passed": True,
            "python_version": "3.11.9",
            "packages": {"mlx": "0.29.4", "mlx-lm": "0.28.4", "transformers": "4.57.6", "example-dependency": "1.2.3"},
            "requirements_lock_sha256": "a" * 64,
            "wheel_sha256": {"mlx": "b" * 64, "mlx-lm": "c" * 64, "transformers": "e" * 64, "example-dependency": "d" * 64},
        }
        value.update(overrides)
        path = self.jsonfile("receipt.json", value)
        return {"dependency_receipt": path, "dependency_receipt_sha256": digest(Path(path).read_bytes())}

    def verify_receipt(self, config, extra=()):
        installed = [
            SimpleNamespace(metadata={"Name": name}, version=version)
            for name, version in (("mlx", "0.29.4"), ("mlx-lm", "0.28.4"),
                                  ("transformers", "4.57.6"), ("example-dependency", "1.2.3"), *extra)
        ]
        with patch.object(runtime.platform, "system", return_value="Darwin"), \
             patch.object(runtime.platform, "machine", return_value="arm64"), \
             patch.object(runtime.platform, "python_version", return_value="3.11.9"), \
             patch.object(runtime.metadata, "distributions", return_value=installed):
            runtime.verify_dependencies(config)

    def test_exact_complete_inventory_accepted(self):
        self.verify_receipt(self.receipt())

    def test_extra_or_duplicate_installed_distribution_refused(self):
        for extra in ((("unexpected", "1.0"),), (("mlx", "0.29.4"),)):
            with self.subTest(extra=extra), self.assertRaises(Rejected):
                self.verify_receipt(self.receipt(), extra)

    def test_unapproved_receipt_wrong_python_and_missing_hash_refused(self):
        for override in ({"macos_hardware_smoke_passed": False},
                         {"python_version": "3.11.8"},
                         {"schema_version": True}, {"schema_version": 1.0},
                         {"requirements_lock_sha256": "missing"},
                         {"wheel_sha256": {"mlx": "a" * 64}}):
            with self.subTest(override=override), self.assertRaises(Rejected):
                self.verify_receipt(self.receipt(**override))

    def test_receipt_digest_mismatch_refused(self):
        config = self.receipt()
        config["dependency_receipt_sha256"] = "0" * 64
        with self.assertRaises(Rejected):
            self.verify_receipt(config)


class WorkloadIntegrityTests(unittest.TestCase):
    def test_workload_manifest_pins_all_runtime_sources(self):
        root = Path(__file__).resolve().parents[1]
        manifest = json.loads((root / "manifests" / "mlx-local-text-v1.json").read_text())
        self.assertEqual(manifest["schema_version"], 1)
        import nexal_mlx
        self.assertEqual(manifest["runtime_version"], runtime.RUNTIME_VERSION)
        self.assertEqual(nexal_mlx.__version__, runtime.RUNTIME_VERSION)
        self.assertEqual(set(manifest["model_type_allowlist"]), {"llama", "qwen3", "phi3"})
        self.assertFalse(manifest["coordinator_dispatch_enabled"])
        actual = {str(path.relative_to(root)) for path in (root / "nexal_mlx").glob("*.py")}
        actual.add("nexal_mlx_entry.py")
        self.assertEqual(actual, set(manifest["source_sha256"]))
        for path, expected in manifest["source_sha256"].items():
            self.assertEqual(hashlib.sha256((root / path).read_bytes()).hexdigest(), expected, path)
        self.assertEqual(hashlib.sha256((root / "requirements.in").read_bytes()).hexdigest(),
                         manifest["requirements_input_sha256"])
        ring = json.loads((root / "manifests" / "mlx-ring-smoke-v1.json").read_text())
        for path_key, hash_key in (("entrypoint", "entrypoint_sha256"),
                                   ("implementation", "implementation_sha256")):
            self.assertEqual(hashlib.sha256((root / ring[path_key]).read_bytes()).hexdigest(), ring[hash_key])



class ManifestStructureTests(LocalFixture):
    """Each structural rejection in verify_model, pinned by its own message so a
    reordering that lets one check shadow another is caught. Every case starts
    from the valid fixture, so the named field is the only thing wrong."""

    def drop(self, name):
        del self.files[name]
        (self.model / name).unlink()

    def assertRejects(self, message):
        self.pin_model()
        with self.assertRaisesRegex(Rejected, message):
            self.verify()

    def test_fixture_is_valid(self):
        self.verify()

    def test_manifest_keys_must_be_exact(self):
        self.manifest["extra"] = 1
        self.assertRejects("missing or unknown contract fields")
        del self.manifest["extra"]
        del self.manifest["license"]
        self.assertRejects("missing or unknown contract fields")

    def test_identity_and_license_must_be_bounded_strings(self):
        for key in ("model_id", "license"):
            for value in ("", "x" * 201, 5, None, ["unit-test-only"]):
                with self.subTest(key=key, value=value):
                    original = self.manifest[key]
                    self.manifest[key] = value
                    self.assertRejects("model identity and license are required")
                    self.manifest[key] = original
        self.manifest["model_id"] = "x" * 200
        self.pin_model()
        self.verify()

    def test_file_manifest_must_be_an_object_of_three_or_more(self):
        for value in (["config.json"], "config.json", None):
            with self.subTest(files=value):
                data = json.dumps({**self.manifest, "files": value}, sort_keys=True).encode()
                self.write(self.model / "nexal-model-manifest.json", data)
                with self.assertRaisesRegex(Rejected, "invalid model file manifest"):
                    verify_model(str(self.model), digest(data))
        self.drop("tokenizer.json")
        self.drop("model.safetensors")
        self.assertRejects("invalid model file manifest")

    def test_directory_must_match_the_pinned_set(self):
        self.files["added_tokens.json"] = b"{}"
        self.pin_model()
        (self.model / "added_tokens.json").unlink()
        with self.assertRaisesRegex(Rejected, "unpinned or missing files"):
            self.verify()

    def test_pinned_files_must_be_allowlisted_types(self):
        self.files["model.py"] = b"raise SystemExit('not executed')"
        self.assertRejects("model file type is not allowlisted")

    def test_each_file_digest_must_be_lowercase_sha256_text(self):
        # The manifest is written by hand here: pin_model would recompute the
        # well-formed digest. Uppercase is the right digest in the wrong
        # spelling, so only the format check can be what refuses it.
        good = digest(self.files["config.json"])
        for value in (good.upper(), good[:63], good + "0", None, 1, [good]):
            with self.subTest(digest=value):
                files = {name: digest(data) for name, data in self.files.items()}
                files["config.json"] = value
                data = json.dumps({**self.manifest, "files": files}, sort_keys=True).encode()
                self.write(self.model / "nexal-model-manifest.json", data)
                with self.assertRaisesRegex(Rejected, "each model file requires a SHA-256 digest"):
                    verify_model(str(self.model), digest(data))

    def test_model_and_tokenizer_configuration_required(self):
        self.drop("tokenizer_config.json")
        self.assertRejects("model and tokenizer configuration required")

    def test_safetensors_weights_required(self):
        self.drop("model.safetensors")
        self.files["added_tokens.json"] = b"{}"
        self.assertRejects("approved safetensors weights required")

    def test_local_tokenizer_required(self):
        self.drop("tokenizer.json")
        self.assertRejects("local tokenizer required")
        self.files["tokenizer.model"] = b"FIXTURE ONLY"
        self.pin_model()
        self.verify()  # llama may use a sentencepiece tokenizer.model alone.

    def test_qwen_and_phi_require_a_fast_tokenizer(self):
        self.drop("tokenizer.json")
        self.files["tokenizer.model"] = b"FIXTURE ONLY"
        for model_type in ("qwen3", "phi3"):
            with self.subTest(model_type=model_type):
                self.manifest["model_type"] = model_type
                self.assertRejects("Qwen/Phi require a pinned local fast tokenizer")

    def test_memory_estimates_must_be_complete_positive_integers(self):
        memory = dict(self.manifest["memory"])
        self.manifest["memory"] = [memory]
        self.assertRejects("memory estimates required")
        self.manifest["memory"] = {k: v for k, v in memory.items() if k != "safety_bytes"}
        self.assertRejects("missing or unknown contract fields")
        for value in (0, -1, True, 1.5, "1"):
            with self.subTest(safety_bytes=value):
                self.manifest["memory"] = {**memory, "safety_bytes": value}
                self.assertRejects("integer outside approved bounds")

    def test_load_peak_cannot_be_below_weights(self):
        self.manifest["memory"]["load_peak_bytes"] = self.manifest["memory"]["weights_bytes"] - 1
        self.assertRejects("cannot understate stored weights or load peak")
        self.manifest["memory"]["load_peak_bytes"] = self.manifest["memory"]["weights_bytes"]
        self.pin_model()
        self.verify()


if __name__ == "__main__":
    unittest.main()
