#!/usr/bin/env python3
"""Disposable official-image fixture. Seeds only its fresh SQLite database.

Usage: disposable-pocketid.py VERSION -- COMMAND [ARGS...]
Credentials exist only in this process and child environment. No production URL
or database input is accepted. The temporary container is removed on exit.
"""
import hashlib
import io
import json
import os
import re
from pathlib import Path
import secrets
import sqlite3
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request
import uuid


def check_failure_log_path(path):
    """Refuse a failure-log destination that already exists (a file, a
    directory or a symlink, even a dangling one) or whose directory is
    missing, before any container is started."""
    if os.path.lexists(path):
        raise ValueError("POCKETID_FIXTURE_FAILURE_LOG must name a path that does not exist yet")
    if not os.path.isdir(os.path.dirname(os.path.abspath(path))):
        raise ValueError("POCKETID_FIXTURE_FAILURE_LOG must be in an existing directory")


def write_failure_log(path, data):
    """Create path exclusively with mode 0600 and write data to it. O_EXCL
    with O_CREAT fails on any existing entry, symlinks included, so the raw
    output can never land in, or through, a file someone else prepared."""
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_CLOEXEC", 0)
    fd = os.open(path, flags, 0o600)
    try:
        os.fchmod(fd, 0o600)
        view = memoryview(data)
        while view:
            written = os.write(fd, view)
            view = view[written:]
    finally:
        os.close(fd)


def host_reach(platform):
    """What a listener the tests run on the host needs for the container to
    reach it: extra `docker run` arguments and the address the listener binds.

    Tests that serve an endpoint for Pocket ID to call (the SCIM sync test)
    advertise it as host.docker.internal and bind POCKETID_TEST_HOST_BIND.
    The macOS runtimes (OrbStack here) define that name and forward it to
    services bound to the host's loopback address, so nothing is exposed.
    Docker Engine on Linux, such as a GitHub runner, defines neither: the name
    is added with host-gateway (the bridge network's gateway address), and a
    loopback listener does not answer there, so the listener binds every
    interface for the length of the test."""
    if platform.startswith("linux"):
        return ["--add-host", "host.docker.internal:host-gateway"], "0.0.0.0"
    return [], "127.0.0.1"


# Pocket ID 2.19.0 limits where SCIM requests may go to private and loopback
# addresses (its own default). The tests' SCIM endpoint is the host, reached as
# host.docker.internal: Docker on Linux maps that to a private bridge address,
# but rootless Podman maps it to a link-local one, so the range is added. Older
# servers ignore the variable.
SCIM_ALLOWED_HOSTS = "OUTBOUND_ALLOWED_HOSTS_SCIM=private,loopback,169.254.0.0/16"


# What a failed `go test -v` run may say in a public log: the status lines, the
# names of failed subtests, the tests that started and never reported a result,
# and which kind of abort the output names. Never a line of the output itself
# beyond those: test tooling can print state when it fails.
ABORTS = (("panic:", "a panic"), ("test timed out after", "the go test timeout"),
          ("WARNING: DATA RACE", "a data race"), ("signal: killed", "a killed process"),
          ("cannot run Terraform provider tests", "a Terraform the test framework could not find or install"))
# Lines safe to repeat whole: the Go runtime's own fatal errors (fixed text),
# how the test binary ended, and the source locations of a stack trace (a
# file and a line, never the arguments).
VERBATIM = re.compile(r"fatal error: [a-z][a-z ,'!-]*|exit status \d+|signal: [a-z ()]+")
FRAME = re.compile(r"\t(\S+\.go:\d+)(?: \+0x[0-9a-f]+)?")
MAX_FRAMES = 12
# A result line that other output ran into (no newline before it), and where
# a test reported its failure: the test file and line, and the step number
# the acceptance framework names, never the message.
RESULT = re.compile(r"--- (PASS|FAIL|SKIP): (\S+)")
REPORTED = re.compile(r"\s+(\w+_test\.go:\d+): (Step \d+/\d+ error)?")
MAX_REPORTS = 20


