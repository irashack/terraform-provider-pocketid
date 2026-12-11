# Testing and release validation

How every check runs, what each native script proves, and the evidence recorded
for each release. The "Release … evidence" sections are the record of each
release; the support matrix and tool versions in each belong to that release, not
to the current one. The current range is Pocket ID **2.14.0 through
2.19.3**.

## Reproducible checks

```sh
make check                  # format, vet, race unit tests, fixture-script tests, build, lint
make docs-check             # generated documentation matches the checkout
make actionlint             # GitHub Actions syntax and expressions
make vuln                   # reachable Go vulnerabilities
go vet -tags=acc ./...      # the acceptance tests compile
make test-acc               # every acceptance test family (TestAcc*) on POCKETID_VERSION (default 2.19.3)
make test-acc-matrix        # test-acc on 2.14.0, 2.15.0, 2.16.0, 2.17.0, 2.18.0 and 2.19.3
make test-acc-provider      # full provider and data-source suites on POCKETID_VERSION, one fixture
make test-acc-supported     # the full suites on every supported version, 2.14.0 to 2.19.3
```

`make test-acc-supported` runs `make test-acc-provider` once per supported version
and is the acceptance gate before a release. CI is lighter to keep its run time
down: the full suites on 2.18.0 and 2.19.3, and `make test-acc` on 2.14.0 to
2.17.0. The release workflow runs `make check`, `make vuln` and
`make test-acc-matrix` on the tagged source.

`.forgejo/workflows/acceptance.yml` runs the same targets on a Forgejo Actions
runner with a Docker daemon: what CI runs on a pull request, and
`make test-acc-supported` (one job per version) on a push to `main-maintenance` or
a manual run with `full_suites`.

The acceptance packages share one fixture and run one after another (`-p 1`), so a
client created by one package cannot crowd another's list reads. Version-specific
behavior is selected inside the tests from `POCKETID_TEST_VERSION`.

## The disposable server fixture

`scripts/disposable-pocketid.py VERSION -- COMMAND` is the only way tests get a
Pocket ID server. VERSION must be one of 2.14.0, 2.15.0, 2.16.0, 2.17.0, 2.18.0 or 2.19.3. The
fixture pulls the official versioned image, creates an isolated container and
database on a free loopback port, waits for health (HTTP 204 is success), stops the
server, and seeds one synthetic administrator and a hash of a random API token,
following upstream's fixture strategy. It restarts before running COMMAND and
removes its container and anonymous volumes afterward. COMMAND sees
`POCKETID_BASE_URL`, `POCKETID_API_TOKEN`, `POCKETID_TEST_VERSION` and
`POCKETID_TEST_HOST_BIND`, the address a test must bind for a server it runs on the
host to be reached from the container as `host.docker.internal` (the SCIM sync test
serves one). On macOS that name is the runtime's own and loopback is enough; on Linux
the fixture adds the name with `--add-host host.docker.internal:host-gateway` and the
address is `0.0.0.0`. No production URL, database, or user input is accepted.
Credentials pass only through process memory/environment. Failure output is
suppressed because the acceptance harness may include state in errors; the fixture
prints only the status lines, the tests that never reported a result, and whether
the output names a panic, a timeout, a data race, a killed process or a Terraform the test framework could not
find, with the Go
runtime's fatal error, the exit status and the stack's source locations. For local
diagnosis only, `POCKETID_FIXTURE_FAILURE_LOG` can name a new private file outside
source; never publish that file. Logs/state are not release assets.
`make test-scripts` (part of `make check`) runs the fixture scripts' own unit tests
without a container; `.forgejo/workflows/scripts.yml` runs them on the private
remote's pull requests that touch `scripts/`.

`scripts/local-pocketid.py VERSION -- COMMAND` is the same fixture without a
container, for local diagnosis: Pocket ID's release binary for the platform
(checked against that release's `checksums.txt`, kept under the user cache
directory) on a free loopback port with a fresh, seeded database, and the same
environment for the command. It passes the command's output through whole, which
is its purpose and the reason it never runs in CI: read a failure there that the
container fixture only summarized, and do not publish what it prints.
`TestAccResourceScimSync` needs `host.docker.internal` and is skipped there
(`-skip TestAccResourceScimSync`).

## The Terraform the acceptance tests run

The acceptance framework looks for `terraform` on `PATH`, or takes the binary
`TF_ACC_TERRAFORM_PATH` names. With neither it downloads the latest release
again for every test and ends the whole run, with no failed test, when one
download fails. Both CI workflows therefore install one pinned Terraform
(1.17.1) before the suites; have one on `PATH` for a local run.

## Native Terraform and OpenTofu scripts

These run a real `terraform` or `tofu` binary against a fixture, with the provider
installed from a filesystem mirror, and only touch temporary directories and the
fixture. Run each as
`python3 scripts/disposable-pocketid.py VERSION -- python3 tests/native/SCRIPT ARGS`.
TOOL is `terraform` or `tofu`. OpenTofu runs of `lifecycle.py` and
`application_config.py` enforce AES-GCM encryption of state, backups and saved plans
with a random passphrase.

| Script and arguments | What it proves |
|---|---|
| `lifecycle.py TOOL MIRROR [PROVIDER_VERSION]` (the version in the mirror; defaults to 3.0.0) | The provider in the mirror installs; a confidential client is created, refreshed, updated, imported (no secret invented), planned empty and destroyed. On 2.14.0 and later the client has exactly one secret, client-credentials authentication works with it and fails with a wrong one. Under OpenTofu, state, backups and a saved plan are encrypted. |
| `upgrade.py TOOL RELEASED_ARCHIVE NEW_BINARY` | State written by a published release upgrades with an empty plan. The released provider creates a confidential client with two federated identities; an administrator enables replay protection on one outside Terraform. The new build keeps the client ID and secret and each identity's replay protection through an update applied with `-refresh=false`. On 2.17.0 a back-channel logout URL set outside Terraform survives such an update, shows on the next refreshed plan, and plans empty once configured. |
| `client_upgrade.py TOOL RELEASED_ARCHIVE NEW_BINARY` | `pocketid_client` state from a published release survives the client changes: homelab-shaped clients (fixed `client_id`, `launch_url`, `prevent_destroy`, a sorted `allowed_user_groups` list), a public restricted client and one with a generated ID plan empty (list to set, `client_id`, new computed attributes, `generate_secret`, `client_secret_id`). `generate_secret = false` applied without a refresh revokes exactly the stored secret and keeps the restriction; `true` generates a new one; removing the groups leaves the client restricted; a client restricted outside Terraform is not opened by an unrefreshed update; a different `client_id` plans a replacement that `prevent_destroy` refuses. |
| `upgrade_users_groups.py TOOL OLD_BINARY NEW_BINARY` | User and group state from a previous build upgrades with an empty plan. The old build creates groups (with and without custom claims), a user with names, groups and claims, a group membership for a user Terraform does not manage, and a one-time access token. The new build plans no change, applies an unrelated update and plans empty again. |
| `application_config.py TOOL MIRROR TARGET_VERSION [OLD_VERSION]` | The application-configuration flow, below. |

