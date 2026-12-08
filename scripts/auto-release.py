#!/usr/bin/env python3
"""Automatic security patch releases, one step per run.

Usage: auto-release.py [--dry-run] [--force-scan]

Run hourly by the maintainer, from a checkout of the
private remote's main-maintenance with no local changes (RELEASE_CHECKLIST.md,
"Automatic security releases"). Each run looks at where the release stands,
takes at most one step forward and exits; a step that waits for CI just exits
and is looked at again next hour. In order of precedence:

1. GitHub half: the newest private `vX.Y.Z` tag with no published GitHub
   release. Mint a token for this repository alone with the configured mint
   command (an hour long, never stored or printed),
   push main-maintenance and the tag with scripts/push-public.py, wait for
   GitHub's CI on the commit, dispatch the Release workflow, verify its draft
   with scripts/release-verify.sh, add the Verification section, publish,
   check the registries and comment on the release's tracking issue.
2. An open automatic pull request (`auto/security-vX.Y.Z`): rebase-merge it
   once its checks are green.
3. main-maintenance's head is a merged automatic release commit (trailer
   `Auto-release: vX.Y.Z`) with no tag: require the acceptance push run on it
   and a release-proofs run for X.Y.Z (dispatched if missing), run `make vuln`
   again, then tag it and push the tag to the private remote.
4. Scan, at most once a week: govulncheck against the latest published
   release's linux_amd64 binary. Findings with a fix become a pull request
   that bumps the Go toolchain or the modules and prepares the release commit
   the way 3.2.3's was prepared; findings without one go to the issue
   "Unfixed vulnerabilities in the latest release".

Only security patches are automatic, and the script runs whatever
main-maintenance holds, so before it prepares, merges or tags it requires that
everything since the last release tag touches only go.mod, go.sum, the
changelog, README.md, INSTALL.md, TESTING.md, docs/, templates/index.md.tmpl
and the bug template, and that every commit since that tag is the maintainer's
and is either an automatic release commit or docs-only. Anything else (code,
scripts/, the Makefile, workflows) is refused and released by hand.

Any failure opens or comments on an issue and blocks further runs until that
issue is closed; nothing is retried blindly. Exit status: 0 when the run took
its step, had nothing to do, waits for CI or is blocked by an open issue; 1
only on a failure, after its issue is filed. --dry-run reports the step it would take
and writes nothing (no push, merge, tag, dispatch, publish, issue or state); it
also mints a token and prints only its permissions and repositories.

Tokens reach programs through their environment, never argv or a file.
"""
import argparse
import datetime
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time
import tempfile
import urllib.error
import urllib.request
import zipfile

GITHUB_REPO = "irashack/terraform-provider-pocketid"
# The maintainer's own setup, kept out of this published file: a JSON object with
# "forgejo_repo" (owner/name of the private repository), "forgejo_api" (a command
# taking an API path and curl arguments, which keeps its token out of argv) and
# "mint" (a command list printing a token response as JSON on stdout: data.token,
# data.repositories, data.permissions). load_config() fills the three below.
CONFIG = Path(os.environ.get("POCKETID_AUTO_RELEASE_CONFIG")
              or Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "pocketid-auto-release.json")
FORGEJO_REPO = FORGEJO_API = MINT = None
# Seconds a minted token is used before the next call mints another.
TOKEN_AGE = 120
# Longest wait, in seconds, before each new attempt after GitHub's rate limit; a
# limit that resets later than that ends the run as a wait, not a failure.
RATE_LIMIT_BACKOFF = (30, 120, 300)
GOVULNCHECK = "golang.org/x/vuln/cmd/govulncheck"
MAINTAINER = ["-c", "user.name=irashack", "-c", "user.email=7109916+irashack@users.noreply.github.com"]
COAUTHOR = "Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
STATE = Path(os.environ.get("XDG_STATE_HOME", Path.home() / ".local" / "state")) / "pocketid-auto-release"
TOOLS = [Path.home() / ".local/tools/goreleaser/2.20.0", Path.home() / ".local/tools/terraform/1.17.1"]
SCAN_INTERVAL = datetime.timedelta(days=7)
UNFIXED_TITLE = "Unfixed vulnerabilities in the latest release"
VERSION = re.compile(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)")
TAG = re.compile(r"v" + VERSION.pattern)
TRAILER = re.compile(r"^Auto-release: (v\S+)$", re.M)
ROOT = Path(__file__).resolve().parent.parent
# What an automatic release may change since the last release tag: the script
# runs whatever main-maintenance holds, so nothing it runs (scripts/, the
# Makefile, workflows) and no provider code. TESTING.md is there for the
# evidence commit a release leaves behind.
DOCS_ONLY = re.compile(r"(CHANGELOG\.md|changelog\.d/[^/]+\.md|README\.md|INSTALL\.md|TESTING\.md|docs/.+"
                       r"|templates/index\.md\.tmpl|\.github/ISSUE_TEMPLATE/bug_report\.md)")
ALLOWED = re.compile(r"(go\.mod|go\.sum|" + DOCS_ONLY.pattern[1:])
MAINTAINER_ID = "irashack <7109916+irashack@users.noreply.github.com>"


class Wait(Exception):
    """Nothing to do until something outside this run finishes."""


class Refused(Exception):
    """A step failed or a precondition does not hold: open an issue and block."""

    def __init__(self, step, message, advice):
        super().__init__(message)
        self.step, self.advice = step, advice


# ---------------------------------------------------------------- pure helpers

def parse_version(text):
    m = VERSION.fullmatch(text.lstrip("v"))
    if not m:
        raise ValueError("'" + text + "' is not X.Y.Z")
    return tuple(int(p) for p in m.groups())


def next_patch(version):
    major, minor, patch = parse_version(version)
    return "%d.%d.%d" % (major, minor, patch + 1)


