import contextlib, importlib.util, io, json, os, subprocess, sys, tempfile, unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("wd", os.path.join(os.path.dirname(__file__), "nexal-mesh-watchdog.py"))
wd = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wd)


def doc(*peers):
    return {"peers": {"details": list(peers)}}


def peer(rx, tx, status="Connected", reason="", profile="nexal-mlkem1024-tcp-v2", key="k1"):
    return {"publicKey": key, "fqdn": "mac-mini-m4.peers.mesh.nexal.systems", "status": status,
            "transferReceived": rx, "transferSent": tx, "quantumReason": reason, "quantumProfile": profile}


class Decide(unittest.TestCase):
    def run_samples(self, samples, step=30):
        state, t, out = {}, 1000.0, None
        for s in samples:
            out = wd.decide(doc(s), state, t)
            t += step
        return out

    def test_black_hole(self):
        got = self.run_samples([peer(1000 + 32 * i, 5000 + 500 * i) for i in range(6)])
        self.assertIsNotNone(got)
        self.assertIn("black hole", got[1])

    def test_answering_peer_is_fine(self):
        self.assertIsNone(self.run_samples([peer(1000 + 900 * i, 5000 + 500 * i) for i in range(6)]))

    def test_idle_peer_is_fine(self):
        self.assertIsNone(self.run_samples([peer(1000 + 32 * i, 5000 + 32 * i) for i in range(10)]))

    def test_needs_a_full_window(self):
        self.assertIsNone(self.run_samples([peer(1000, 5000 + 2000 * i) for i in range(4)]))  # 90 s only

    def test_counter_reset_starts_over(self):
        samples = [peer(1000, 5000 + 500 * i) for i in range(3)] + [peer(10, 10 + 500 * i) for i in range(3)]
        self.assertIsNone(self.run_samples(samples))

    def test_stuck_pending(self):
        got = self.run_samples([peer(100, 100, reason="session-pending") for _ in range(12)])
        self.assertIsNotNone(got)
        self.assertIn("session-pending", got[1])

    def test_brief_pending_during_renewal_is_fine(self):
        samples = [peer(100, 100, reason="session-pending" if i % 4 == 0 else "") for i in range(30)]
        self.assertIsNone(self.run_samples(samples))

    def test_retried_connects_with_no_answer_are_a_black_hole(self):
        # A client retrying TCP connects every few seconds sends a few hundred bytes a minute and gets nothing.
        got = self.run_samples([peer(1000 + 32 * i, 5000 + 200 * i) for i in range(6)])
        self.assertIsNotNone(got)
        self.assertIn("black hole", got[1])

    def test_stuck_unreachable_lease(self):
        got = self.run_samples([peer(100, 100, reason="peer-unreachable") for _ in range(8)])
        self.assertIsNotNone(got)
        self.assertIn("peer-unreachable", got[1])

    def test_pending_on_both_sides_of_a_gap_is_not_continuous(self):
        # The watchdog did not run (or netbird gave no status) for ten minutes: the lease seen pending before
        # the gap and the one pending after it are different exchanges, so the clock starts again.
        state = {}
        self.assertIsNone(wd.decide(doc(peer(100, 100, reason="session-pending")), state, 1000.0))
        self.assertIsNone(wd.decide(doc(peer(100, 100, reason="session-pending")), state, 1600.0))
        for t in range(1630, 1751, 30):
            self.assertIsNone(wd.decide(doc(peer(100, 100, reason="session-pending")), state, float(t)))
        # Still stuck a full PENDING_FOR after the gap: now it counts.
        got = wd.decide(doc(peer(100, 100, reason="session-pending")), state, 1780.0)
        self.assertIsNotNone(got)
        self.assertIn("session-pending for 180 s", got[1])

    def test_disconnected_peer_ignored(self):
        self.assertIsNone(self.run_samples([peer(0, 5000 + 900 * i, status="Connecting") for i in range(8)]))