def status_lines(text):
    lines, started, finished = [], [], set()
    for line in text.splitlines():
        stripped = line.lstrip()
        if line.startswith(("ok\t", "FAIL\t", "--- PASS:", "--- FAIL:", "PASS", "FAIL")):
            lines.append(line)
        elif stripped.startswith("--- FAIL:"):
            lines.append(line)
        if stripped.startswith("=== RUN"):
            started.append(stripped.split()[2])
        elif stripped.startswith(("--- PASS:", "--- FAIL:", "--- SKIP:")):
            finished.add(stripped.split()[2])
        else:
            for result, name in RESULT.findall(line):
                finished.add(name)
                if result == "FAIL":
                    lines.append("Fixture: --- FAIL: " + name + " (after other output on its line)")
    lines += ["Fixture: no result from " + name for name in dict.fromkeys(started) if name not in finished]
    lines += ["Fixture: the output names " + label for marker, label in ABORTS if marker in text]
    all_lines = text.splitlines()
    lines += ["Fixture: " + line for line in dict.fromkeys(all_lines) if VERBATIM.fullmatch(line)]
    reports = [" ".join(filter(None, m.groups())) for m in map(REPORTED.match, all_lines) if m]
    if any(line.startswith("FAIL") for line in all_lines):
        lines += ["Fixture: reported at " + report for report in list(dict.fromkeys(reports))[:MAX_REPORTS]]
    frames = [m.group(1) for m in map(FRAME.fullmatch, all_lines) if m]
    lines += ["Fixture: stack at " + frame for frame in frames[:MAX_FRAMES]]
    return lines


def docker_run_command(name, envfile, version, platform):
    return ["docker", "run", "-d", "--name", name, "--label", "pocketid-provider-fixture=true",
            "--env-file", str(envfile), "-p", "127.0.0.1::1411", *host_reach(platform)[0],
            "ghcr.io/pocket-id/pocket-id:v" + version]


# The tested servers. Pocket ID 3 moved the admin API under /api/admin, so
# the provider no longer works with 2.x.
VERSIONS = ("3.0.0",)

# The official image runs as this user from Pocket ID 3 on, and its data
# folder must stay writable by it.
IMAGE_UID = 65532

# Pocket ID 3 API keys carry scopes; the fixture's admin key has every one.
ADMIN_API_KEY_SCOPES = json.dumps(["account:api-keys", "account:apps", "account:audit-logs", "account:passkeys", "account:read",
                                   "account:write", "admin-access:write", "apis:read", "apis:write", "audit-logs:read",
                                   "claim-mapping-policies:read", "claim-mapping-policies:write", "clients:read", "clients:write",
                                   "config:read", "config:write", "groups:read", "groups:write", "users:invite",
                                   "users:login-codes", "users:read", "users:write"], separators=(",", ":"))


def insert_api_key(db, uid, token):
    """Insert the fixture admin's API key, with every scope where the schema
    stores scopes."""
    columns = {r[1] for r in db.execute("PRAGMA table_info(api_keys)")}
    values = [str(uuid.uuid4()), hashlib.sha256(token.encode()).hexdigest(), uid, "provider-fixture"]
    extra_columns, extra_values = "", ""
    if "scopes" in columns:
        extra_columns, extra_values = ",scopes", ",CAST(? AS BLOB)"
        values.append(ADMIN_API_KEY_SCOPES)
    db.execute("INSERT INTO api_keys (id,key,user_id,name,created_at,expires_at" + extra_columns +
               ") VALUES (?,?,?,?,datetime('now'),datetime('now','+1 day')" + extra_values + ")", values)


def data_archive(data, owner=IMAGE_UID):
    """A tar of the data folder's contents, owned by the image's user, for
    `docker cp -a -`: a plain docker cp would leave the files to root, which
    the image's user cannot open."""
    buffer = io.BytesIO()
    with tarfile.open(fileobj=buffer, mode="w") as archive:
        for path in sorted(Path(data).rglob("*")):
            info = archive.gettarinfo(str(path), arcname=str(path.relative_to(data)))
            info.uid = info.gid = owner
            info.uname = info.gname = ""
            if info.isfile():
                with open(path, "rb") as f:
                    archive.addfile(info, f)
            else:
                archive.addfile(info)
    return buffer.getvalue()