def newest_tag(tags):
    """The highest vX.Y.Z among tag names, or None."""
    good = [t for t in tags if TAG.fullmatch(t)]
    return max(good, key=parse_version) if good else None


def go_version(text):
    """'go1.27.4', 'v1.27.4' or '1.27.4' as a comparable tuple."""
    m = re.fullmatch(r"(?:go|v)?(\d+)\.(\d+)(?:\.(\d+))?", text)
    if not m:
        raise ValueError("'" + text + "' is not a Go version")
    return (int(m.group(1)), int(m.group(2)), int(m.group(3) or 0))


def module_version(text):
    m = re.fullmatch(r"v(\d+)\.(\d+)\.(\d+)(?:[-+].*)?", text)
    if not m:
        raise ValueError("'" + text + "' is not a module version")
    return tuple(int(p) for p in m.groups())


def parse_govulncheck(stream):
    """govulncheck -json output (a sequence of JSON objects) to findings.

    Returns {osv id: {"module": path, "version": found, "fixed": version or None}},
    one entry per vulnerability and module.
    """
    decoder, pos, found = json.JSONDecoder(), 0, {}
    stream = stream.strip()
    while pos < len(stream):
        obj, end = decoder.raw_decode(stream, pos)
        pos = end
        while pos < len(stream) and stream[pos].isspace():
            pos += 1
        finding = obj.get("finding")
        if not finding or not finding.get("trace"):
            continue
        frame = finding["trace"][0]
        key = finding["osv"] + " " + frame.get("module", "")
        found.setdefault(key, {"osv": finding["osv"], "module": frame.get("module", ""),
                               "version": frame.get("version", ""), "fixed": finding.get("fixed_version") or None})
    return found


def choose_toolchain(current, needed, releases):
    """The toolchain to build with: the newest stable go1.X.Y at or above every
    needed version, on the current minor if that minor has one, else the
    newest stable release that does. None if no release fixes them all."""
    floor = max([go_version(n) for n in needed] + [go_version(current)])
    stable = sorted({go_version(r) for r in releases if re.fullmatch(r"go\d+\.\d+\.\d+", r)})
    fits = [v for v in stable if v >= floor]
    if not fits:
        return None
    cur = go_version(current)
    same_minor = [v for v in fits if v[:2] == cur[:2]]
    best = max(same_minor) if same_minor else max(fits)
    return "go%d.%d.%d" % best


def set_toolchain(gomod, toolchain):
    if re.search(r"(?m)^toolchain \S+$", gomod):
        return re.sub(r"(?m)^toolchain \S+$", "toolchain " + toolchain, gomod)
    return re.sub(r"(?m)^(go \S+)$", r"\1\n\ntoolchain " + toolchain, gomod, count=1)


def changelog_bullets(findings, toolchain):
    """User-facing bullets for the fixes, in CHANGELOG.md's voice."""
    lines, stdlib = [], sorted({f["osv"] for f in findings if f["module"] == "stdlib"})
    if stdlib:
        lines.append("- Built with Go %s (`go.mod` toolchain %s), whose standard library\n  fixes %s."
                     % (toolchain[2:], toolchain, ", ".join(stdlib)))
    mods = {}
    for f in findings:
        if f["module"] != "stdlib":
            mods.setdefault(f["module"], set()).add(f["osv"])
    for mod in sorted(mods):
        lines.append("- Built with a newer `%s`, which fixes %s." % (mod, ", ".join(sorted(mods[mod]))))
    return "\n".join(lines)


def prepare_release(files, old, new, bullets, fragments, date):
    """The release commit's text changes, as 3.2.3's (c8549df) were made.

    files maps path to content for README.md, docs/index.md,
    templates/index.md.tmpl, .github/ISSUE_TEMPLATE/bug_report.md, INSTALL.md
    and CHANGELOG.md; returns the same map changed. Refuses (ValueError)
    rather than leave a file half-updated.
    """
    out = dict(files)
    q_old, q_new = re.escape(old), new
    under = "V" + new.replace(".", "_")

    def sub(path, pattern, repl, count=0, need=True):
        text, n = re.subn(pattern, repl, out[path], count=count)
        if need and n == 0:
            raise ValueError(path + ": no match for " + pattern)
        out[path] = text

    sub("README.md", r"Release \*\*" + q_old + r"\*\*", "Release **" + q_new + "**")
    sub("README.md", r'version = "' + q_old + '"', 'version = "' + q_new + '"')
    sub("docs/index.md", r"Release " + q_old + " supports", "Release " + q_new + " supports")
    sub("templates/index.md.tmpl", r"Release " + q_old + " supports", "Release " + q_new + " supports")
    sub(".github/ISSUE_TEMPLATE/bug_report.md", r"for example " + q_old + r"\.", "for example " + q_new + ".")

    install = out["INSTALL.md"]
    cut = install.find("\n## Upgrade from ")
    if cut < 0:
        raise ValueError("INSTALL.md: no '## Upgrade from' section")
    head, tail = install[:cut], install[cut:]
    for pattern, repl in [
        (r'version = "' + q_old + '"', 'version = "' + q_new + '"'),
        (r"release v" + q_old + r"\]\(https://github\.com/irashack/terraform-provider-pocketid/releases/tag/v" + q_old + r"\)",
         "release v" + q_new + "](https://github.com/irashack/terraform-provider-pocketid/releases/tag/v" + q_new + ")"),
        (r"(?m)^version=" + q_old + "$", "version=" + q_new),
        (r"from the v" + q_old + " release notes", "from the v" + q_new + " release notes"),
        (r"(?m)^expected_manifest_sha256=\S+$", "expected_manifest_sha256=RECORDED_IN_THE_" + under + "_RELEASE_NOTES"),
    ]:
        head, n = re.subn(pattern, repl, head)
        if n == 0:
            raise ValueError("INSTALL.md: no match for " + pattern)
    section = (
        "\n## Upgrade from %(old)s to %(new)s\n\n"
        "%(new)s is a security patch release (CHANGELOG.md, \"%(new)s\"); the provider code,\n"
        "the tested servers, resources, attributes and defaults are %(old)s's. State\n"
        "written by %(old)s loads as it is, with no change to the source address: switch\n"
        "the provider to `%(new)s` (verify and add the v%(new)s archive to a filesystem\n"
        "mirror first), run `tofu init -upgrade` (or `terraform init -upgrade`), commit\n"
        "the lockfile and require an empty refreshed plan. From an older release, follow\n"
        "the next section with `%(new)s` in its place.\n"
    ) % {"old": old, "new": new}
    out["INSTALL.md"] = head + section + tail

    body = bullets + ("\n" + "\n".join(f.rstrip("\n") for f in fragments) if fragments else "")
    entry = ("## %s — %s\n\nA security patch release: no resource, attribute or default changed;\n"
             "state written by %s loads as it is (INSTALL.md, \"Upgrade from %s to %s\").\n\n%s\n\n"
             % (new, date, old, old, new, body))
    if not out["CHANGELOG.md"].startswith("# Changelog\n\n"):
        raise ValueError("CHANGELOG.md does not start with '# Changelog'")
    out["CHANGELOG.md"] = out["CHANGELOG.md"].replace("# Changelog\n\n", "# Changelog\n\n" + entry, 1)
    return out