class Main(unittest.TestCase):
    """main() with netbird faked: the status shows a peer stuck long enough to need a bounce."""

    def run_main(self, fail=(), fqdn="mac-mini-m4.peers.mesh.nexal.systems", logdir=None, key="k1", last_bounce=None,
                 argv=("wd",)):
        calls = []
        stuck = peer(100, 100, reason="session-pending", key=key)
        stuck["fqdn"] = fqdn

        def run(cmd, **kw):
            calls.append(cmd[:2])
            for want, exc in fail:
                if cmd[:len(want)] == want:
                    raise exc
            return subprocess.CompletedProcess(cmd, 0, json.dumps(doc(stuck)), "")

        with tempfile.TemporaryDirectory() as d:
            state = os.path.join(d, "state", "state.json")
            os.makedirs(os.path.dirname(state))
            with open(state, "w") as f:
                saved = {"peers": {key: {"samples": [], "pending_since": 1.0}}}
                if last_bounce is not None:
                    saved["last_bounce"] = last_bounce
                json.dump(saved, f)
            self.logdir = logdir or os.path.join(d, "log")
            with mock.patch.object(wd, "STATE", state), mock.patch.object(wd, "LOGDIR", self.logdir), \
                    mock.patch.object(wd.subprocess, "run", run), mock.patch.object(sys, "argv", list(argv)), \
                    contextlib.redirect_stdout(io.StringIO()) as out:
                self.assertEqual(wd.main(), 0)
            self.logs = os.listdir(self.logdir) if os.path.isdir(self.logdir) else []
            with open(state) as f:
                return calls, out.getvalue(), json.load(f)

    def test_bounces_and_saves_evidence(self):
        calls, out, state = self.run_main()
        self.assertEqual(calls[-2:], [["netbird", "down"], ["netbird", "up"]])
        self.assertEqual(len(self.logs), 1)
        self.assertTrue(self.logs[0].endswith("-mac-mini-m4.log"), self.logs)
        self.assertIn("last_bounce", state)

    def test_hung_evidence_does_not_stop_the_bounce(self):
        hung = subprocess.TimeoutExpired(["netbird", "status", "-d"], 30)
        calls, out, state = self.run_main(fail=[(["netbird", "status", "-d"], hung)])
        self.assertEqual(calls[-2:], [["netbird", "down"], ["netbird", "up"]])
        self.assertIn("evidence not saved", out)
        self.assertIn("last_bounce", state)

    def test_unwritable_log_directory_does_not_stop_the_bounce(self):
        with tempfile.NamedTemporaryFile() as not_a_dir:
            calls, out, state = self.run_main(logdir=os.path.join(not_a_dir.name, "log"))
        self.assertEqual(calls[-2:], [["netbird", "down"], ["netbird", "up"]])
        self.assertIn("evidence not saved", out)

    def test_down_timing_out_still_brings_the_mesh_up(self):
        calls, out, state = self.run_main(fail=[(["netbird", "down"], subprocess.TimeoutExpired(["netbird", "down"], 60))])
        self.assertEqual(calls[-1], ["netbird", "up"])
        self.assertIn("netbird down failed", out)
        self.assertIn("last_bounce", state)

    def test_up_timing_out_still_starts_the_cooldown(self):
        # Otherwise the state is never saved and every run bounces the mesh again, with no cooldown.
        calls, out, state = self.run_main(fail=[(["netbird", "up"], subprocess.TimeoutExpired(["netbird", "up"], 120))])
        self.assertEqual(calls[-2:], [["netbird", "down"], ["netbird", "up"]])
        self.assertIn("netbird up failed", out)
        self.assertIn("last_bounce", state)
        self.assertEqual(state["peers"], {})

    def test_peer_named_by_a_public_key_with_a_slash_gets_an_evidence_file(self):
        calls, out, state = self.run_main(fqdn="", key="ab/cd+ef=")
        self.assertEqual(calls[-1], ["netbird", "up"])
        self.assertEqual(len(self.logs), 1)
        self.assertTrue(self.logs[0].endswith("-ab_cd_ef_.log"), self.logs)

    def test_recent_bounce_holds_off_the_next(self):
        now = wd.time.time()
        calls, out, state = self.run_main(last_bounce=now - 60)
        self.assertNotIn(["netbird", "down"], calls)
        self.assertIn("waiting", out)
        self.assertEqual(state["last_bounce"], now - 60)

    def test_bounce_in_the_future_after_a_clock_step_back_is_no_cooldown(self):
        # The clock was stepped back an hour since the last bounce: waiting for it to catch up would leave
        # a stuck peer unrepaired for that hour.
        future = wd.time.time() + 3600
        calls, out, state = self.run_main(last_bounce=future)
        self.assertEqual(calls[-2:], [["netbird", "down"], ["netbird", "up"]])
        self.assertLess(state["last_bounce"], future)

    def test_dry_run_reports_without_bouncing_or_starting_the_cooldown(self):
        # --dry-run is the documented way to see what the watchdog would do: it must never take the mesh
        # down, and must not record a bounce that did not happen (that would hold off the real one).
        calls, out, state = self.run_main(argv=("wd", "--dry-run"))
        self.assertNotIn(["netbird", "down"], calls)
        self.assertNotIn(["netbird", "up"], calls)
        self.assertIn("would bounce the mesh: mac-mini-m4: ML-KEM session session-pending", out)
        self.assertNotIn("last_bounce", state)
        self.assertEqual(state["peers"]["k1"]["pending_since"], 1.0)
        self.assertEqual(len(self.logs), 1)


if __name__ == "__main__":
    unittest.main()