def run(version, command):
    if version not in VERSIONS:
        raise ValueError("version must be in the tested matrix")
    os.umask(0o077)
    failure_log = os.environ.get("POCKETID_FIXTURE_FAILURE_LOG")
    if failure_log:
        check_failure_log_path(failure_log)
    with tempfile.TemporaryDirectory(prefix="pocketid-fixture-") as tmp:
        root = Path(tmp)
        data = root / "data"
        data.mkdir()
        token = secrets.token_urlsafe(32)
        name = "provider-fixture-" + uuid.uuid4().hex[:12]
        envfile = root / "container.env"
        envfile.write_text("APP_URL=http://localhost:1411\nENCRYPTION_KEY=" + secrets.token_hex(32) +
                           "\nTRUST_PROXY=false\nVERSION_CHECK_DISABLED=true\nANALYTICS_DISABLED=true\n" + SCIM_ALLOWED_HOSTS + "\n")
        created = False
        try:
            subprocess.run(docker_run_command(name, envfile, version, sys.platform), check=True, capture_output=True)
            created = True
            port = subprocess.check_output(["docker", "port", name, "1411/tcp"], text=True).strip().split(":")[-1]
            base = "http://127.0.0.1:" + port
            print("Fixture listener " + base, flush=True)
            dbpath = data / "pocket-id.db"
            for _ in range(120):
                try:
                    with urllib.request.urlopen(base+"/healthz", timeout=1) as response:
                        if 200 <= response.status < 300:
                            break
                except Exception as exc:
                    last_health_error = type(exc).__name__ + ":" + str(getattr(exc, "code", ""))
                time.sleep(0.5)
            else:
                raise RuntimeError("fixture health check did not become ready: " + last_health_error)
            # Stop before SQLite access: never access a live WAL across the VM
            # shared-filesystem boundary. Seeding is fixture-only bootstrap.
            subprocess.run(["docker", "stop", name], check=True, capture_output=True)
            subprocess.run(["docker", "cp", name+":/app/data/.", str(data)], check=True, capture_output=True)
            with sqlite3.connect(dbpath) as db:
                # Inspect schema before seeding; never adapt against arbitrary data.
                cols = {r[1] for r in db.execute("PRAGMA table_info(users)")}
                if not {"id", "username", "is_admin", "email"} <= cols:
                    raise RuntimeError("unsupported fixture schema")
                if db.execute("SELECT count(*) FROM users").fetchone()[0] != 0:
                    raise RuntimeError("unexpected existing users in fresh fixture")
                uid = str(uuid.uuid4())
                db.execute("INSERT INTO users (id,email,username,first_name,last_name,display_name,is_admin,disabled,created_at) VALUES (?,?,?,?,?,?,1,0,datetime('now'))",
                           (uid,"fixture@example.invalid","fixture-admin","Fixture","Admin","Fixture Admin"))
                insert_api_key(db, uid, token)
            subprocess.run(["docker", "cp", "-a", "-", name+":/app/data"], input=data_archive(data), check=True, capture_output=True)
            subprocess.run(["docker", "start", name], check=True, capture_output=True)
            port = subprocess.check_output(["docker", "port", name, "1411/tcp"], text=True).strip().split(":")[-1]
            base = "http://127.0.0.1:" + port
            for _ in range(60):
                try:
                    with urllib.request.urlopen(base+"/healthz", timeout=1):
                        break
                except Exception:
                    time.sleep(0.5)
            req = urllib.request.Request(base+"/api/version/current", headers={"X-API-KEY":token})
            with urllib.request.urlopen(req,timeout=10) as response:
                if json.load(response).get("currentVersion", "").lstrip("v") != version:
                    raise RuntimeError("running version mismatch")
            env = dict(os.environ)
            for key in list(env):
                if key.startswith(("TF_LOG", "POCKETID_")):
                    del env[key]
            env.update(POCKETID_BASE_URL=base, POCKETID_API_TOKEN=token, TF_ACC="1", POCKETID_TEST_VERSION=version,
                       POCKETID_TEST_HOST_BIND=host_reach(sys.platform)[1])
            print("Fixture " + version + " ready (official image, isolated database, loopback)", flush=True)
            result = subprocess.run(command, env=env, capture_output=True)
            output = result.stdout + result.stderr
            # Test tooling can print state on failure. Redact credentials in memory,
            # and emit only test names/status, never raw command output.
            for line in status_lines(output.decode(errors="replace")):
                print(line)
            if result.returncode:
                (root / "failure.log").write_bytes(output)
                # Optional private log destination for local diagnosis, outside git.
                if failure_log:
                    try:
                        write_failure_log(failure_log, output)
                    except OSError:
                        raise RuntimeError("fixture command failed; the failure log could not be created (it must not exist yet)")
                raise RuntimeError("fixture command failed; raw output suppressed")
            print("Fixture " + version + " command PASS", flush=True)
        finally:
            if created:
                subprocess.run(["docker", "rm", "-fv", name], check=True, capture_output=True)
                print("Fixture container removed", flush=True)

if __name__ == "__main__":
    try:
        if len(sys.argv) < 4 or sys.argv[2] != "--":
            raise ValueError(__doc__)
        run(sys.argv[1], sys.argv[3:])
    except Exception as exc:
        print(type(exc).__name__ + ": " + (str(exc) if isinstance(exc, (RuntimeError, ValueError, sqlite3.Error)) else "fixture failed (details withheld)"), file=sys.stderr)
        sys.exit(1)