def release_problems(paths, commits):
    """Why the change since the last release is not an automatic release, or [].

    paths: the files changed since the last release tag. commits: the commits
    since it, each {"sha", "author" ("Name <email>"), "message", "paths"}.
    Every path must be on the allow-list, and every commit must be the
    maintainer's and either an automatic release commit or docs-only.
    """
    problems = ["%s is outside what an automatic release may change" % p for p in paths if not ALLOWED.fullmatch(p)]
    for c in commits:
        if c["author"] != MAINTAINER_ID:
            problems.append("%s is by %s, not the maintainer identity" % (c["sha"][:12], c["author"]))
        elif not TRAILER.search(c["message"]) and not all(DOCS_ONLY.fullmatch(p) for p in c["paths"]):
            problems.append("%s (%s) is neither an automatic release commit nor docs-only"
                            % (c["sha"][:12], c["message"].splitlines()[0] if c["message"] else ""))
    return problems


def changelog_section(changelog, version):
    """The body of CHANGELOG.md's section for version, or ''."""
    m = re.search(r"(?ms)^## " + re.escape(version) + r" .*?\n(.*?)(?=^## |\Z)", changelog)
    return m.group(1).strip() if m else ""


def verification_section(digest, release_run, commit, acceptance, proofs, old, version, summary):
    return ("## Verification\n"
            "SHA256SUMS digest: `%s` (signature verified against `release-signing-key.asc`).\n\n"
            "Validation: release run %s passed `make check`, `make vuln` and `make test-acc-matrix` on every\n"
            "fixture version. On the tagged commit (%s) the full acceptance suites passed on every supported\n"
            "Pocket ID version (Forgejo run #%s), and a %s-stamped build passed `tests/native/lifecycle.py`,\n"
            "`tests/native/upgrade.py` and `tests/native/application_config.py` (the last two starting from the\n"
            "published %s archive, taken over with an empty plan) with Terraform and OpenTofu (Forgejo run #%s).\n"
            "An automatic security patch release: %s See CHANGELOG.md and TESTING.md.\n"
            % (digest, release_run, commit[:7], acceptance, version, old, proofs, summary))


# ------------------------------------------------------------ the outside world

