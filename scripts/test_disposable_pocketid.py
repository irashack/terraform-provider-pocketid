"""Unit tests for the fixture's failure-log handling and host reachability
(no container needed).

Run: python3 -m unittest discover -s scripts -p 'test_*.py'
"""
import importlib.util
import os
import stat
import tempfile
import unittest

_spec = importlib.util.spec_from_file_location(
    "disposable_pocketid", os.path.join(os.path.dirname(os.path.abspath(__file__)), "disposable-pocketid.py"))
fixture = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fixture)


class FailureLogTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.path = os.path.join(self.dir.name, "failure.log")

    def test_created_with_mode_0600(self):
        old = os.umask(0o022)
        try:
            fixture.check_failure_log_path(self.path)
            fixture.write_failure_log(self.path, b"raw output")
        finally:
            os.umask(old)
        self.assertEqual(stat.S_IMODE(os.stat(self.path).st_mode), 0o600)
        with open(self.path, "rb") as f:
            self.assertEqual(f.read(), b"raw output")

    def test_existing_file_refused_and_untouched(self):
        with open(self.path, "wb") as f:
            f.write(b"keep")
        os.chmod(self.path, 0o644)
        with self.assertRaises(ValueError):
            fixture.check_failure_log_path(self.path)
        with self.assertRaises(FileExistsError):
            fixture.write_failure_log(self.path, b"raw output")
        with open(self.path, "rb") as f:
            self.assertEqual(f.read(), b"keep")
        self.assertEqual(stat.S_IMODE(os.stat(self.path).st_mode), 0o644)

    def test_symlink_refused_and_target_untouched(self):
        target = os.path.join(self.dir.name, "target")
        with open(target, "wb") as f:
            f.write(b"keep")
        os.symlink(target, self.path)
        with self.assertRaises(ValueError):
            fixture.check_failure_log_path(self.path)
        with self.assertRaises(OSError):
            fixture.write_failure_log(self.path, b"raw output")
        with open(target, "rb") as f:
            self.assertEqual(f.read(), b"keep")

    def test_dangling_symlink_refused_and_nothing_created(self):
        target = os.path.join(self.dir.name, "would-be-created")
        os.symlink(target, self.path)
        with self.assertRaises(ValueError):
            fixture.check_failure_log_path(self.path)
        with self.assertRaises(OSError):
            fixture.write_failure_log(self.path, b"raw output")
        self.assertFalse(os.path.exists(target))

    def test_directory_refused(self):
        os.mkdir(self.path)
        with self.assertRaises(ValueError):
            fixture.check_failure_log_path(self.path)

    def test_missing_directory_refused(self):
        with self.assertRaises(ValueError):
            fixture.check_failure_log_path(os.path.join(self.dir.name, "missing", "failure.log"))


class HostReachTest(unittest.TestCase):
    def test_linux_adds_the_host_name_and_binds_every_interface(self):
        extra, bind = fixture.host_reach("linux")
        self.assertEqual(extra, ["--add-host", "host.docker.internal:host-gateway"])
        self.assertEqual(bind, "0.0.0.0")

    def test_macos_keeps_the_runtimes_own_name_and_stays_on_loopback(self):
        extra, bind = fixture.host_reach("darwin")
        self.assertEqual(extra, [])
        self.assertEqual(bind, "127.0.0.1")

    def test_run_command_carries_the_host_name_only_on_linux(self):
        linux = fixture.docker_run_command("name", "/tmp/env", "3.0.0", "linux")
        darwin = fixture.docker_run_command("name", "/tmp/env", "3.0.0", "darwin")
        pair = ["--add-host", "host.docker.internal:host-gateway"]
        self.assertEqual(linux[linux.index("--add-host"):linux.index("--add-host") + 2], pair)
        self.assertNotIn("--add-host", darwin)
        for command in (linux, darwin):
            self.assertEqual(command[-1], "ghcr.io/pocket-id/pocket-id:v3.0.0")
            self.assertIn("127.0.0.1::1411", command)  # still published on loopback only