`MIRROR` is a filesystem mirror holding the provider under
`registry.terraform.io/irashack/pocketid`, either unpacked
(`.../VERSION/PLATFORM/terraform-provider-pocketid_vVERSION`) or as the published
archive. `RELEASED_ARCHIVE` is the verified archive of a published release and must
keep its published file name (`terraform-provider-pocketid_X.Y.Z_OS_ARCH.zip`);
`NEW_BINARY` is the build under test, for example `bin/terraform-provider-pocketid`
from `make build`. `upgrade_users_groups.py` takes binaries, not an archive: pass
the binary unpacked from that archive (or built from the release tag's source) as
`OLD_BINARY`. It serves both under development version numbers (98.0.0 and 99.0.0)
from a temporary mirror.

```sh
make build
python3 scripts/disposable-pocketid.py 2.17.0 -- python3 tests/native/upgrade.py tofu \
  "$PWD/dist/terraform-provider-pocketid_2.4.104_darwin_arm64.zip" "$PWD/bin/terraform-provider-pocketid"
python3 scripts/disposable-pocketid.py 2.17.0 -- python3 tests/native/client_upgrade.py tofu \
  "$PWD/dist/terraform-provider-pocketid_2.4.104_darwin_arm64.zip" "$PWD/bin/terraform-provider-pocketid"
old=$(mktemp -d)
unzip -q "$PWD/dist/terraform-provider-pocketid_2.4.104_darwin_arm64.zip" -d "$old"
python3 scripts/disposable-pocketid.py 2.17.0 -- python3 tests/native/upgrade_users_groups.py tofu \
  "$old/terraform-provider-pocketid_v2.4.104" "$PWD/bin/terraform-provider-pocketid"
```

### Which native proofs a release runs

Each script runs with `terraform` **and** `tofu` (1.11 or later, which
`application_config.py`'s write-only step needs). The upgrade proofs start from
the **last release's published archive**, verified against that release's
SHA256SUMS; never from a build of its source alone. Keep that archive under its
published file name in `dist/` (as in the commands above), and unpack its binary
into a temporary directory for `upgrade_users_groups.py`, which takes binaries.
The new build is `bin/terraform-provider-pocketid` from `make build`, or, for
`lifecycle.py` and `application_config.py`, a binary stamped with the release
version (`-ldflags '-X main.version=3.0.0'`) in a mirror. For 3.0.0:

| Script | Pocket ID | Old provider |
|---|---|---|
| `lifecycle.py` | 2.17.0 and 2.14.0 | none (3.0.0 in the mirror) |
| `upgrade.py` | 2.17.0 | 2.4.104 archive |
| `client_upgrade.py` | 2.17.0 | 2.4.104 archive |
| `upgrade_users_groups.py` | 2.17.0 | binary unpacked from the 2.4.104 archive |
| `application_config.py` | 2.17.0 | 2.4.104 archive in the mirror, `OLD_VERSION` 2.4.104 |

Add a supported version to a row when the release changes behavior that depends
on it, and record in the release's evidence section what ran and what did not.

### Upgrading across Pocket ID 3

Provider 3.x cannot reach a Pocket ID 3 server and 4.x cannot reach a 2.x one,
so the release proofs' in-place upgrade scripts start from 4.0.0 on (the
workflow skips them for an older `old_version`). The 3.2.x to 4.0.0 upgrade
goes with the server's own upgrade, and `tests/native/pocketid3_upgrade.py`
proves it by hand: 3.2.4, from its verified release archive in a filesystem
mirror, applies groups, a user, a client with a secret, a SCIM service
provider and the application configuration (with a write-only SMTP password)
on Pocket ID 2.19.3; the same data directory then starts on 3.0.0, which runs
Pocket ID's upgrade tool, and the new build must plan the 3.2.4 state empty,
apply nothing and read the user's groups through `pocketid_users`.

### The application-configuration script

`application_config.py` seeds non-default settings and passwords through Pocket ID's
own API, then proves, in order:

- The old payload (without the WebAuthn and CIMD settings) is rejected by the real
  validator with no change.
- An empty `pocketid_application_config` imports and plans empty, and an import
  tracks no password in state.
- An SMTP configuration (with `allow_own_account_edit` and the login notification
  setting: `email_login_notification_enabled` before Pocket ID 2.19.0,
  `email_login_notification_mode` from it) changes only those settings. Every other
  returned setting is unchanged, the resource and the data source show the same
  values, and the data source has no password attributes. Refresh and an empty plan
  follow.
- With an `OLD_VERSION` before 3.2.0 on Pocket ID 2.19.0 or later, which such a
  provider can import but not apply to (3.2.0 and later know the modes and take
  the same path there as on an older server): the imported state (with the boolean e-mail attributes
  3.1.x held, written into a Terraform state file; an OpenTofu state is encrypted
  and keeps what the import wrote) is taken over by the target version, and a
  configuration that uses `email_login_notification_mode` and `email_verification`
  at the server's values refreshes to null booleans and plans empty.
- The write-only flow, below.
- Removing every attribute, then removing the resource from state and importing it
  again, plans empty, and destroying the resource leaves the live configuration
  untouched.

The write-only flow: the password moves to `smtp_password_wo` with
`smtp_password_wo_version`. The server gets the new value, the plain password leaves
state, and state holds neither value (the script searches the Terraform state file,
and the OpenTofu saved plan, for both). An unrelated update applied with
`-refresh=false` keeps the password on the server without blanking it. The target
build must support write-only attributes, and the tool must be Terraform or OpenTofu
1.11 or later; a build without them fails at this step.

On Pocket ID 3, which never returns a password (a read shows a set one as
`XXXXXXXXXX`), the script compares the server with that redacted view. It
cannot show that the server got the write-only value, only that state and plan
never hold it. Its SMTP configuration there sets `smtp_enabled` instead of the
removed `email_login_notification_mode`.

The two paths differ in who writes the first state:

- Without `OLD_VERSION`, `TARGET_VERSION` itself imports the configuration and
  applies SMTP with the plain `smtp_password`.
- With `OLD_VERSION` (the last release), that older provider applies SMTP with the
  plain `smtp_password`, exactly as a configuration written for it would, and
  stores every password it read, the LDAP one included. The target build then takes
  over after `init -upgrade` and **must plan nothing** for the unchanged
  configuration. `show` cannot decode the data source's stored result (it still has
  the removed password attributes) until `apply -refresh-only` rewrites it. The rest
  is the same.

```sh
mirror=/tmp/pocketid-test-mirror
dir="$mirror/registry.terraform.io/irashack/pocketid"
mkdir -p "$dir/3.0.0/darwin_arm64"
go build -ldflags '-X main.version=3.0.0' -o "$dir/3.0.0/darwin_arm64/terraform-provider-pocketid_v3.0.0" .
cp terraform-provider-pocketid_2.4.104_darwin_arm64.zip "$dir/"   # the verified published archive
for version in 2.14.0 2.15.0 2.16.0 2.17.0; do
  for tool in terraform tofu; do
    python3 scripts/disposable-pocketid.py "$version" -- python3 tests/native/application_config.py "$tool" "$mirror" 3.0.0 2.4.104
  done
done
```

Never install a test build over an existing provider, and substitute your platform
directory. Release packaging uses GoReleaser as documented in RELEASE_CHECKLIST.md.

### Address migration from upstream

`PROVIDER_MIGRATION_TEST=1` (address migration from upstream 2.3.0) was last run on
Pocket ID 2.13.0 for release 2.3.1. It cannot run on a supported server: upstream
2.3.0 cannot create a confidential client on 2.14 or later, and 2.13.0 has left the
fixture allowlist. The case is retained in `lifecycle.py` as a record; it was written
against release 2.3.1, so pass `2.3.1` as `PROVIDER_VERSION` to reproduce it.
The migration case additionally needs the genuine upstream 2.3.0 artifact under
`registry.opentofu.org/trozz/pocketid` in the isolated mirror. It must not be a
renamed binary of this provider. The test uses supported state replacement, checks
encrypted state/backups and saved-plan encryption, preserves the ID and secret, and
requires an empty subsequent plan. No development overrides are used.

## Release 4.0.0 evidence — 2026-12-11

A hand release (CHANGELOG.md, "4.0.0"): Pocket ID 3 support, breaking for
Pocket ID 2.x, which stays on 3.2.4. The tag is on `4be7b70`. Everything below
ran on that commit.

Checks: the pull request's CI passed, and golangci-lint v2.14.0 found no
issues. `govulncheck` v1.7.0 with go1.27.5 found no vulnerabilities right
before tagging. `go vet -tags=acc ./...` and `go mod tidy -diff` passed.
`git archive` of the tagged commit lists 33 pages.

Acceptance, on the Forgejo Actions runner (Docker fixture): the push run's
full suites on Pocket ID 3.0.0 passed (#124). Locally against Pocket ID's
3.0.0 release binary on loopback (`scripts/local-pocketid.py`, OpenTofu), 293
tests passed. `TestAccResourceClientLogo_preset` needs the internet and passed
in CI; `TestAccResourceScimSync` was skipped. GitHub CI passed on the same
commit (run 48695190368).

Native (`.forgejo/workflows/release-proofs.yml`, run #127, `OLD_VERSION`
3.2.4), with Terraform and OpenTofu and a 4.0.0-stamped build in a mirror:
`lifecycle.py` passed. `upgrade.py` and `application_config.py` were skipped
by design, since 3.2.4 cannot reach Pocket ID 3. In their place, by hand:
`tests/native/pocketid3_upgrade.py` converged 3.2.4 on Pocket ID 2.19.3,
upgraded the same data directory to 3.0.0, and the 4.0.0 build then planned
the 3.2.4 state empty and still read groups through `pocketid_users`.

Release run 48702217199 passed every step, including `make check`,
`make vuln` and `make test-acc-matrix`. The published
`terraform-provider-pocketid_4.0.0_SHA256SUMS` has digest
`5acb0f68a75a7934380b1886c6caad6e4f31bce333fb7cb6301a3bad3699ba41`. Its
signature was verified against `release-signing-key.asc`. The release was
published on 2026-12-11 at 04:00 UTC, and the Terraform Registry listed 4.0.0
within minutes.

After the release, a homelab upgrade showed that Pocket ID 3 can set a locale
on a user that had none; 4.0.0 planned to clear it. 4.0.1 fixes that.

## Release 3.2.4 evidence — 2026-12-09

A hand release (CHANGELOG.md, "3.2.4"): the go1.27.5 toolchain, whose standard
library fixes security issues in `encoding/json`, `mime` and `net/http`, newer
`golang.org/x/*`, grpc and protobuf modules, and Pocket ID 2.19.3 in place of
2.19.2 in the tested range. No provider code, resource, attribute or default
changed. It also resets the automatic release's allow-list baseline, since
`scripts/auto-release.py` changed after 3.2.3. The tag is on `d64a09d`.
Everything below ran on that commit.

Checks: the pull request's CI and lint passed; `govulncheck` (`make vuln`'s
pinned v1.7.0) found no vulnerabilities right before tagging, on the Forgejo
runner with go1.27.5. `git archive` of the tagged commit lists 33 pages.
`git ls-remote --tags` of Trozz/terraform-provider-pocketid lists no v3.2.4.