class World:
    def __init__(self, dry_run):
        self.dry_run = dry_run
        self.env = dict(os.environ)
        self.env["PATH"] = os.pathsep.join([str(t) for t in TOOLS] + [self.env.get("PATH", "")])
        self.env.pop("GH_TOKEN", None)
        self.env.pop("GITHUB_TOKEN", None)
        self.token = None
        self.minted = None
        self.root = ROOT
        self.sleep = time.sleep

    # -- processes
    def run(self, args, cwd=None, env=None, check=True, input=None):
        p = subprocess.run(args, cwd=cwd or self.root, env=env or self.env, input=input, text=True,
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if check and p.returncode != 0:
            raise subprocess.CalledProcessError(p.returncode, args[:2], p.stdout)
        return p

    def git(self, *args, cwd=None, check=True):
        return self.run(["git", *args], cwd=cwd, check=check).stdout.strip()

    def write(self, what):
        """True when a write may go ahead; in a dry run, say what it would be."""
        if self.dry_run:
            print("dry run: would " + what)
            return False
        return True

    # -- Forgejo, through the configured API command (its token never reaches argv)
    def forgejo(self, method, path, body=None):
        args = [FORGEJO_API, path, "-X", method]
        if body is not None:
            args += ["-H", "Content-Type: application/json", "-d", "@-"]
        p = self.run(args, input=json.dumps(body) if body is not None else None, check=False)
        if p.returncode != 0:
            raise RuntimeError("Forgejo " + method + " " + path + " failed: " + p.stdout[-300:])
        return json.loads(p.stdout) if p.stdout.strip() else None

    def forgejo_runs(self):
        return self.forgejo("GET", "repos/" + FORGEJO_REPO + "/actions/runs?limit=50")["workflow_runs"]

    def open_issue(self, title, body):
        """Comment on the open issue with this title, or open one. Returns its number."""
        for issue in self.forgejo("GET", "repos/" + FORGEJO_REPO + "/issues?state=open&type=issues&limit=50"):
            if issue["title"] == title:
                if self.write("comment on #%d (%s)" % (issue["number"], title)):
                    self.forgejo("POST", "repos/%s/issues/%d/comments" % (FORGEJO_REPO, issue["number"]), {"body": body})
                return issue["number"]
        if self.write("open an issue '" + title + "'"):
            return self.forgejo("POST", "repos/" + FORGEJO_REPO + "/issues", {"title": title, "body": body})["number"]
        return None

    # -- GitHub
    def mint(self, fresh=False):
        """A token for this repository alone, kept in memory for TOKEN_AGE at most.

        A minted token can be revoked long before its hour: the issuer may end
        its lease with the login that created it, which may have minutes left."""
        if self.token and not fresh and time.monotonic() - self.minted < TOKEN_AGE:
            return self.token
        first = self.token is None
        data = json.loads(self.run(MINT).stdout)["data"]
        repos = [r["full_name"] for r in data.get("repositories") or []]
        if repos != [GITHUB_REPO]:
            raise Refused("mint", "the minted token covers " + str(repos) + ", not only " + GITHUB_REPO,
                          "check the repositories the mint command's token is scoped to")
        self.token, self.minted = data["token"], time.monotonic()
        if first:
            print("minted a token: permissions " + json.dumps(data.get("permissions")) + ", repositories " + str(repos))
        return self.token

    def github(self, method, path, body=None, auth=True, retried=False):
        headers = {"Accept": "application/vnd.github+json", "User-Agent": "pocketid-auto-release"}
        data = json.dumps(body).encode() if body is not None else None
        for attempt in range(len(RATE_LIMIT_BACKOFF) + 1):
            if auth:
                headers["Authorization"] = "Bearer " + self.mint(fresh=retried)
            req = urllib.request.Request("https://api.github.com/" + path, data=data, method=method, headers=headers)
            try:
                with urllib.request.urlopen(req, timeout=60) as r:
                    payload = r.read()
                    return json.loads(payload) if payload else None
            except urllib.error.HTTPError as e:
                if e.code == 404:
                    return None
                text = e.read()[:300]
                if e.code == 401 and auth and not retried:
                    # Revoked under us; GitHub did nothing, so a retry is safe.
                    return self.github(method, path, body, auth, retried=True)
                wait = rate_limit_wait(e.code, e.headers, text)
                if wait is None:
                    raise RuntimeError("GitHub %s %s: %d %s" % (method, path, e.code, text))
                # A rate limit refused the call before GitHub did anything, so waiting and
                # asking again is safe; past the backoff it waits for the next hourly run
                # instead of filing an issue that blocks every run after it.
                if attempt == len(RATE_LIMIT_BACKOFF) or wait > RATE_LIMIT_BACKOFF[attempt]:
                    raise Wait("GitHub rate limit on %s %s (%d); the next run asks again" % (method, path, e.code))
                print("GitHub rate limit on %s %s; asking again in %d s" % (method, path, wait))
                self.sleep(wait)

    def gh_env(self):
        # Fresh for each command: a command may run for minutes.
        env = dict(self.env)
        env["GH_TOKEN"] = self.mint(fresh=True)
        return env


# --------------------------------------------------------------------- state

def rate_limit_wait(code, headers, text):
    """Seconds to wait when an HTTP error is GitHub's rate limit, or None when it is not.

    GitHub answers a spent limit with 429, or 403 with x-ratelimit-remaining 0, and a
    secondary limit with 403 or 429 naming it; retry-after or x-ratelimit-reset says when."""
    if code not in (403, 429):
        return None
    headers = headers or {}
    remaining = headers.get("x-ratelimit-remaining")
    if code == 403 and remaining != "0" and b"rate limit" not in (text or b"").lower():
        return None
    if headers.get("retry-after", "").isdigit():
        return max(1, int(headers["retry-after"]))
    if headers.get("x-ratelimit-reset", "").isdigit():
        return max(1, int(headers["x-ratelimit-reset"]) - int(time.time()) + 1)
    return 60


def load_state():
    try:
        return json.loads((STATE / "state.json").read_text())
    except (OSError, ValueError):
        return {}


def save_state(world, state):
    if world.dry_run:
        return
    STATE.mkdir(parents=True, exist_ok=True)
    tmp = STATE / "state.json.tmp"
    tmp.write_text(json.dumps(state, indent=1))
    tmp.replace(STATE / "state.json")


def blocked(world, state):
    """The number of the open issue that blocks runs, or None (clearing a closed one)."""
    number = state.get("blocked_by")
    if not number:
        return None
    issue = world.forgejo("GET", "repos/%s/issues/%d" % (FORGEJO_REPO, number))
    if issue and issue.get("state") == "open":
        return number
    state.pop("blocked_by", None)
    save_state(world, state)
    return None


# --------------------------------------------------------------------- steps

def published_releases(world, auth=True):
    """Releases by tag, drafts included. Always with a token: unauthenticated calls
    share 60 an hour per address with everything else behind it, and ran out on
    2026-11-26 (issue 20)."""
    out, page = {}, 1
    while True:
        batch = world.github("GET", "repos/%s/releases?per_page=100&page=%d" % (GITHUB_REPO, page), auth=auth) or []
        for r in batch:
            out[r["tag_name"]] = r
        if len(batch) < 100:
            return out
        page += 1


def last_published(releases):
    tags = [t for t, r in releases.items() if not r["draft"] and not r["prerelease"] and TAG.fullmatch(t)]
    return newest_tag(tags)


def github_half(world, tag, releases):
    """Step 1, for a private tag that GitHub has not published."""
    version = tag[1:]
    commit = world.git("rev-parse", tag + "^{commit}")
    print("step 1: GitHub half of " + tag + " (" + commit[:12] + ")")
    releases = published_releases(world)
    remote_tag = world.github("GET", "repos/%s/git/ref/tags/%s" % (GITHUB_REPO, tag))
    branch = world.github("GET", "repos/%s/branches/main-maintenance" % GITHUB_REPO)
    private_head = world.git("rev-parse", "private/main-maintenance")
    if not remote_tag or not branch or branch["commit"]["sha"] != private_head:
        if world.write("push main-maintenance and " + tag + " with scripts/push-public.py"):
            p = world.run([sys.executable, "scripts/push-public.py", "main-maintenance", tag], env=world.gh_env(), check=False)
            if p.returncode != 0:
                raise Refused("push", p.stdout[-800:], "read the refusal; push-public.py names what it would not push")
        raise Wait("pushed; GitHub's CI on " + commit[:12] + " runs next")
    runs = (world.github("GET", "repos/%s/actions/workflows/ci.yml/runs?head_sha=%s" % (GITHUB_REPO, commit)) or {}).get("workflow_runs", [])
    if not runs:
        raise Wait("no GitHub CI run on " + commit[:12] + " yet")
    ci = runs[0]
    if ci["status"] != "completed":
        raise Wait("GitHub CI run " + str(ci["id"]) + " is " + ci["status"])
    if ci["conclusion"] != "success":
        raise Refused("public CI", "GitHub CI run %s on %s concluded %s" % (ci["html_url"], commit[:12], ci["conclusion"]),
                      "fix main-maintenance by hand; the tag stays, so the next version is used if the tagged source is wrong")
    release = releases.get(tag)
    if not release:
        tag_date = world.git("for-each-ref", "--format=%(creatordate:iso-strict)", "refs/tags/" + tag)
        dispatches = (world.github("GET", "repos/%s/actions/workflows/release.yml/runs?event=workflow_dispatch&per_page=20" % GITHUB_REPO) or {}).get("workflow_runs", [])
        mine = [r for r in dispatches if r["created_at"] >= datetime.datetime.fromisoformat(tag_date).astimezone(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")]
        if not mine:
            if world.write("dispatch the Release workflow for " + tag):
                world.github("POST", "repos/%s/actions/workflows/release.yml/dispatches" % GITHUB_REPO,
                             {"ref": "main-maintenance", "inputs": {"tag": tag}})
            raise Wait("Release workflow dispatched for " + tag)
        run = mine[0]
        if run["status"] != "completed":
            raise Wait("Release run " + str(run["id"]) + " is " + run["status"])
        raise Refused("release workflow", "Release run %s concluded %s and left no draft" % (run["html_url"], run["conclusion"]),
                      "read the run; rerun it with the same tag only if the tagged source is right (RELEASE_CHECKLIST.md)")
    if not release["draft"]:
        return
    verify = world.run(["bash", "scripts/release-verify.sh", version], env=world.gh_env(), check=False)
    m = re.search(r"SHA256SUMS digest: ([0-9a-f]{64})", verify.stdout)
    if verify.returncode != 0 or not m:
        raise Refused("draft verification", verify.stdout[-800:], "the draft's files or signature do not verify: do not publish; investigate the release run")
    digest = m.group(1)
    runs = world.forgejo_runs()
    acceptance = next((r for r in runs if r["workflow_id"] == "acceptance.yml" and r["commit_sha"] == commit
                       and r.get("trigger_event") == "push" and r["status"] == "success"), None)
    proofs = next((r for r in runs if r["workflow_id"] == "release-proofs.yml" and r["commit_sha"] == commit
                   and r["status"] == "success" and proof_inputs(r).get("version") == version), None)
    old = proof_inputs(proofs).get("old_version", "the previous") if proofs else "the previous"
    changelog = world.git("show", tag + ":CHANGELOG.md")
    summary = " ".join(changelog_section(changelog, version).split())
    run_id = (world.github("GET", "repos/%s/actions/workflows/release.yml/runs?event=workflow_dispatch&per_page=1" % GITHUB_REPO) or {}).get("workflow_runs", [{}])[0].get("id", "?")
    notes = (release.get("body") or "").rstrip() + "\n\n" + verification_section(
        digest, run_id, commit, acceptance["index_in_repo"] if acceptance else "?",
        proofs["index_in_repo"] if proofs else "?", old, version, summary)
    if world.write("publish " + tag + " with digest " + digest):
        world.github("PATCH", "repos/%s/releases/%d" % (GITHUB_REPO, release["id"]), {"body": notes, "draft": False})
    registries = world.run([sys.executable, "scripts/release-registries.py", version], check=False).stdout.strip()
    world.open_issue("Release " + version + " (automatic security patch)",
                     "Published %s: commit `%s`, SHA256SUMS digest `%s`.\n\n%s\n\nLeft by hand: the TESTING.md evidence record "
                     "and INSTALL.md's digest, as for 3.2.3, and telling whoever installs a pinned commit to pick it up."
                     % (tag, commit, digest, registries))
    print("published " + tag)


def private_tags(world):
    """The private remote's tags, {name: commit}, read without fetching them all:
    a clone that also has the upstream remote can hold old tags of the same name."""
    out = {}
    for line in world.git("ls-remote", "--tags", "private").splitlines():
        sha, ref = line.split("\t")
        name = ref[len("refs/tags/"):]
        if name.endswith("^{}"):
            out[name[:-3]] = sha
        else:
            out.setdefault(name, sha)
    return out


def local_tag(world, tag, commit):
    """Make the local tag match the private remote's, or refuse."""
    if not tag:
        return
    if not commit:
        raise Refused("tags", tag + " is published on GitHub but not a tag on the private remote",
                      "the private remote is the source of truth: find out how the tag went missing")
    have = world.git("rev-parse", "-q", "--verify", "refs/tags/" + tag + "^{commit}", check=False)
    if not have:
        world.git("fetch", "-q", "--no-tags", "private", "refs/tags/%s:refs/tags/%s" % (tag, tag))
    elif have != commit:
        raise Refused("tags", "the local %s is %s, the private remote's is %s" % (tag, have[:12], commit[:12]),
                      "delete the local tag in the checkout the script runs from (git tag -d %s)" % tag)


def proof_inputs(run):
    try:
        return json.loads(run.get("event_payload") or "{}").get("inputs") or {}
    except ValueError:
        return {}


def merge_auto_pr(world):
    """Step 2. True when there was an automatic pull request to look at."""
    prs = world.forgejo("GET", "repos/%s/pulls?state=open&limit=50" % FORGEJO_REPO) or []
    auto = [p for p in prs if p["head"]["ref"].startswith("auto/security-v")]
    if not auto:
        return False
    pr = auto[0]
    sha = pr["head"]["sha"]
    world.git("fetch", "-q", "private", sha)
    check_releasable(world, sha)
    status = world.forgejo("GET", "repos/%s/commits/%s/status" % (FORGEJO_REPO, sha))
    state = status.get("state") if status else None
    print("step 2: automatic pull request #%d (%s) is %s" % (pr["number"], sha[:12], state))
    if state in (None, "", "pending"):
        raise Wait("checks on #%d are still running" % pr["number"])
    if state != "success":
        raise Refused("pull request checks", "the checks on #%d (%s) are %s" % (pr["number"], sha[:12], state),
                      "fix the branch by hand or close the pull request; the next scan opens a new one")
    if world.write("rebase-merge #%d" % pr["number"]):
        world.forgejo("POST", "repos/%s/pulls/%d/merge" % (FORGEJO_REPO, pr["number"]), {"Do": "rebase"})
    return True


def tag_merged(world, releases):
    """Step 3. True when main-maintenance's head is an untagged automatic release commit."""
    head = world.git("rev-parse", "private/main-maintenance")
    m = TRAILER.search(world.git("log", "-1", "--format=%B", head))
    if not m:
        return False
    tag = m.group(1)
    if world.git("tag", "--points-at", head):
        return False
    version, old = tag[1:], last_published(releases)
    print("step 3: %s is the merged release commit for %s (last published %s)" % (head[:12], tag, old))
    if check_releasable(world, head) != old:
        raise Refused("tag", "the last tag before %s is not the last published release %s" % (head[:12], old),
                      "finish or delete the unpublished tag by hand")
    runs = world.forgejo_runs()
    acc = [r for r in runs if r["workflow_id"] == "acceptance.yml" and r["commit_sha"] == head and r.get("trigger_event") == "push"]
    if not acc or acc[0]["status"] in ("waiting", "running", "blocked", "queued"):
        raise Wait("the acceptance push run on " + head[:12] + " has not finished")
    if acc[0]["status"] != "success":
        raise Refused("acceptance", "the acceptance push run #%s on %s is %s" % (acc[0]["index_in_repo"], head[:12], acc[0]["status"]),
                      "reproduce with scripts/local-pocketid.py, fix by hand; do not tag")
    proofs = [r for r in runs if r["workflow_id"] == "release-proofs.yml" and r["commit_sha"] == head
              and proof_inputs(r).get("version") == version and proof_inputs(r).get("old_version") == old[1:]]
    if not proofs:
        if world.write("dispatch release-proofs for %s from %s" % (version, old[1:])):
            world.forgejo("POST", "repos/%s/actions/workflows/release-proofs.yml/dispatches" % FORGEJO_REPO,
                          {"ref": "main-maintenance", "inputs": {"version": version, "old_version": old[1:]}})
        raise Wait("release proofs dispatched")
    if proofs[0]["status"] != "success":
        if proofs[0]["status"] in ("waiting", "running", "blocked", "queued"):
            raise Wait("release proofs run #%s is %s" % (proofs[0]["index_in_repo"], proofs[0]["status"]))
        raise Refused("release proofs", "release-proofs run #%s on %s is %s" % (proofs[0]["index_in_repo"], head[:12], proofs[0]["status"]),
                      "read the run's summary, reproduce with scripts/local-pocketid.py; do not tag")
    with worktree(world, head) as tree:
        toolchain = gomod_toolchain((tree / "go.mod").read_text())
        env = dict(world.env, GOTOOLCHAIN=toolchain)
        vuln = world.run(["make", "vuln"], cwd=tree, env=env, check=False)
        if vuln.returncode != 0:
            raise Refused("make vuln", vuln.stdout[-800:], "a new finding appeared since the scan; the next scan picks it up once this issue is closed")
    if world.write("tag %s on %s and push it to the private remote" % (tag, head[:12])):
        world.git(*MAINTAINER, "tag", "-a", tag, "-m", tag, head)
        world.git("push", "-q", "private", tag)
    return True


def check_releasable(world, head):
    """Refuse unless everything since the last release tag before head may be released automatically."""
    tag = world.git("describe", "--tags", "--abbrev=0", "--match", "v[0-9]*.[0-9]*.[0-9]*", head)
    paths = world.git("diff", "--name-only", tag, head).split("\n")
    commits = []
    for sha in world.git("rev-list", "--reverse", tag + ".." + head).split():
        author, message = world.git("show", "-s", "--format=%an <%ae>%x00%B", sha).split("\x00", 1)
        changed = world.git("diff-tree", "--no-commit-id", "--name-only", "-r", "-m", "--first-parent", sha)
        commits.append({"sha": sha, "author": author, "message": message, "paths": changed.split()})
    problems = release_problems([p for p in paths if p], commits)
    if problems:
        raise Refused("allow-list", "since %s, %s:\n%s" % (tag, head[:12], "\n".join(problems)),
                      "this is not a security patch the script may release: release it by hand (RELEASE_CHECKLIST.md), "
                      "or close an automatic pull request that changed more than it should")
    return tag


def gomod_toolchain(gomod):
    m = re.search(r"(?m)^toolchain (go\S+)$", gomod)
    if not m:
        raise Refused("toolchain", "go.mod names no toolchain", "add one by hand")
    return m.group(1)


class worktree:
    """A detached worktree of a commit under the state directory, removed after."""

    def __init__(self, world, commit, branch=None):
        self.world, self.commit, self.branch = world, commit, branch

    def __enter__(self):
        STATE.mkdir(parents=True, exist_ok=True)
        self.path = Path(tempfile.mkdtemp(prefix="tree-", dir=STATE))
        args = ["worktree", "add", "-q"] + (["-b", self.branch] if self.branch else ["--detach"]) + [str(self.path), self.commit]
        self.world.git(*args)
        return self.path

    def __exit__(self, *exc):
        self.world.git("worktree", "remove", "--force", str(self.path), check=False)
        shutil.rmtree(self.path, ignore_errors=True)
        if self.branch:
            self.world.git("branch", "-D", self.branch, check=False)


def scan(world, state, releases, force):
    """Step 4."""
    last = state.get("last_scan")
    now = datetime.datetime.now(datetime.timezone.utc)
    if last and not force and now - datetime.datetime.fromisoformat(last) < SCAN_INTERVAL:
        print("step 4: last scan " + last + "; the next is due a week after it")
        return
    tag = last_published(releases)
    version = tag[1:]
    print("step 4: scanning the published %s linux_amd64 binary" % tag)
    govuln = re.search(r"govulncheck@(v[\d.]+)", (ROOT / "Makefile").read_text()).group(1)
    with tempfile.TemporaryDirectory(dir=STATE if STATE.exists() else None) as tmp:
        archive = Path(tmp) / "provider.zip"
        url = "https://github.com/%s/releases/download/%s/terraform-provider-pocketid_%s_linux_amd64.zip" % (GITHUB_REPO, tag, version)
        with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "pocketid-auto-release"}), timeout=120) as r:
            archive.write_bytes(r.read())
        with zipfile.ZipFile(archive) as z:
            name = next(n for n in z.namelist() if n.startswith("terraform-provider-pocketid_"))
            z.extract(name, tmp)
        p = world.run(["go", "run", GOVULNCHECK + "@" + govuln, "-mode=binary", "-format=json", str(Path(tmp) / name)], check=False)
        if p.returncode != 0:
            raise Refused("scan", p.stdout[-800:], "govulncheck could not scan the release binary")
        findings = parse_govulncheck(p.stdout[p.stdout.find("{"):] if "{" in p.stdout else "")
    fixed = [f for f in findings.values() if f["fixed"]]
    unfixed = [f for f in findings.values() if not f["fixed"]]
    for f in findings.values():
        print("  %s in %s@%s, fixed in %s" % (f["osv"], f["module"], f["version"], f["fixed"] or "nothing yet"))
    if not findings:
        print("  no vulnerabilities in " + tag)
    if unfixed:
        world.open_issue(UNFIXED_TITLE, "The weekly scan of the published %s binary found vulnerabilities with no fixed version:\n\n%s\n\n"
                         "Nothing to do until a fix is published; the scan proposes it then." %
                         (tag, "\n".join("- %s in `%s@%s`" % (f["osv"], f["module"], f["version"]) for f in unfixed)))
    if fixed:
        bump(world, tag, fixed)
    state["last_scan"] = now.isoformat(timespec="seconds")
    save_state(world, state)


