#!/usr/bin/env python3
"""Unit tests for scripts/auto-release.py: its pure helpers, the allow-list
refusals on a scratch repository, and its exit status. No network."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock


def load(name, filename):
    spec = importlib.util.spec_from_file_location(
        name, os.path.join(os.path.dirname(os.path.abspath(__file__)), filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


auto = load("auto_release", "auto-release.py")
MAINTAINER = auto.MAINTAINER_ID


class Versions(unittest.TestCase):
    def test_parse_and_next(self):
        self.assertEqual(auto.parse_version("v3.2.3"), (3, 2, 3))
        self.assertEqual(auto.next_patch("3.2.3"), "3.2.4")
        for bad in ["3.2", "v03.2.3", "3.2.3-rc.1", ""]:
            with self.assertRaises(ValueError):
                auto.parse_version(bad)

    def test_newest_tag_orders_numerically(self):
        self.assertEqual(auto.newest_tag(["v3.2.9", "v3.2.10", "v3.10.0-rc.1", "latest"]), "v3.2.10")
        self.assertIsNone(auto.newest_tag(["latest"]))

    def test_go_and_module_versions(self):
        self.assertEqual(auto.go_version("go1.27"), (1, 27, 0))
        self.assertEqual(auto.go_version("v1.27.4"), (1, 27, 4))
        self.assertEqual(auto.module_version("v0.45.0"), (0, 45, 0))
        self.assertEqual(auto.module_version("v1.2.3-0.20260101-abcdef"), (1, 2, 3))


class Toolchain(unittest.TestCase):
    releases = ["go1.28.1", "go1.28.0", "go1.27.5", "go1.27.4", "go1.28rc1", "go1.26.9"]

    def test_stays_on_minor_when_it_has_a_fix(self):
        self.assertEqual(auto.choose_toolchain("go1.27.4", ["go1.27.5"], self.releases), "go1.27.5")

    def test_takes_newest_patch_of_the_minor(self):
        self.assertEqual(auto.choose_toolchain("go1.27.4", ["go1.27.1"], self.releases), "go1.27.5")

    def test_moves_minor_only_when_needed(self):
        self.assertEqual(auto.choose_toolchain("go1.27.4", ["go1.28.1"], self.releases), "go1.28.1")

    def test_none_when_nothing_fixes(self):
        self.assertIsNone(auto.choose_toolchain("go1.27.4", ["go1.29.0"], self.releases))

    def test_set_toolchain(self):
        self.assertEqual(auto.set_toolchain("module m\n\ngo 1.27\n\ntoolchain go1.27.4\n", "go1.27.5"),
                         "module m\n\ngo 1.27\n\ntoolchain go1.27.5\n")
        self.assertEqual(auto.set_toolchain("module m\n\ngo 1.27\n", "go1.27.5"),
                         "module m\n\ngo 1.27\n\ntoolchain go1.27.5\n")


class Govulncheck(unittest.TestCase):
    def test_findings_once_per_vulnerability_and_module(self):
        stream = """{"config": {"scanner_version": "v1.7.0"}}
{"osv": {"id": "GO-2026-6859"}}
{
  "finding": {"osv": "GO-2026-6859", "fixed_version": "v1.27.4",
              "trace": [{"module": "stdlib", "version": "v1.27.3"}]}
}
{"finding": {"osv": "GO-2026-6859", "fixed_version": "v1.27.4",
             "trace": [{"module": "stdlib", "version": "v1.27.3", "package": "net/http"}]}}
{"finding": {"osv": "GO-2026-7000", "trace": [{"module": "golang.org/x/net", "version": "v0.40.0"}]}}
{"finding": {"osv": "GO-2026-7001", "trace": []}}"""
        found = auto.parse_govulncheck(stream)
        self.assertEqual(sorted(found), ["GO-2026-6859 stdlib", "GO-2026-7000 golang.org/x/net"])
        self.assertEqual(found["GO-2026-6859 stdlib"]["fixed"], "v1.27.4")
        self.assertIsNone(found["GO-2026-7000 golang.org/x/net"]["fixed"])

    def test_empty(self):
        self.assertEqual(auto.parse_govulncheck(""), {})


FILES = {
    "README.md": "Release **3.2.3** of the provider.\n\n```hcl\nversion = \"3.2.3\"\n```\n",
    "docs/index.md": "Release 3.2.3 supports Pocket ID 2.14.0 through 2.19.2.\n",
    "templates/index.md.tmpl": "Release 3.2.3 supports Pocket ID 2.14.0 through 2.19.2.\n",
    ".github/ISSUE_TEMPLATE/bug_report.md": "Provider version: (for example 3.2.3.)\n",
    "INSTALL.md": (
        "# Install\n\nversion = \"3.2.3\"\n\nFrom the [release v3.2.3](https://github.com/irashack/"
        "terraform-provider-pocketid/releases/tag/v3.2.3):\n\nversion=3.2.3\n"
        "expected_manifest_sha256=0123abcd\n\nThe digest is from the v3.2.3 release notes.\n\n"
        "## Upgrade from 3.2.2 to 3.2.3\n\nversion = \"3.2.3\" stays here.\n"),
    "CHANGELOG.md": "# Changelog\n\n## 3.2.3 — 2026-11-19\n\nEarlier.\n",
}


class Prepare(unittest.TestCase):
    def prepared(self):
        bullets = auto.changelog_bullets([{"osv": "GO-2026-7100", "module": "stdlib", "fixed": "v1.27.5"}], "go1.27.5")
        return auto.prepare_release(FILES, "3.2.3", "3.2.4", bullets, ["- A fragment.\n"], "2026-12-01")

    def test_versions_move_and_history_stays(self):
        out = self.prepared()
        self.assertIn("Release **3.2.4**", out["README.md"])
        self.assertIn('version = "3.2.4"', out["README.md"])
        self.assertIn("Release 3.2.4 supports", out["docs/index.md"])
        self.assertIn("Release 3.2.4 supports", out["templates/index.md.tmpl"])
        self.assertIn("for example 3.2.4.", out[".github/ISSUE_TEMPLATE/bug_report.md"])
        install = out["INSTALL.md"]
        self.assertIn("releases/tag/v3.2.4)", install)
        self.assertIn("\nversion=3.2.4\n", install)
        self.assertIn("expected_manifest_sha256=RECORDED_IN_THE_V3_2_4_RELEASE_NOTES", install)
        self.assertIn("from the v3.2.4 release notes", install)
        # The new upgrade section comes first; the old one keeps its own versions.
        self.assertLess(install.index("## Upgrade from 3.2.3 to 3.2.4"), install.index("## Upgrade from 3.2.2 to 3.2.3"))
        self.assertIn('version = "3.2.3" stays here.', install)
        self.assertNotIn("\n\n\n", install)

    def test_changelog_entry(self):
        changelog = self.prepared()["CHANGELOG.md"]
        self.assertTrue(changelog.startswith("# Changelog\n\n## 3.2.4 — 2026-12-01\n\nA security patch release"))
        section = auto.changelog_section(changelog, "3.2.4")
        self.assertIn("Go 1.27.5", section)
        self.assertIn("GO-2026-7100", section)
        self.assertIn("- A fragment.", section)
        self.assertEqual(auto.changelog_section(changelog, "3.2.3"), "Earlier.")

    def test_refuses_a_file_it_cannot_update(self):
        files = dict(FILES, **{"docs/index.md": "No version here.\n"})
        with self.assertRaises(ValueError):
            auto.prepare_release(files, "3.2.3", "3.2.4", "- x", [], "2026-12-01")

    def test_module_bullet(self):
        text = auto.changelog_bullets([{"osv": "GO-1", "module": "golang.org/x/net", "fixed": "v0.45.0"}], "go1.27.4")
        self.assertEqual(text, "- Built with a newer `golang.org/x/net`, which fixes GO-1.")


def commit(author=MAINTAINER, message="docs: a note", paths=("README.md",)):
    return {"sha": "0123456789abcdef", "author": author, "message": message, "paths": list(paths)}


class AllowList(unittest.TestCase):
    def test_automatic_release_passes(self):
        auto_commit = commit(message="release: 3.2.4\n\nAuto-release: v3.2.4\n", paths=["go.mod", "CHANGELOG.md"])
        evidence = commit(paths=["TESTING.md", "INSTALL.md"])
        self.assertEqual(auto.release_problems(["go.mod", "TESTING.md", "docs/resources/user.md"], [evidence, auto_commit]), [])

    def test_paths_outside_the_list_are_refused(self):
        for path in ["scripts/auto-release.py", "Makefile", ".forgejo/workflows/acceptance.yml",
                     ".github/workflows/release.yml", "internal/provider/provider.go", "main.go", ".goreleaser.yml"]:
            self.assertEqual(len(auto.release_problems([path], [])), 1, path)

    def test_code_commit_is_refused_even_by_the_maintainer(self):
        problems = auto.release_problems([], [commit(message="fix: a bug", paths=["go.mod"])])
        self.assertIn("neither an automatic release commit nor docs-only", problems[0])

    def test_other_author_is_refused(self):
        problems = auto.release_problems([], [commit(author="desk-bot <desk-bot@example>")])
        self.assertIn("not the maintainer identity", problems[0])


class Repo(unittest.TestCase):
    """check_releasable on a real scratch repository."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.git("init", "-q", "-b", "main-maintenance")
        self.change("go.mod", "module m\n", "first")
        self.git("tag", "-a", "v3.2.3", "-m", "v3.2.3")
        self.world = auto.World(dry_run=True)
        self.world.root = self.dir

    def tearDown(self):
        self.tmp.cleanup()

    def git(self, *args, who=("irashack", "7109916+irashack@users.noreply.github.com")):
        return subprocess.run(["git", "-c", "user.name=" + who[0], "-c", "user.email=" + who[1], *args],
                              cwd=self.dir, check=True, capture_output=True, text=True).stdout.strip()

    def change(self, path, text, message, **kw):
        (self.dir / path).parent.mkdir(parents=True, exist_ok=True)
        (self.dir / path).write_text(text)
        self.git("add", "-A")
        self.git("commit", "-q", "-m", message, **kw)
        return self.git("rev-parse", "HEAD")

    def test_docs_then_automatic_release(self):
        self.change("TESTING.md", "evidence\n", "docs: record the evidence")
        head = self.change("go.mod", "module m\n\ntoolchain go1.27.5\n", "release: 3.2.4\n\nAuto-release: v3.2.4")
        self.assertEqual(auto.check_releasable(self.world, head), "v3.2.3")

    def test_refuses_a_change_to_the_script(self):
        head = self.change("scripts/auto-release.py", "print('changed')\n", "release: 3.2.4\n\nAuto-release: v3.2.4")
        with self.assertRaises(auto.Refused) as caught:
            auto.check_releasable(self.world, head)
        self.assertIn("scripts/auto-release.py is outside", str(caught.exception))

    def test_refuses_a_manual_commit_since_the_tag(self):
        self.change("go.mod", "module m\n\nrequire x v1\n", "deps: bump x")
        head = self.change("CHANGELOG.md", "x\n", "release: 3.2.4\n\nAuto-release: v3.2.4")
        with self.assertRaises(auto.Refused) as caught:
            auto.check_releasable(self.world, head)
        self.assertIn("neither an automatic release commit nor docs-only", str(caught.exception))

    def test_refuses_a_commit_by_someone_else(self):
        head = self.change("README.md", "x\n", "docs: x", who=("desk-bot", "desk-bot@example"))
        with self.assertRaises(auto.Refused):
            auto.check_releasable(self.world, head)