Acceptance, on the Forgejo Actions runner (Docker fixture, Terraform 1.17.1):
the push run's full suites on 2.14.0, 2.15.0, 2.16.0, 2.17.0, 2.18.0 and
2.19.3 passed (#108). GitHub CI passed on the same commit (run 48359842924).

Native (`.forgejo/workflows/release-proofs.yml`, run #111), with Terraform and
OpenTofu, a 3.2.4-stamped build in a mirror: `lifecycle.py`, `upgrade.py` and
`application_config.py` (from the published 3.2.3 archive, `OLD_VERSION`
3.2.3, taken over with an empty plan) passed. Not run: native scripts on
2.14.0 through 2.17.0.

Release run 48369648641 passed every step, `make check`, `make vuln` and
`make test-acc-matrix` on 2.14.0 through 2.19.3 included. The published
`terraform-provider-pocketid_3.2.4_SHA256SUMS` has digest
`c79f35b755f6098551cd9be16d5d63b6c507298d00075823cac03f03522436a3`;
`scripts/release-verify.sh 3.2.4` verified its signature against
`release-signing-key.asc` with gpg and all ten archives and the manifest
against it, once published. `lifecycle.py` passed with OpenTofu 1.13.11 on
2.19.3 using the downloaded linux_amd64 archive from a filesystem mirror,
against Pocket ID's 2.19.3 release binary on loopback
(`scripts/local-pocketid.py`). The release was published on 2026-12-09; the
Terraform Registry listed 3.2.4 within minutes.

## Release 3.2.3 evidence — 2026-11-19

The go1.27.4 toolchain in place of go1.27.3 (CHANGELOG.md, "3.2.3"), which fixes
GO-2026-6859 in `net/http`; no provider code, resource, attribute or default
changed. The tag is on `c8549df`. Everything below ran on that commit.

Checks, on x86_64 Linux with go1.27.4 and GoReleaser 2.20.0: `make check`,
`make docs-check`, `make actionlint`, `make vuln` (no vulnerabilities; run again
right before tagging), `go vet -tags=acc ./...`, `go mod tidy -diff` and
`make release-check` passed. `git archive` of the tagged commit lists 33 pages.
`git ls-remote --tags` of Trozz/terraform-provider-pocketid lists no v3.2.3.

Acceptance, on the Forgejo Actions runner (Docker fixture, Terraform 1.17.1):
the pull request run (#65) and the push run's full suites on 2.14.0, 2.15.0,
2.16.0, 2.17.0, 2.18.0 and 2.19.2 (#66) passed. GitHub CI passed on the same
commit (run 44439387118).

Native (`.forgejo/workflows/release-proofs.yml`, run #67), with Terraform 1.17.1
and OpenTofu 1.13.9, on 2.18.0 and 2.19.2, a 3.2.3-stamped build in a mirror:
`lifecycle.py`, `upgrade.py` and `application_config.py` (from the published
3.2.2 archive, `OLD_VERSION` 3.2.2, taken over with an empty plan) passed.
`client_upgrade.py` and `upgrade_users_groups.py` assert a 2.4.104 starting
point and were not run. Not run: native scripts on 2.14.0 through 2.17.0.

Release run 44439993181 passed every step, `make test-acc-matrix` on 2.14.0
through 2.19.2 included. The published `terraform-provider-pocketid_3.2.3_SHA256SUMS`
has digest `e7e9b882d26511e9e77d4c455234d9f4b2dbadac906333124d127a7388703cbc`;
`scripts/release-verify.sh 3.2.3` verified its signature against
`release-signing-key.asc` with gpg and all ten archives and the manifest against
it, on the draft and again once published. govulncheck finds no vulnerability
in the published linux_amd64 binary (go1.27.4). `lifecycle.py` passed with
Terraform 1.17.1 and OpenTofu 1.11.14 (the version on that host, not the
workflow's 1.13.9) on 2.19.2 using the downloaded linux_amd64 archive from a
filesystem mirror, against Pocket ID's 2.19.2 release binary on loopback
(`scripts/local-pocketid.py`). The release was published on 2026-11-19; the
Terraform Registry ingested 3.2.3 with all 33 pages within minutes.

## Release 3.2.2 evidence — 2026-11-11

Pocket ID 2.19.2 in place of 2.19.1 in the matrix and newer Go modules
(CHANGELOG.md, "3.2.2"); no resource, attribute or default changed. The tag is on
`9d3e6a6`. Everything below ran on that commit unless it says otherwise.

Checks, on `3c70db5` (the commit before; `9d3e6a6` changes only
`tests/native/application_config.py` and this file), on x86_64 Linux with the
go.mod toolchain and GoReleaser 2.20.0: `make check`, `make docs-check`,
`make actionlint`, `make vuln` (no vulnerabilities), `go vet -tags=acc ./...`,
`go mod tidy -diff` and `make release-check` passed. `git archive` of the tagged
commit lists 33 pages. `git ls-remote --tags` of
Trozz/terraform-provider-pocketid lists no v3.2 tag.

Acceptance, on the Forgejo Actions runner (Docker fixture, `-p 1`, Terraform
1.17.1): the full `./internal/provider ./internal/datasources -tags=acc` suites
passed on 2.14.0, 2.15.0, 2.16.0, 2.17.0 and 2.18.0 (292 top-level tests each)
and on 2.19.2 (293), with no failure (run #57). GitHub CI passed on the same
commit (run 42949342222).

Native (`.forgejo/workflows/release-proofs.yml`, run #56), with Terraform 1.17.1
and OpenTofu 1.13.9, on 2.18.0 and 2.19.2, a 3.2.2-stamped build in a mirror:
`lifecycle.py` passed in all four runs. The old provider was the published 3.2.1
archive (SHA256SUMS verified; the runner has no gpg, so its signature was not
checked there): `upgrade.py` passed in all four runs, and `application_config.py`
with `OLD_VERSION` 3.2.1 passed in all four, the new build taking over 3.2.1's
state with an empty plan. The workflow's first run (#54, on `3c70db5`) failed
`application_config.py` from 3.2.1 on 2.19.2: the script gave any older provider
on a 2.19 server the state 3.1.x would have written, and 3.2.1 knows the modes.
`9d3e6a6` corrects the script; the provider did not change. `client_upgrade.py`
and `upgrade_users_groups.py` assert a 2.4.104 starting point and were not run.
Not run: native scripts on 2.14.0 through 2.17.0.

Release run 42949888556 passed every step, `make test-acc-matrix` on 2.14.0
through 2.19.2 included. That run had no pinned Terraform (the test framework
downloaded one per test); `release.yml` installs 1.17.1 from the next release
on. The published `terraform-provider-pocketid_3.2.2_SHA256SUMS` has digest
`e203564bdef3d268d52f04e5091b2eda96e5fb8978780d486ef8a43c2addd77e`; its `.sig`
verified against `release-signing-key.asc` alone (an OpenPGP library check: the
host has no gpg; a changed manifest was refused), and all ten downloaded
archives and the manifest match it. `lifecycle.py` passed with Terraform 1.17.1
and OpenTofu 1.13.9 on 2.19.2 using the downloaded linux_amd64 archive from a
filesystem mirror, against Pocket ID's 2.19.2 release binary on loopback (no
container runtime on that host). The release was published on 2026-11-11. The
Terraform Registry ingested 3.2.2 with all 33 pages, and the OpenTofu Registry
lists it. The runner has gpg since that day: release-proofs run #60 verified the
published 3.2.2 SHA256SUMS signature and passed all proofs starting from that
archive.

After the release, on 2026-11-11, the vulnerability database gained GO-2026-6859
(an HTTP/1 server crash in `net/http`, fixed in go1.27.4, published that day).
The release run's `make vuln` (03:01 UTC) reported no vulnerabilities; the same
check on the same tree an hour later reports this one, by the `net/http`
symbols the HTTP client uses. The provider and its plugin stack run no HTTP/1
server and do not call `http.MaxBytesReader`, so 3.2.2 is not exposed. `go.mod`
names go1.27.4 since, for the next release.

## Release 3.2.1 evidence — 2026-10-26

3.2.1 is the v3.2.0 tree with the toolchain raised to go1.27.3 (the v3.2.0 release
run's `make vuln` reported a reachable `crypto/x509` vulnerability in go1.27.2).
The evidence below was gathered on the v3.2.0 tree; the 3.2.1 rerun is noted at
the end of this section.

Pocket ID 2.19 support (CHANGELOG.md, "3.2.1"). Prepared on an aarch64 Linux
host with the official go1.27.3 linux-arm64 toolchain, golangci-lint 2.14.0,
govulncheck 1.7.0, tfplugindocs 0.25.0, Terraform 1.16.4, OpenTofu 1.13.1 and
rootless Podman for the fixture; `make` was not installed, so each target's
command ran directly. The fixture adds `OUTBOUND_ALLOWED_HOSTS_SCIM` for
169.254.0.0/16, because 2.19.0 limits SCIM requests to private and loopback
addresses and rootless Podman maps `host.docker.internal` to a link-local one.

Ran and passed: `gofmt`, `go vet` and `go vet -tags=acc ./...`, golangci-lint
(0 issues), build, `go mod tidy -diff`, actionlint, govulncheck (no
vulnerabilities), the script tests (9 passed) and `go test -race` in all six
packages. `tfplugindocs generate` leaves `docs/` equal to the checkout (the
`make docs-check` condition) and `git archive HEAD | tar -t` lists 33 pages.
`tfplugindocs validate` reports "missing documentation file for datasource:
pocketid_version" in this environment, also on the 3.1.4 tree
(a690969), whose `docs/data-sources/version.md` exists; it is not new here and
was not investigated. `git ls-remote --tags` of Trozz/terraform-provider-pocketid
lists no v3.* tag, so v3.2.1 is free.

Acceptance (fixture on Podman, `-p 1`): the application-configuration tests
(`TestAccResourceApplicationConfig*`, `TestAccAPI_applicationConfigRules`)
passed 10 of 10 on 2.19.1, and 9 with 1 skip on 2.18.0
(`emailVerificationRequired` needs 2.19.0). The full `./internal/provider
./internal/datasources -tags=acc` suites passed on 2.19.1 with no failure, and on
2.18.0 with no failure and that one skip. The first 2.19.1 run failed
`TestAccResourceScimSync_runsTheSyncDuringTheApply` on the SCIM policy above,
fixed in the fixture; the test passed on 2.18.0 throughout. Not run: 2.14.0
through 2.17.0, `make test-acc-supported` as a whole, `make release-check`
(GoReleaser) and the release workflow's `make test-acc-matrix`.

Native, with Terraform and OpenTofu, on 2.19.1 and 2.18.0, a 3.2.1-stamped build
in a mirror: `lifecycle.py` passed in all four runs. The old provider was the
published 3.1.4 archive (SHA256SUMS verified): `upgrade.py` passed in all four
runs (empty plan, kept identity and secret, replay protection, back-channel
logout URL), and `application_config.py` with `OLD_VERSION` 3.1.4 passed in all
four (on 2.19.1 the old provider only imports; the old attributes are set to
"false" in state, the new provider takes over with the modes at the server's
values and plans empty). `client_upgrade.py` and `upgrade_users_groups.py` do
not apply to a 3.1.4 starting point and failed on assertions written for
2.4.104: the first requires the old provider to record a renamed `client_id`
(3.x makes it immutable), the second that the old state never converges and the
first plan exits 2 (from 3.1.4 it exited 0, an empty plan). They were not
changed and are not proof for this release; the state-compatibility claim rests
on `upgrade.py` and `application_config.py`. Not run: native scripts on
2.14.0 through 2.17.0 or on a platform other than linux_arm64.

The v3.2.0 tag's release run 40421806779 stopped at `make vuln` (a reachable
`crypto/x509` vulnerability in go1.27.2); v3.2.0 has no release. 3.2.1 raised
the toolchain to go1.27.3, after which govulncheck reported no vulnerabilities and
vet, `go mod tidy -diff` and the unit tests passed locally. Its first release run
(40423548346) was cancelled at the job's 45-minute limit inside
`make test-acc-matrix`, which now covers six server versions; the limit is 90
minutes since `1c8cc03`. Release run 40428810300 (2026-10-27) passed every step,
the acceptance matrix on 2.14.0 through 2.19.1 included. The published
`terraform-provider-pocketid_3.2.1_SHA256SUMS` has digest
`20b824bd6c1ec22d655debcdc79a7b6ee6b277b347a6551fded8c0ae27d48a55`; its `.sig`
verified in a fresh keyring holding only `release-signing-key.asc`, and the
downloaded darwin_arm64, linux_amd64, linux_arm64 and manifest files match it.
`lifecycle.py` passed with OpenTofu 1.13.1 and Terraform 1.16.4 on 2.19.1 using
the downloaded linux_arm64 archive from a filesystem mirror, with the fixture
under rootless Podman. The Terraform Registry ingested 3.2.1 with all 33 pages.
The release was published on 2026-10-27.

## Release 3.1.4 evidence — 2026-10-16

Documentation only; the provider code and dependencies are the 3.1.3 tree (the
diff against v3.1.3 under `internal/`, `main.go`, `go.mod`, `go.sum`, `tests/` and
`scripts/` is empty). `.gitattributes` no longer export-ignores `docs/`:
`git archive HEAD | tar -t` lists all 33 pages, where the v3.1.2 and v3.1.3
archives list none, which is why the Terraform Registry has no pages for them.

Checks: tfplugindocs 0.25.0 `generate` leaves `docs/` unchanged (the
`make docs-check` condition) and `validate` passes. `tofu fmt -check -recursive
examples` passes, and Terraform 1.16.6 and OpenTofu 1.13.1 `validate` pass in
every example directory against a local build of this tree. A GPT-6 Astra
(Codex) review of the diff found examples that contradicted the provider's
behaviour, fixed here: a group-restricted client that would open to every user
when none of its groups exists, a complete example whose web application was
unrestricted despite its README, check blocks described as failing the plan
(now postconditions where the comment promises a failure), and a SPA callback
path that did not match its client. The OpenTofu address claim in
INSTALL.md was checked with OpenTofu 1.13.1: state recorded under
`registry.terraform.io/irashack/pocketid` plans empty with the short source, and
the reverse. The Go gates and acceptance matrix run in the release workflow on
the tag.

Release run 39006166239 (2026-10-17) passed every step. The published
`terraform-provider-pocketid_3.1.4_SHA256SUMS` lists the ten platform archives
and the manifest, and has digest
`71639eb9eb93fa7abee61cb753c3a61865340ccc452e14496a33d3183016eaad`; its `.sig`
verified in a fresh keyring holding only `release-signing-key.asc`, and
`gh attestation verify` accepted the SHA256SUMS file and the darwin_arm64
archive. `lifecycle.py` passed with OpenTofu 1.13.1 and Terraform 1.16.6 on
2.18.0 using the downloaded linux_arm64 archive (verified against SHA256SUMS)
from a filesystem mirror, with the fixture under rootless Podman. The Terraform
Registry ingested 3.1.4 with all 33 pages (17 resources, 15 data sources and the
index) and the current repository description, and `terraform init` installs it
with the short source. The release was published on 2026-10-17.

## Release 3.1.3 evidence — 2026-10-12

Registry-compatible archive names; the provider code and dependencies are the
3.1.2 tree (the diff against v3.1.2 under `internal/`, `main.go`, `go.mod`,
`go.sum`, `tests/` and `scripts/` is empty). `.goreleaser.yml` builds one
linux/arm archive (GOARM 6) named `linux_arm`; the Terraform Registry had
refused 3.1.2 for its `linux_armv6` and `linux_armv7` names.

Checks: GoReleaser 2.18.1 `check` passed, and an unsigned snapshot build
(`--skip=sign`) produced the ten archives `darwin_amd64`, `darwin_arm64`,
`freebsd_386`, `freebsd_amd64`, `linux_386`, `linux_amd64`, `linux_arm`,
`linux_arm64`, `windows_386` and `windows_amd64` with the SHA256SUMS file. The
Go gates were not re-run locally for an unchanged Go tree; the release workflow
runs them on the tag, signs and verifies as for 3.1.2.

Release run 38316662298 (2026-10-12) passed every step. The published
`terraform-provider-pocketid_3.1.3_SHA256SUMS` lists the ten platform archives
and has digest
`5115d90d559ca772ffc718ccede882da6dbf68bfdcc606a2b6bd399120d4d370`; its
`.sig` verified in a fresh keyring holding only `release-signing-key.asc`, and
`gh attestation verify` accepted the SHA256SUMS file and the darwin_arm64
archive. `lifecycle.py` passed with OpenTofu 1.13.1 and Terraform 1.16.4 on
2.18.0 using the downloaded darwin_arm64 archive (verified against SHA256SUMS)
from a filesystem mirror. The release was published on 2026-10-12.

## Release 3.1.2 evidence — 2026-10-12

Signed release archives and documentation; the provider code is the 3.1.1
tree. Under `internal/` only `internal/provider/resource_user_unresolved_acc_test.go`
changes: its two proxy helpers move from `ReverseProxy.Director`, deprecated by
Go 1.26, to `Rewrite` with `SetURL`. `go.mod` moves to Go 1.26 as
the language version and go1.27.2 as the toolchain, and golang.org/x/net to
0.60.0 (with the x/ modules it requires and golang.org/x/mod 0.41.0): govulncheck
reported nine reachable standard-library vulnerabilities fixed in go1.27.2 and
five in x/net 0.58.0 fixed in 0.60.0. golangci-lint moves to 2.14.0, which reads
go1.27.2's export data (2.13.2 cannot). macOS ARM64, Go 1.27.2, golangci-lint
2.14.0, GoReleaser 2.18.1 (through `go run`), GnuPG 2.5.24.

Checks: `make check` (golangci-lint 0 issues), `make docs-check`, `make vuln`
(no reachable vulnerabilities), `make actionlint`, `go vet -tags=acc ./...`,
`go mod tidy -diff` (no diff) and GoReleaser's `check` passed. A snapshot build
with signing (`goreleaser release --snapshot --clean --skip=publish` with
`GPG_FINGERPRINT` set and a keyring holding the release key) built all eleven
target archives, the SHA256SUMS file and `SHA256SUMS.sig`, and `gpg --verify` in
a fresh keyring holding only `release-signing-key.asc` reported a good signature
from fingerprint `FE9D 704B 2C1E 6675 46F0 EBB1 E031 C4DE 04D8 19D6`.

`TestAccResourceUser_unresolvedCreationIsNotReplaced` and
`TestAccResourceUser_refreshBeforeLateCommitKeepsResource`, the two tests the
changed helpers serve, passed on a disposable Pocket ID 2.18.0.

Not run: the rest of the acceptance suites and the native proofs, because the
provider code is unchanged from 3.1.1 (whose evidence follows) and the dependency
changes are patch releases of the Go toolchain and the x/ modules; the release
workflow's `make test-acc-matrix` ran on the tag.

Release run 38310528505 (2026-10-12) passed every step: `make check`, `make vuln`
and `make test-acc-matrix` on the tagged source, the key import with the
fingerprint check, the signed draft build, signature verification with the
public key alone, and the attestations. The published
`terraform-provider-pocketid_3.1.2_SHA256SUMS` has digest
`fa54d76ea8100659b18664c1134d9d046ba98e15c1629cb791e993c7079bb29e`; its
`.sig` verified in a fresh keyring holding only `release-signing-key.asc`, and
`gh attestation verify` accepted the SHA256SUMS file and the darwin_arm64
archive. `lifecycle.py` passed with OpenTofu 1.13.1 and Terraform 1.16.4 on
2.18.0 using the downloaded darwin_arm64 archive (verified against SHA256SUMS)
from a filesystem mirror. The release was published on 2026-10-12.

## Release 3.1.1 evidence — 2026-10-08

Pocket ID 2.18.0 support, `preset` on `pocketid_client_logo` and the
`pocketid_logo_presets` data source; supported servers are 2.14.0 through 2.18.0.
macOS ARM64, Docker via OrbStack, Go 1.27.1, golangci-lint 2.13.2, GoReleaser
2.18.1, OpenTofu 1.13.1, Terraform 1.16.4. The provider source is the tree of
the private 3.1.0 build (`b560963`, recommitted as `4bd560c` with the public
committer address; identical tree); the release commit changes documentation only.

Checks: `make check` (golangci-lint 0 issues), `make docs-check`, `make vuln` (no
reachable vulnerabilities), `make actionlint`, `go vet -tags=acc ./...`,
`go mod tidy -diff` (no diff) and GoReleaser's `check` all passed, and
`goreleaser release --snapshot --clean --skip=publish` built all eleven target
archives and the SHA256SUMS file.

Acceptance, `make test-acc-provider` on every supported version (top-level tests,
no failures, no skips; the preset test fetches the selfh.st index and icons from
jsDelivr, so the fixture and the host need internet access):

| Pocket ID | `internal/provider` | `internal/datasources` |
|---|---|---|
| 2.14.0 | 174/174 | 116/116 |
| 2.15.0 | 174/174 | 116/116 |
| 2.16.0 | 174/174 | 116/116 |
| 2.17.0 | 174/174 | 116/116 |
| 2.18.0 | 174/174 | 116/116 |

Native proofs, binaries built from the release tree and stamped 3.1.1, the old
provider the published 3.0.1 archive, verified against its SHA256SUMS and that
file's digest from INSTALL.md (its unpacked binary for `upgrade_users_groups.py`):

- `lifecycle.py` on 2.18.0 and 2.14.0 and `upgrade.py` on 2.18.0 passed with both
  OpenTofu and Terraform.
- `upgrade_users_groups.py` and `application_config.py` on 2.18.0, both tools:
  every step of the 3.0.1-to-3.1.1 takeover passed (empty refreshed and
  unrefreshed plans after `init -upgrade`, an update applied, IDs, groups and
  claims unchanged; the application configuration planned empty), and each
  script then stopped at an assertion about 2.4.104's own behavior that 3.0.1
  no longer has (`upgrade_users_groups.py` line 183 expects the old provider
  never to converge on omitted names; `application_config.py` line 178 expects
  `show` to fail on 2.4.x state).
- `client_upgrade.py` stopped before the upgrade (line 171): it needs the 2.4.x
  bug of recording a client rename Pocket ID ignored, which 3.0.1 fixed. It
  therefore proved nothing for this release.
- In their place, a real configuration: the homelab's service-provisioning root
  (26 clients, their groups and secrets, users, the application configuration),
  with state written by 3.0.1, planned no change to any of them under the 3.1.0
  build of this tree, against Pocket ID 2.18.0.

The three 2.4.x-specific scripts need a 3.x baseline before the next release
that changes state; that rework is not part of this release.

Release workflow: the first attempt stopped in `make test-acc-matrix` on 2.17.0
when `TestAccResourceAPIClientAccess_outOfBandChanges` ended the package without
a reported failure (the fixture withholds raw output); that test passed 10 of 10
times locally on 2.17.0, and the rerun of the job passed and built the draft.
The SHA256SUMS digest is
`c2295e742d737d0e9d018578e8ff4107e182eea3ea863a89e48aa302c50c2753`. Every
published asset verified against SHA256SUMS, the SHA256SUMS attestation
verified, and `lifecycle.py` passed with both tools on 2.18.0 with the downloaded
darwin_arm64 archive in a filesystem mirror.

## Release 3.0.0 evidence — 2026-10-03

The first release of the project on its own terms (UPSTREAM.md); supported servers
are Pocket ID 2.14.0 through 2.17.0. macOS ARM64, Docker via OrbStack, Go 1.27.1,
golangci-lint 2.13.2, OpenTofu 1.13.1, Terraform 1.16.4. Results below were
produced from commit `29af154`, the last source change before the release commit
(the two later commits change CHANGELOG.md and README.md only).

Checks: `make check` (fmt, vet, race unit tests, script tests, build, golangci-lint
with 0 issues), `make docs-check`, `make vuln` (no reachable vulnerabilities),
`make actionlint` and `go mod tidy` (no diff) all passed. `make release-check` was
not run locally (GoReleaser is not installed on this machine); the release workflow
runs it.

Acceptance, `make test-acc-supported` (the full provider and data-source suites on
one disposable fixture per version; top-level tests, no failures, no skips):

| Pocket ID | `internal/provider` | `internal/datasources` |
|---|---|---|
| 2.14.0 | 173/173 | 114/114 |
| 2.15.0 | 173/173 | 114/114 |
| 2.16.0 | 173/173 | 114/114 |
| 2.17.0 | 173/173 | 114/114 |

Native proofs, 12 of 12 passing, binaries built from `29af154` and stamped 3.0.0 in
a mirror: on 2.17.0 with both OpenTofu and Terraform, `lifecycle.py`, `upgrade.py`,
`client_upgrade.py` (empty plan after the switch), `upgrade_users_groups.py` and
`application_config.py`; `lifecycle.py` also on 2.14.0 with both tools. The old
provider for the upgrade proofs was the 2.4.104 archive kept from that release's
verification (`terraform-provider-pocketid_2.4.104_darwin_arm64.zip`; its unpacked
binary for `upgrade_users_groups.py`); the archive could not be re-verified
against the published SHA256SUMS during this run because the release asset was not
reachable anonymously.

Independent review: every package and the integrated tree were reviewed by Codex
(gpt-6-astra) in several rounds before and during integration; the reviews are
recorded with the release commit's history in the project's issue notes, not here.
Known limits carried into 3.0.0: PostgreSQL-backed servers were covered by source
inspection only (UUID comparison is case-insensitive for that reason); the
admin-key containment rules refuse legitimate values that happen to contain the key
(documented in CHANGELOG.md).

## Release 2.4.104 evidence — 2026-10-02

Pocket ID 2.17.0 support; supported servers move to 2.17.0 and 2.16.0. macOS ARM64,
Docker via OrbStack, Go 1.27.1, golangci-lint 2.13.2, tfplugindocs 0.25.0,
govulncheck 1.7.0, actionlint 1.7.12, OpenTofu 1.12.6, Terraform 1.16.4. The checks
and acceptance results below were produced from commit `67f35dc`, after the review
fixes described at the end of this section; the native results come from commit
`d47b611` and were not repeated after those fixes, which touch only the
cleanup-failure path, messages, tests and Make/CI targets, none of them exercised
by the native scripts.

The 2.16.0 to 2.17.0 server source was compared directly
(`backend/internal/dto`, `controller`, `model`, `appconfig`, `service`). The
management API changes are: `autoCreateOidcClientSecret` (required) in the
application-configuration update; `createdSecret` in the client-create response;
`backchannelLogoutURL` on clients. Users, groups, custom claims, SCIM, LDAP sync,
one-time access tokens, API keys and the version endpoint are unchanged on the wire.

Before the fixes (commit `4dd080d`: the 2.4.103 source with only the fixture
allowlist changed), client and application-config acceptance on 2.17.0 passed 21
of 24: `TestAccResourceApplicationConfig_basic` and `_dataSource` failed (HTTP 400)
and `TestAccResourceClient_secretContinuity` failed (two secrets). With the
application-config and secret-revocation commits, 25 of 25 passed. With only the
revoke disabled in a local build, both
`TestAccResourceClient_onlyProviderSecretAfterCreate` and
`TestAccResourceClient_secretContinuity` fail on 2.17.0.

Final results:

- `make check` (format, vet, unit tests with the race detector, build, lint: 0
  issues), `go vet -tags=acc ./...`, `make actionlint`, `go mod tidy -diff` and
  `make docs-check` are clean. `make vuln`: no reachable vulnerabilities; two
  advisories in required-module code that is not called, GO-2026-6179 and
  GO-2026-6180 in `golang.org/x/mod` v0.38.0 (fixed in v0.40.0).
- `python3 scripts/disposable-pocketid.py VERSION -- go test -v -count=1 -timeout 20m ./internal/provider -tags=acc`:
  **68 of 68** on 2.16.0 and on 2.17.0.
- The same for `./internal/datasources`: **41 of 41** on 2.16.0 and on 2.17.0.
- `make test-acc-provider POCKETID_VERSION=VERSION` (both packages, one fixture):
  **109 of 109** on 2.16.0 and on 2.17.0.
- `make test-acc-matrix` (client resource and data-source, and application-config
  acceptance): **28 of 28** on each of 2.14.0, 2.15.0, 2.16.0 and 2.17.0.
- New acceptance coverage: exactly one secret after creating a confidential client,
  matching the prefix of `client_secret`, and none on a public client, with a
  direct API call first proving 2.17.0 does create a secret of its own;
  `backchannel_logout_url` create, change, unrelated update, import, removal (each
  checked against the server), a value set outside Terraform showing as a planned
  change, plan-time rejection of http for a public client, a fragment and a
  relative URL, and on 2.14.0 to 2.16.0 refusal before any mutation; both client
  data sources reading the URL (on 2.16.0 and 2.17.0).
- `tests/native/upgrade.py` from the **published 2.4.103** darwin_arm64 archive (its
  SHA256SUMS file checked against the digest in the release notes, then the
  archive against that file) to this build, on 2.17.0 with **OpenTofu and
  Terraform**: empty plan after the upgrade; client ID, secret and replay protection
  kept through updates; a back-channel logout URL set outside Terraform kept by an
  update applied with `-refresh=false`, shown by the next refreshed plan, and an
  empty plan once configured. The client 2.4.103 created on 2.17.0 had two
  secrets. The same script with OpenTofu on 2.16.0 passes (one secret).
- A binary stamped 2.4.104 in an unpacked mirror passes `tests/native/lifecycle.py`
  (one secret, client-credentials authentication with it and failure with a wrong
  one, import, empty plan; OpenTofu with enforced state and plan encryption) and
  `tests/native/application_config.py` (old payload rejected, SMTP-only update
  preserving every returned setting, data source, removal) with both tools on
  2.17.0.

Review fixes (commits `d5cf11b` to `67f35dc`):

- After a failed rollback DELETE, a client counts as gone only on Pocket ID's
  structured not-found error for an OIDC client. The v2.14.0, v2.15.0, v2.16.0 and
  v2.17.0 source all return `apperror.NotFound("OIDC client")` from
  `getClientInternal` and `DeleteClient`, serialized by the error handler as
  `{"error":"OIDC client not found","code":"not_found","details":{"resource":"OIDC client"},...}`.
  Unit cases: a bare, HTML, missing-route and other-resource 404 each keep the
  client ID in state (`TestClientPartialCreation`); a rejected revoke followed by
  a failed cleanup keeps the ID with a bare or HTML 404 and is a verified rollback
  with the structured body; a rejected allowed-groups update after secret
  generation, followed by a failed cleanup, keeps both the ID and the generated
  secret. With the previous any-404 check restored, the four new
  `TestClientPartialCreation` 404 cases fail.
- With the Read assignment removed, both `TestClientReadBackchannelLogoutURL`
  cases fail now that they start from a stale value.
- Data-source acceptance now runs in `test-acc-provider` and, for the client data
  sources, in `test-acc` and `test-acc-matrix`.

Not run: Linux or any other cross-built platform; `make release-check`
(GoReleaser is not installed here); the native lifecycle and application-config
scripts on 2.16.0 and older; the full provider and data-source suites on 2.15.0
and 2.14.0; 2.17.0 with `autoCreateOidcClientSecret` turned off (the server then
returns no secret, the path 2.16.0 exercises); any live instance.

## Release 2.4.103 evidence — 2026-09-23

Adds the non-authoritative `pocketid_group_membership` resource and an `email`
lookup key on the `pocketid_user` data source. No schema change to any existing
resource or data source. Tested with OpenTofu 1.12.6 and Terraform 1.16.0 on
macOS ARM64, Docker via OrbStack.

- `go vet ./...`, `gofmt -l`, `golangci-lint run ./...` (v2.13.2), and
  `go mod tidy -diff` are clean. `go test -race ./internal/...` passes.
- `make docs` (tfplugindocs 0.25.0) regenerates only `docs/resources/group_membership.md`
  (new) and `docs/data-sources/user.md` (the `email` lookup key); `docs-check`
  is clean once committed.
- Reproduced live, then documented rather than changed: a `pocketid_group_membership`
  resource combined with a `pocketid_user` resource for the *same* user, where
  that `pocketid_user` resource never sets `groups`, plans to clear the
  membership on the very next refresh. `pocketid_user.groups` is Optional and
  not Computed, so an omitted `groups` in configuration is authoritative for
  "no groups" on every plan — the same behavior
  `TestAccResourceUser_withGroups`'s existing "Remove all groups" step already
  covers, just triggered here by a resource that never configured `groups` at
  all rather than one that cleared it. `pocketid_group_membership`'s
  acceptance tests therefore target users created directly through the API
  (never through a `pocketid_user` resource), and the resource's docs warn
  against combining it with `pocketid_user.groups` for the same user.
  `pocketid_group` does not manage membership in any form and is unaffected.

### Independent review (Codex, gpt-6-sol) and fixes — 2026-09-23

A read-only review of the three commits above found five issues, each
reproduced as a failing test against the pre-fix code before being fixed:

1. **P1, blocking the real use case (one user added to ~15 groups in one
   apply):** `Client.AddUserToGroup` / `RemoveUserFromGroup`'s read-modify-write
   against `PUT /api/users/{id}/user-groups` raced when two
   `pocketid_group_membership` resources for the same user ran concurrently —
   Terraform's default parallelism is 10. `TestAccResourceGroupMembership_manyGroupsOneApply`
   (one user, five groups, one apply) failed reliably against the unfixed
   code. Fixed by serializing Create/Delete per user ID inside the provider
   process with a package-level map of mutexes
   (`internal/resources/group_membership_resource.go`); a concurrent writer
   *outside* this provider process remains a documented, unfixable race (see
   the resource's own docs and the changelog).
2. **P2:** the `pocketid_user` data source's username/email lookups, and the
   `pocketid_users` list data source, called `ListUsers()` once and silently
   missed any user past the first page (server default 20 items per page).
   Fixed with `Client.ListAllUsers`, which follows pagination fully and also
   passes the search term to the server's `search` filter to narrow each page.
   `pocketid_users` had the identical bug (found while extending the fix, not
   in the original review) and uses the same helper.
3. **P2:** `pocketid_group_membership`'s Read and Delete treated *every* 404
   from checking the user as "gone" — including a 404 whose body means the API
   path itself doesn't exist (`HTTPError.MissingEndpoint`: wrong base URL, or a
   server too old to have the endpoint). Fixed to only treat a
   confirmed-missing user as gone; a missing-endpoint 404 now surfaces as an
   error on both paths.
4. **P2:** the new resource's own example suggested combining it with a
   `pocketid_user` resource that "never sets its own `groups` attribute" —
   directly contradicting the resource's own warning (and finding 1's
   evidence) that an omitted `groups` still authoritatively clears the
   membership. Removed the suggestion from the template, generated docs, and
   the example.
5. **P3:** the `pocketid_user` data source's exactly-one-of-`id`/`username`/`email`
   rule was enforced only at apply time inside Read. Added a `ConfigValidators`
   (`datasourcevalidator.ExactlyOneOf`) so it fails at plan/validate time too.

New coverage added for all five: `internal/resources/group_membership_resource_test.go`
gained concurrent-adds and mixed-concurrent-add/remove tests for one user (run
under `-race`) and missing-endpoint-vs-missing-user tests for Read and Delete;
`internal/client/list_all_users_test.go` gained pagination and page-2 tests
for `ListAllUsers`; `internal/datasources/user_data_source_test.go` and
`users_data_source_test.go` gained page-2 lookup tests and a `ConfigValidators`
test; `internal/provider/resource_group_membership_test.go` gained
`TestAccResourceGroupMembership_manyGroupsOneApply`.

After this round: the full acceptance suite passed 64 of 64 on both 2.14.0
and 2.15.0 (`./internal/provider -tags=acc`), and 40 of 40 on both
(`./internal/datasources -tags=acc`, still not wired into any Make target or
CI workflow, a pre-existing gap).

### Second independent review round (Codex, gpt-6-sol) — 2026-09-23

Re-review of the fixes above confirmed the lock, pagination, docs, and
`ConfigValidators` changes, and found two more issues:

1. **P2, blocking:** the fix above still accepted *every* 404 except the
   exact `{"error": "API endpoint not found"}` sentinel as "user gone" — a
   proxy or wrong base URL returning a generic (for example HTML) 404 would
   still have been misread as a missing user, and Delete separately accepted
   a 404 from the update-user-groups `PUT` itself, which does not prove the
   user is gone. Fixed by reading the actual Pocket-ID source for the exact
   positive signal (see below) instead of a negative "not this one other
   thing" check, and, in Delete, re-`GET`-ing on a `PUT` 404 and accepting
   only when that re-`GET` positively confirms the user is gone.
2. **P3:** `Client.ListAllUsers` treated a nonempty page reporting
   `pagination.totalPages` absent or zero as "no more pages", which would
   have silently truncated a result behind a server that omitted or
   misreported that field. Fixed to return an error for that case instead of
   guessing.

**Finding the exact confirmation signal:** read `backend/internal/service/user_service.go`,
`backend/internal/apperror/{error,constructors}.go`, `backend/internal/middleware/error_handler.go`,
and `backend/internal/dto/error_dto.go` from the pinned `v2.14.0` and `v2.15.0`
tags via `gh api`/`raw.githubusercontent.com`. `GetUser` returns
`apperror.UserNotFound()` (`New(CodeUserNotFound, http.StatusNotFound, "User
not found")`, `CodeUserNotFound = "user_not_found"`) on `gorm.ErrRecordNotFound`;
`ErrorHandlerMiddleware` serializes any `*apperror.Error` as
`dto.ErrorDto{Error, Code, Details, RequestID}` (`json:"error"`, `json:"code"`,
...). So a confirmed-missing user is `HTTP 404` with body
`{"error": "User not found", "code": "user_not_found", "request_id": "..."}` —
identical on both `v2.14.0` and `v2.15.0`. The "API endpoint not found"
sentinel, by contrast, is a bare `gin.H{"error": ...}` from the router's
unmatched-route handler (`backend/frontend/frontend_included.go`) with no
`code` field, so the two never collide. Added `HTTPError.UserNotFound` (set
only for this exact shape) and `client.IsUserNotFound(err)`; `RemoveUserFromGroup`
now also re-`GET`s on a 404 from its own `PUT` and only treats that as
"already removed" when `IsUserNotFound` confirms it there too.

New coverage: nine `internal/client/group_membership_test.go` cases covering
a confirmed-missing user (no `PUT` attempted), a generic 404 on the initial
`GET` (error), a `PUT` 404 with the user still present on re-`GET` (error), a
`PUT` 404 with the user confirmed gone on re-`GET` (success), and a `PUT` 500
(no re-`GET` attempted, error); `internal/client/list_all_users_test.go`
gained a malformed-pagination case; `internal/resources/group_membership_resource_test.go`
gained the same generic-404 and `PUT`-404 cases at the resource level for
Read and Delete; `internal/provider/resource_group_membership_test.go` gained
`TestAccResourceGroupMembership_deleteWhenUserAlreadyGone` (deletes the user
out of band, then confirms the whole lifecycle - refresh and, when reached,
Delete - stays error-free).

Final counts after both review rounds:

- `go vet ./...`, `go vet -tags=acc ./...`, `gofmt -l`, `golangci-lint run
  ./...` (0 issues), `go mod tidy -diff`, and `govulncheck` (0 reachable, same
  2 pre-existing unused-module advisories) are all clean. `go test -race
  ./internal/...` passes.
- `make docs` / `docs-check`: no drift (this round changed no schema).
- The full acceptance suite (`./internal/provider -tags=acc`) passes on both
  2.14.0 and 2.15.0: **65 of 65 tests** (64 after the first review round,
  plus `TestAccResourceGroupMembership_deleteWhenUserAlreadyGone`).
- `./internal/datasources -tags=acc` passes on both 2.14.0 and 2.15.0: **40 of
  40 tests** (unchanged by this round; still not wired into any Make target
  or CI workflow, a pre-existing gap).
- Not run: Linux or any other cross-built platform, Pocket ID 2.16, native
  Terraform/OpenTofu lifecycle/upgrade rehearsal (no schema change, so none is
  required by INSTALL.md's own criteria), and any live instance.

## Release 2.4.102 evidence — 2026-09-23

Upstream #116 cherry-picked with authorship kept. Its pre-update read is merged with
the existing federated-identity read, so an update makes one read. The
application-configuration payload now starts from a copy of the server
configuration, as in upstream #103.
Tested with OpenTofu 1.12.6 and Terraform 1.16.0 on macOS ARM64.

- `make check`, `make vuln`, `make docs-check` and `go mod tidy -diff` pass.
- The full acceptance suite passes on both 2.14.0 and 2.15.0. It now includes
  upstream's `TestAccResourceClient_preservesUnmanagedFields`: it sets description,
  skip-consent and both token lifetimes through the API, renames the client, and
  checks that all four survive. With only the `preserveUnmanagedClientFields` call
  removed, it fails on 2.15.0.
- `TestApplicationConfigSMTPPreservesSettings` still sets every modelled field and
  requires an SMTP-only update to send each one back unchanged.
- A binary stamped 2.4.102 in a packed mirror passes `tests/native/lifecycle.py` and
  `tests/native/application_config.py`, both fresh and upgraded from the published
  2.4.1 archive, with Terraform and OpenTofu on both 2.14.0 and 2.15.0.
- `tests/native/upgrade.py` from the **published 2.4.1** darwin_arm64 archive (checked
  against its release's SHA256SUMS digest), with both tools on 2.15.0: empty plan,
  client ID, secret and replay protection kept through an update.

Not run: Linux or any other cross-built platform, Pocket ID 2.16, and any live instance.

## Release 2.4.1 evidence — 2026-09-20

An independent read-only review of published 2.4.0 (Codex, gpt-6-astra) reported three
defects and one validation gap. Each defect was first reproduced as a failing
acceptance test against the 2.4.0 code on Pocket ID 2.15.0, with the predicted cause:

| Case | 2.4.0 result |
|---|---|
| Two identities sharing issuer/subject/audience, `replay_protection` omitted, unrelated rename | second identity silently went `true` → `false` |
| `replay_protection = terraform_data.flag.output` (unknown while planning) | "Provider produced invalid plan ... planned value cty.True does not match config value" |
| `public_keys = [valid, null]` | "inconsistent result after apply ... element 1 has vanished", after the server was changed |

Same platform and tool versions as 2.4.0. With the fixes:

- `make check`, `make vuln`, `make actionlint`, `go mod tidy -diff` and the generated-doc
  check pass. The full acceptance suite (56 tests) passes on both 2.14.0 and 2.15.0.
- The public-key acceptance test now also round-trips an RSA key carrying `alg`, so the
  server's re-encoding is shown not to read as drift for RSA as well as EC keys.
- `tests/native/upgrade.py` from the **published 2.3.2** archive, Terraform and OpenTofu:
  an administrator enables replay protection on one of two identities outside
  Terraform; the new build applies an unrelated update with `-refresh=false` while state
  still predates the attribute, and each identity keeps its own server value; later
  plans are empty. From the **published 2.4.0** archive: empty plan, and identity,
  secret and replay protection kept through an update.
- A binary stamped 2.4.1 passes `tests/native/lifecycle.py` with both tools on both
  versions, and `tests/native/application_config.py` upgraded from 2.3.2 and from 2.4.0
  with both tools on 2.15.0.

The review also checked, and found sound: rebuilding the planned list with the nested
custom type, distinct-identity reordering, unknown identity fields, create/replace/
import, whole-list null/unknown handling, semantic JSON equality on Create, Update and
Read, the private-parameter list, pre-release and missing-version handling in the
2.15.0 gate, and the absence of a state upgrader. Two limits it noted stand: if a
future server reorders keys or adds or drops JWK members when re-encoding, that would
read as drift; and an explicit `subject = ""` or `audience = ""` reads back as null,
which predates these releases.

Not run: Linux or any other cross-built platform, and any live instance.

## Release 2.4.0 evidence — 2026-09-20

The supported matrix moves to **Pocket ID 2.14.0 and 2.15.0** (official Linux ARM64
images); 2.13.0 is retired from support, CI and the fixture allowlist. Local
platform darwin_arm64, Go 1.27.1, golangci-lint 2.13.2, Terraform 1.16.0 and
OpenTofu 1.12.6.

- The 2.14.0..2.15.0 server source was compared directly. The management API gains
  two read-only routes and one writable field, `publicKeys` on a federated identity;
  the client list now returns `allowedUserGroups` instead of a count, which this
  provider never read. The application-configuration DTO is byte-identical, and
  `/api/version/current` moved modules with the same path, auth and response.
- Released 2.3.2, unchanged, passes the full acceptance suite on 2.15.0.
- `make check`, `make actionlint`, `go mod tidy -diff` and `make vuln` pass.
  `make vuln` first reported reachable GO-2026-6443 in gRPC 1.83.1, the transport
  between Terraform and the provider; 1.83.2 clears it, and the suite below was
  re-run on 2.15.0 afterward. Two advisories remain in unused required-module code.
- The full acceptance suite (53 tests) passes on both 2.14.0 and 2.15.0. On 2.14.0 `public_keys` is refused before any mutation; on
  2.15.0 keys written with padding and a different member order survive create,
  an unrelated update, a key-set change, import and removal with empty follow-up
  plans, which proves the server's re-encoding does not read as drift.
- `replay_protection`: an explicit `false` holds; an omitted value keeps an existing
  identity's setting through an unrelated update and through inserting a new
  identity ahead of it, and a new identity gets `true`.
- The secret-continuity check and `tests/native/lifecycle.py` selected their 2.14+
  assertions with `== "2.14.0"`, so they were silently skipped on any later server.
  They now compare versions and run on 2.15.0.
- Upgrade from the released archive, with native **Terraform and OpenTofu** on 2.15.0:

```sh
make build
python3 scripts/disposable-pocketid.py 2.15.0 -- python3 tests/native/upgrade.py tofu \
  "$PWD/dist/terraform-provider-pocketid_2.3.2_darwin_arm64.zip" "$PWD/bin/terraform-provider-pocketid"
```

  Released 2.3.2 creates a confidential client with a federated identity. The new
  build then plans nothing, keeps the client ID and secret, records the server's
  `replayProtection` on refresh, and leaves it unchanged through an unrelated update.

- A binary stamped 2.4.0 in an isolated unpacked mirror, beside the published 2.3.2
  archive, passes `tests/native/lifecycle.py` and `tests/native/application_config.py`
  with native **Terraform and OpenTofu on both versions**: install, create, refresh,
  update, import, empty plan, delete, one secret and usable client authentication;
  old-payload HTTP 400, SMTP-only update preserving every unrelated returned
  setting, data-source reads and removal; and the same SMTP lifecycle started under
  2.3.2 and upgraded to 2.4.0. OpenTofu runs enforce state, backup and saved-plan
  encryption.

Not run: Linux or any other cross-built platform, and any live instance.

## Release 2.3.2 evidence — 2026-09-06

The supported matrix is **Pocket ID 2.13.0 and 2.14.0**, using official Linux
ARM64 images. Version 2.9.0 is retired from support and the fixture allowlist.
The tool/platform versions below remain the same as 2.3.1. This candidate also
includes the dependency and maintenance cleanup at `327dafd`.

- `make check`, `make actionlint`, `make vuln`, `go mod tidy -diff` and
  generated documentation checks pass. The vulnerability scan found no reachable
  advisories or affected imported packages; two advisories remain in unused
  required-module code.
- Focused resource/client/data-source tests and `go test -race ./internal/...`
  pass. The HTTP regression exercises GET/merge/PUT/response with null and unknown
  attributes, nondefault passkey policy, restrictive CIMD allowlist, and every
  unrelated modeled setting. Explicit `false` and explicit empty values remain
  distinct from omission.
- All client and application-configuration acceptance tests pass on both supported
  versions, including the two application-config failures deferred in 2.3.1.
  The full 2.14 provider acceptance suite also passes, with no exclusions.
  Existing OIDC client-secret code is unchanged.
- Native **Terraform and OpenTofu on both versions** first submit the old payload
  to the actual server validator and require HTTP 400 with no changes. They then
  import an empty configuration resource, refresh, require an empty plan, apply
  SMTP-only changes, compare every returned server setting, verify resource and
  data-source mappings, refresh/reimport and require empty plans again. Removing
  attributes or destroying the singleton resource preserves server configuration.
- Upgrading the real v2.3.1 archive to the candidate passes on both supported
  server versions with both native tools, including refresh and an empty plan.
- Native OpenTofu verifies enforced encryption for state, backups and a saved
  no-change plan. Synthetic credentials exist only in isolated temporary test
  environments; no production credentials or endpoints are used. SMTP delivery
  and browser/passkey login are outside these provider tests.

Pinned contract references: [v2.14.0 request schema](https://github.com/pocket-id/pocket-id/blob/v2.14.0/backend/internal/dto/app_config_dto.go),
[v2.14.0 controller](https://github.com/pocket-id/pocket-id/blob/v2.14.0/backend/internal/controller/app_config_controller.go),
and [v2.13.0 request schema](https://github.com/pocket-id/pocket-id/blob/v2.13.0/backend/internal/dto/app_config_dto.go).

To repeat the native SMTP regression, build the release binary in an isolated
unpacked mirror (do not install over an existing provider), then run:

```sh
mkdir -p /tmp/pocketid-test-mirror/registry.terraform.io/irashack/pocketid/2.3.2/darwin_arm64
go build -ldflags '-X main.version=2.3.2' -o /tmp/pocketid-test-mirror/registry.terraform.io/irashack/pocketid/2.3.2/darwin_arm64/terraform-provider-pocketid_v2.3.2 .
for version in 2.14.0 2.15.0; do
  for tool in terraform tofu; do
    python3 scripts/disposable-pocketid.py "$version" -- python3 tests/native/application_config.py "$tool" /tmp/pocketid-test-mirror 2.3.2
  done
done
```

For upgrade coverage, also place the verified v2.3.1 archive in the same isolated
mirror and append `2.3.1` to the native test command. It imports with that old
binary, changes the version pin to 2.3.2, initializes, then requires refresh and
an empty plan before the SMTP update.

Substitute the platform directory for your test host. Release packaging uses
GoReleaser as documented in RELEASE_CHECKLIST.md. Production adoption is separate.

## Historical release 2.3.1 evidence (not the current support matrix)

Local platform: **darwin_arm64**. Go **1.27.1**, golangci-lint **2.13.2**,
Terraform **1.16.0**, OpenTofu **1.12.6**, GoReleaser **2.18.1**.
Official Pocket ID images **2.9.0, 2.13.0, 2.14.0** run as Linux ARM64 containers.

- The #96 regression failed on the untouched upstream v2.3.0 client (HTTP 404),
  then passed with the compatibility patch.
- Unit coverage includes actual methods/paths and old/new response bodies,
  semantic ordering including 2.9, verified/unverified missing routes, malformed
  or empty version bodies, authentication/server/transport failures, disconnected
  and timed-out secret responses, empty/malformed secrets, no mutation retries,
  public-client preflight, fixed-ID conflicts, partial creation, failed cleanup,
  uncertain cleanup confirmed absent, and trace-log/diagnostic secret exclusion.
- Client acceptance covers create/read/import/update/delete and secret continuity
  on the listed image versions. On 2.14, continuity additionally checks exactly
  one secret using the read-only metadata endpoint.
- Native Terraform and OpenTofu exercise create, refresh, metadata update, import,
  empty plan and deletion. On 2.14 they also prove client-credentials authentication
  succeeds with the generated secret and fails with an intentionally wrong secret.
  Import returns no secret and does not rotate the existing one.
- OpenTofu native tests enable AES-GCM state **and plan** encryption. They check
  state/backup envelopes and that a saved plan is encrypted and readable with the
  key. This is separate from sensitive marking.

### Historical 2.3.1 scope limits (application-config failures fixed in 2.3.2)

A full upstream acceptance run on **2.13.0** found two failing tests:
`TestAccResourceApplicationConfig_basic` and
`TestAccResourceApplicationConfig_dataSource` (HTTP 400 on configuration update).
They concern application-wide configuration, not client-secret creation, and are
left as a bounded backlog. The release does not claim the entire suite is green.
The broader 2.14 provider acceptance run excludes only these application-config
tests; client, group, user, one-time-token, LDAP-disabled and SCIM tests pass.
Duplicate-user/group assertions were updated to expect status-only HTTP 409
rather than arbitrary server text, consistent with secret-safe diagnostics.

Pocket ID releases earlier than 2.9 and later than 2.14.0 were not live-tested.
Terraform/OpenTofu versions other than those named were not tested. Cross-built
Windows, FreeBSD, Darwin AMD64, Linux 386 and ARM variants are not runtime-tested
locally. Linux CI results, when available, belong to their linked workflow run;
a successful cross-build alone is not a live compatibility result.

## Maintenance cleanup verification — 2026-09-06 (unreleased source)

After the dependency updates recorded in UPSTREAM.md, local darwin_arm64 checks
passed using Go 1.27.1 (now the preferred toolchain in go.mod):

- `make check`: format, vet, unit/race tests, build and golangci-lint 2.13.2.
- `make actionlint`: workflow syntax and expression validation, actionlint 1.7.12.
- `make vuln`: govulncheck 1.7.0 found no reachable vulnerabilities and none in
  imported packages; two advisories remain in required modules outside the
  imported package graph. This is a point-in-time scan, not a blanket guarantee.
- `make test-acc-matrix`: client lifecycle on official Pocket ID 2.9.0, 2.13.0
  and 2.14.0 images, with each disposable container removed afterward.
- `make test-acc-provider`: broader 2.14 acceptance, explicitly excluding
  `TestAccResourceApplicationConfig*` as documented above.
- `make docs`: generated docs from the actual provider schema with tfplugindocs
  0.25.0. Example Terraform formatting and local README links passed.
- GoReleaser 2.18.1 configuration validation and `go mod tidy -diff` passed.

These are source checks, not a new release or native binary migration rehearsal.
The changed GitHub workflows have been checked locally but not run on GitHub.
CI selects the preferred toolchain from go.mod; the lower `go` directive remains
the language/module minimum rather than the CI toolchain selection.