def bump(world, tag, fixed):
    old = tag[1:]
    new = next_patch(old)
    branch = "auto/security-v" + new
    base = world.git("rev-parse", "private/main-maintenance")
    check_releasable(world, base)
    if world.git("ls-remote", "--heads", "private", branch):
        print("  %s already exists on the private remote; not preparing it again" % branch)
        return
    print("  preparing %s on main-maintenance %s" % (branch, base[:12]))
    with worktree(world, base, branch) as tree:
        gomod = (tree / "go.mod").read_text()
        toolchain = gomod_toolchain(gomod)
        stdlib = [f["fixed"] for f in fixed if f["module"] == "stdlib"]
        if stdlib:
            with urllib.request.urlopen("https://go.dev/dl/?mode=json&include=all", timeout=60) as r:
                releases = [x["version"] for x in json.load(r) if x.get("stable")]
            chosen = choose_toolchain(toolchain, ["go" + s.lstrip("v") for s in stdlib], releases)
            if not chosen:
                raise Refused("scan", "no stable Go release fixes " + ", ".join(stdlib), "wait for Go to publish one")
            toolchain = chosen
            (tree / "go.mod").write_text(set_toolchain(gomod, toolchain))
        env = dict(world.env, GOTOOLCHAIN=toolchain)
        for f in fixed:
            if f["module"] == "stdlib":
                continue
            world.run(["go", "get", f["module"] + "@latest"], cwd=tree, env=env)
            got = re.search(r"(?m)^\s*" + re.escape(f["module"]) + r" (v\S+)", (tree / "go.mod").read_text())
            if not got or module_version(got.group(1)) < module_version(f["fixed"]):
                raise Refused("scan", "%s@latest is not at %s or later" % (f["module"], f["fixed"]), "bump it by hand")
        world.run(["go", "mod", "tidy"], cwd=tree, env=env)
        govuln = re.search(r"govulncheck@(v[\d.]+)", (tree / "Makefile").read_text()).group(1)
        check = world.run(["go", "run", GOVULNCHECK + "@" + govuln, "./..."], cwd=tree, env=env, check=False)
        if check.returncode != 0:
            raise Refused("scan", check.stdout[-800:], "the bump leaves findings; fix by hand")
        paths = ["README.md", "docs/index.md", "templates/index.md.tmpl", ".github/ISSUE_TEMPLATE/bug_report.md", "INSTALL.md", "CHANGELOG.md"]
        fragments = sorted(p for p in (tree / "changelog.d").glob("*.md") if p.name != "README.md")
        files = prepare_release({p: (tree / p).read_text() for p in paths}, old, new,
                                changelog_bullets(fixed, toolchain), [p.read_text() for p in fragments],
                                datetime.date.today().isoformat())
        for p, text in files.items():
            (tree / p).write_text(text)
        for p in fragments:
            p.unlink()
        world.git("add", "-A", cwd=tree)
        message = ("release: %s, security patch\n\nAn automatic security patch release (scripts/auto-release.py): %s\n\n"
                   "Auto-release: v%s\n%s\n" % (new, ", ".join(sorted({f["osv"] for f in fixed})), new, COAUTHOR))
        world.run(["git", *MAINTAINER, "commit", "-q", "-F", "-"], cwd=tree, input=message)
        checks = world.run(["make", "check", "docs-check"], cwd=tree, env=env, check=False)
        if checks.returncode != 0:
            raise Refused("scan", checks.stdout[-800:], "the prepared release commit fails make check or docs-check; prepare it by hand")
        if world.write("push %s and open a pull request for %s" % (branch, new)):
            world.git("push", "-q", "private", branch, cwd=tree)
            pr = world.forgejo("POST", "repos/%s/pulls" % FORGEJO_REPO, {
                "title": "release: %s, security patch" % new, "head": branch, "base": "main-maintenance",
                "body": "Automatic security patch release (scripts/auto-release.py).\n\n" + changelog_bullets(fixed, toolchain)
                        + "\n\nMerged automatically once the checks pass; then the release gates, the tag and the GitHub release follow."
                        + "\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)"})
            world.open_issue("Release " + new + " (automatic security patch)",
                             "Pull request #%d prepares %s for %s." % (pr["number"], new, ", ".join(sorted({f["osv"] for f in fixed}))))
        else:
            print(world.git("show", "--stat", "HEAD", cwd=tree))