class ExitStatus(unittest.TestCase):
    """0 for nothing to do, waiting or blocked; 1 only on a failure, after its issue."""

    def run_main(self, outcome, blocked=None):
        world = mock.MagicMock()
        world.git.return_value = ""
        world.dry_run = False
        world.open_issue.return_value = 42
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(auto, "STATE", Path(tmp)), \
                mock.patch.object(auto, "load_config"), \
                mock.patch.object(auto, "World", return_value=world), \
                mock.patch.object(auto, "blocked", return_value=blocked), \
                mock.patch.object(auto, "published_releases", side_effect=outcome), \
                mock.patch("sys.stdout"), mock.patch("sys.stderr"):
            code = auto.main([])
            state = auto.load_state() if (Path(tmp) / "state.json").exists() else {}
        return code, world, state

    def test_waiting_is_success(self):
        code, world, _ = self.run_main(auto.Wait("CI runs"))
        self.assertEqual(code, 0)
        world.open_issue.assert_not_called()

    def test_blocked_is_success(self):
        code, world, _ = self.run_main(AssertionError("not reached"), blocked=7)
        self.assertEqual(code, 0)
        world.open_issue.assert_not_called()

    def test_failure_files_an_issue_and_blocks(self):
        code, world, _ = self.run_main(auto.Refused("merge", "checks are red", "fix the branch"))
        self.assertEqual(code, 1)
        title, body = world.open_issue.call_args[0]
        self.assertEqual(title, "Automatic release: merge failed")
        self.assertIn("checks are red", body)
        self.assertIn("fix the branch", body)

    def test_unexpected_error_files_an_issue(self):
        code, world, _ = self.run_main(KeyError("tag_name"))
        self.assertEqual(code, 1)
        world.open_issue.assert_called_once()