class StatusLinesTest(unittest.TestCase):
    def test_passing_output_keeps_only_status_lines(self):
        text = "=== RUN   TestA\nsecret state\n--- PASS: TestA (0.01s)\nPASS\nok\tpkg\t0.1s\n"
        self.assertEqual(fixture.status_lines(text), ["--- PASS: TestA (0.01s)", "PASS", "ok\tpkg\t0.1s"])

    def test_failed_subtest_is_named(self):
        text = ("=== RUN   TestA\n=== RUN   TestA/case\n    --- FAIL: TestA/case (0.00s)\n"
                "--- FAIL: TestA (0.01s)\nFAIL\nFAIL\tpkg\t0.1s\n")
        self.assertEqual(fixture.status_lines(text),
                         ["    --- FAIL: TestA/case (0.00s)", "--- FAIL: TestA (0.01s)", "FAIL", "FAIL\tpkg\t0.1s"])

    def test_test_without_a_result_and_the_abort_are_named_without_the_output(self):
        text = ("=== RUN   TestA\n--- PASS: TestA (0.01s)\n=== RUN   TestB\npanic: token=abc\n"
                "goroutine 1 [running]:\nFAIL\tpkg\t0.1s\n")
        self.assertEqual(fixture.status_lines(text),
                         ["--- PASS: TestA (0.01s)", "FAIL\tpkg\t0.1s", "Fixture: no result from TestB",
                          "Fixture: the output names a panic"])

    def test_fatal_error_exit_and_stack_locations_are_named_without_arguments(self):
        text = ("=== RUN   TestB\nfatal error: concurrent map writes\n\ngoroutine 7 [running]:\n"
                "pkg.Do(0xc000123456, {0xc000abcdef, 0x20})\n\t/src/pkg/do.go:42 +0x1f\n"
                "fatal error: token=abc\nexit status 2\nFAIL\tpkg\t0.1s\n")
        self.assertEqual(fixture.status_lines(text),
                         ["FAIL\tpkg\t0.1s", "Fixture: no result from TestB",
                          "Fixture: fatal error: concurrent map writes", "Fixture: exit status 2",
                          "Fixture: stack at /src/pkg/do.go:42"])

    def test_glued_result_and_the_place_a_failure_was_reported_are_named(self):
        text = ("=== RUN   TestA\n    a_test.go:12: Step 2/3 error: token=abc\n        detail token=abc\n"
                "trailing output--- FAIL: TestA (0.01s)\nFAIL\nFAIL\tpkg\t0.1s\n")
        self.assertEqual(fixture.status_lines(text),
                         ["Fixture: --- FAIL: TestA (after other output on its line)", "FAIL", "FAIL\tpkg\t0.1s",
                          "Fixture: reported at a_test.go:12 Step 2/3 error"])


class SeedingTests(unittest.TestCase):
    def test_api_key_gets_every_scope_where_the_schema_stores_scopes(self):
        import json
        import sqlite3
        for with_scopes in (True, False):
            db = sqlite3.connect(":memory:")
            db.execute("CREATE TABLE api_keys (id, key, user_id, name, created_at, expires_at" +
                       (", scopes BLOB DEFAULT '[]'" if with_scopes else "") + ")")
            fixture.insert_api_key(db, "uid", "token")
            row = db.execute("SELECT * FROM api_keys").fetchone()
            self.assertEqual(row[2], "uid")
            self.assertNotEqual(row[1], "token", "only the hash is stored")
            if with_scopes:
                scopes = json.loads(bytes(row[6]))
                self.assertIn("config:write", scopes)
                self.assertIn("clients:write", scopes)

    def test_data_archive_is_owned_by_the_image_user(self):
        import io
        import tarfile
        with tempfile.TemporaryDirectory() as tmp:
            with open(os.path.join(tmp, "pocket-id.db"), "wb") as f:
                f.write(b"db")
            os.mkdir(os.path.join(tmp, "uploads"))
            archive = tarfile.open(fileobj=io.BytesIO(fixture.data_archive(tmp)))
            members = {m.name: m for m in archive.getmembers()}
            self.assertEqual(set(members), {"pocket-id.db", "uploads"})
            for member in members.values():
                self.assertEqual((member.uid, member.gid), (65532, 65532))
            self.assertEqual(archive.extractfile("pocket-id.db").read(), b"db")


if __name__ == "__main__":
    unittest.main()