# ---------------------------------------------------------------------- main

def load_config():
    """Fill FORGEJO_REPO, FORGEJO_API and MINT from CONFIG, or exit saying what is missing."""
    global FORGEJO_REPO, FORGEJO_API, MINT
    try:
        config = json.loads(CONFIG.read_text())
        repo, api, mint = config["forgejo_repo"], config["forgejo_api"], config["mint"]
        if not (isinstance(repo, str) and isinstance(api, str) and isinstance(mint, list) and mint):
            raise ValueError("forgejo_repo and forgejo_api must be strings, mint a non-empty list")
    except (OSError, ValueError, KeyError, TypeError) as e:
        sys.exit("auto-release: cannot use %s (%s); see CONFIG in this script" % (CONFIG, e))
    FORGEJO_REPO, FORGEJO_API, MINT = repo, api, [str(a) for a in mint]


def main(argv):
    parser = argparse.ArgumentParser(description="Automatic security patch releases, one step per run.")
    parser.add_argument("--dry-run", action="store_true", help="report the step; write nothing")
    parser.add_argument("--force-scan", action="store_true", help="scan even if the last scan is under a week old")
    args = parser.parse_args(argv)
    # Lines reach a log file in the order they happened.
    sys.stdout.reconfigure(line_buffering=True)
    load_config()
    world = World(args.dry_run)
    STATE.mkdir(parents=True, exist_ok=True)
    with open(STATE / "lock", "w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("another run holds the lock")
            return 0
        return run(world, args)


def run(world, args):
    state = load_state()
    step = "start"
    try:
        if world.git("status", "--porcelain"):
            raise Refused("start", "the checkout " + str(ROOT) + " has local changes", "run from a clean checkout of main-maintenance")
        world.git("fetch", "-q", "--no-tags", "--prune", "private")
        number = blocked(world, state)
        if number:
            print("blocked by open issue #%d; close it to resume" % number)
            return 0
        if args.dry_run:
            world.mint()
        step = "releases"
        releases = published_releases(world)
        tags = private_tags(world)
        pending = [t for t in tags if TAG.fullmatch(t) and (t not in releases or releases[t]["draft"])
                   and parse_version(t) > parse_version(last_published(releases) or "v0.0.0")]
        for t in pending + [last_published(releases)]:
            local_tag(world, t, tags.get(t))
        if pending:
            step = "GitHub half"
            github_half(world, newest_tag(pending), releases)
            return 0
        step = "merge"
        if merge_auto_pr(world):
            return 0
        step = "tag"
        if tag_merged(world, releases):
            return 0
        step = "scan"
        scan(world, state, releases, args.force_scan)
    except Wait as w:
        print("waiting: " + str(w))
    except Exception as e:  # every failure, expected or not, files its issue
        where = e.step if isinstance(e, Refused) else step
        detail = str(e) + ("\n" + e.output[-800:] if getattr(e, "output", None) else "")
        advice = e.advice if isinstance(e, Refused) else "read the error; rerun with --dry-run to see the state"
        print("refused at %s: %s" % (where, detail), file=sys.stderr)
        number = world.open_issue("Automatic release: %s failed" % where,
                                  "`scripts/auto-release.py` stopped at **%s** (%s UTC).\n\n```\n%s\n```\n\nWhat to do: %s.\n\n"
                                  "Runs stay blocked until this issue is closed."
                                  % (where, datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M"), detail[-1500:], advice))
        if number:
            state["blocked_by"] = number
            save_state(world, state)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