class GitHubCalls(unittest.TestCase):
    """Every call carries a token; a rate limit waits and asks again, then ends the run as a wait."""

    def world(self, responses):
        world = auto.World(dry_run=False)
        world.mint = mock.MagicMock(return_value="tok")
        world.sleep = mock.MagicMock()
        self.requests = []

        def urlopen(req, timeout):
            self.requests.append(req)
            outcome = responses.pop(0)
            if isinstance(outcome, Exception):
                raise outcome
            response = mock.MagicMock()
            response.__enter__.return_value.read.return_value = json.dumps(outcome).encode()
            return response
        self.patch = mock.patch.object(auto.urllib.request, "urlopen", side_effect=urlopen)
        self.patch.start()
        self.addCleanup(self.patch.stop)
        return world

    @staticmethod
    def http(code, headers, body=b""):
        import email.message, io
        msg = email.message.Message()
        for k, v in headers.items():
            msg[k] = v
        return auto.urllib.error.HTTPError("https://api.github.com/x", code, "err", msg, io.BytesIO(body))

    def test_releases_are_read_with_a_token(self):
        world = self.world([[{"tag_name": "v3.2.3", "draft": False, "prerelease": False}]])
        self.assertEqual(list(auto.published_releases(world)), ["v3.2.3"])
        self.assertEqual(self.requests[0].get_header("Authorization"), "Bearer tok")

    def test_rate_limit_waits_and_asks_again(self):
        limited = self.http(403, {"x-ratelimit-remaining": "0", "retry-after": "20"}, b'{"message":"API rate limit exceeded"}')
        world = self.world([limited, {"ok": 1}])
        with mock.patch("sys.stdout"):
            self.assertEqual(world.github("GET", "repos/x"), {"ok": 1})
        world.sleep.assert_called_once_with(20)

    def test_a_long_rate_limit_is_a_wait_not_a_failure(self):
        reset = str(int(auto.time.time()) + 3000)
        limited = self.http(429, {"x-ratelimit-reset": reset})
        world = self.world([limited])
        with self.assertRaises(auto.Wait):
            world.github("GET", "repos/x")
        world.sleep.assert_not_called()

    def test_rate_limit_that_persists_ends_as_a_wait(self):
        limited = [self.http(429, {"retry-after": "5"}) for _ in range(len(auto.RATE_LIMIT_BACKOFF) + 1)]
        world = self.world(limited)
        with mock.patch("sys.stdout"), self.assertRaises(auto.Wait):
            world.github("GET", "repos/x")
        self.assertEqual(world.sleep.call_count, len(auto.RATE_LIMIT_BACKOFF))

    def test_a_permission_403_is_still_a_failure(self):
        world = self.world([self.http(403, {"x-ratelimit-remaining": "4999"}, b'{"message":"Resource not accessible by integration"}')])
        with self.assertRaises(RuntimeError):
            world.github("POST", "repos/x/dispatches", {})
        world.sleep.assert_not_called()

    def test_rate_limit_wait(self):
        self.assertIsNone(auto.rate_limit_wait(500, {}, b""))
        self.assertIsNone(auto.rate_limit_wait(403, {"x-ratelimit-remaining": "10"}, b"forbidden"))
        self.assertEqual(auto.rate_limit_wait(403, {}, b"You have exceeded a secondary rate limit"), 60)
        self.assertEqual(auto.rate_limit_wait(429, {"retry-after": "7"}, b""), 7)


class ConfigTest(unittest.TestCase):
    def test_reads_the_three_settings(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "c.json"
            path.write_text(json.dumps({"forgejo_repo": "o/r", "forgejo_api": "api", "mint": ["mint", "--json"]}))
            with mock.patch.object(auto, "CONFIG", path):
                auto.load_config()
            self.assertEqual((auto.FORGEJO_REPO, auto.FORGEJO_API, auto.MINT), ("o/r", "api", ["mint", "--json"]))

    def test_missing_or_partial_config_exits(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "c.json"
            for content in (None, "{}", json.dumps({"forgejo_repo": "o/r", "forgejo_api": "api", "mint": []})):
                if content is not None:
                    path.write_text(content)
                with mock.patch.object(auto, "CONFIG", path), self.assertRaises(SystemExit):
                    auto.load_config()

if __name__ == "__main__":
    unittest.main()
