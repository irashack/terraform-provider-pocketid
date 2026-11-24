# Release procedure

The mechanical steps have scripts: `scripts/push-public.py` (the only way a ref
goes to the public repository, step 8), `scripts/release-verify.sh` (steps 8 and
9) and `scripts/release-registries.py` (step 10). `.claude/skills/release` is the
short path through this file for an agent session.

1. Integrate the work. Merge each `changelog.d/*.md` fragment into a new
   `CHANGELOG.md` section, keeping every **Breaking** mark, and delete the
   fragments. Update README, TESTING and INSTALL (which gets an upgrade section for
   the release). Preserve LICENSE and upstream authors.
2. Run the checks: `make check`, `make docs-check`, `make actionlint`, `make vuln`,
   `go vet -tags=acc ./...`, `go mod tidy -diff` and, with GoReleaser 2.20.0
   installed, `make release-check`. Record exact tool versions and any failure.
3. Run the full acceptance suites on every supported server:
   `make test-acc-supported`. It runs `make test-acc-provider` (the provider and
   data-source suites on one fixture) on Pocket ID 2.14.0, 2.15.0, 2.16.0, 2.17.0,
   2.18.0 and 2.19.3 in turn; the push run of `.forgejo/workflows/acceptance.yml`
   on `main-maintenance` runs the same, one job per version. This is the pre-tag
   gate for the full suites. The release workflow does not repeat it: its gate is
   `make test-acc-matrix`, every acceptance test family (`make test-acc`) on all
   six versions, and CI runs the full suites only on 2.18.0 and 2.19.3. Record the
   pass counts per version and package.
4. Run the native proofs from TESTING.md with Terraform **and** OpenTofu:
   (`.forgejo/workflows/release-proofs.yml` runs `lifecycle.py`, `upgrade.py` and
   `application_config.py` this way on a Forgejo Actions runner, on the two newest
   supported versions; start it by hand with the version to release and the last
   published one)
   - `tests/native/lifecycle.py` against a build stamped with the release version,
     in a mirror.
   - The upgrade proofs run from the **last released version's published archive**
     (checksums verified against that release's SHA256SUMS), never from a build of
     its source alone: `tests/native/upgrade.py` and
     `tests/native/application_config.py` with that version as `OLD_VERSION`. The
     new build must take over its state with an empty plan.
     `tests/native/client_upgrade.py` and `tests/native/upgrade_users_groups.py`
     prove the upgrade from 2.4.x and assert a 2.4.104 starting point: they do not
     run from a 3.x release; say so in TESTING.md.
   - Run them on the newest supported version and on every other supported version the release's changes
     depend on. State in TESTING.md what ran and what did not. Same-address
     releases need upgrade/refresh/empty-plan proof without state-provider
     replacement.
5. Review the focused diff and public metadata for credentials, state, private
   configuration and accidental local committer addresses. Document untested
   platforms.
6. Commit reviewed source. Check that the version number is not already an upstream
   tag (`git ls-remote --tags upstream`; upstream has a `release/v3` branch, so a
   3.x tag may appear there) so two different releases are not called the same
   thing. Create a stable version tag after validation.
7. Build with pinned GoReleaser 2.20.0 using `.goreleaser.yml`:
   `goreleaser release --clean --skip=publish --skip=sign`. Check all expected target
   ZIPs and SHA256SUMS. Signing happens in the release workflow: the `signs` section
   of `.goreleaser.yml` signs SHA256SUMS with the key in `release-signing-key.asc`,
   whose private half is the repository's `GPG_PRIVATE_KEY` Actions secret (the
   maintainer keeps the custody copy outside the repository). A local build signs too when `GPG_FINGERPRINT` is set and
   `GNUPGHOME` holds the key.
8. Publish the tag/source and release archives, manifest, SHA256SUMS and
   SHA256SUMS.sig. Verify the draft's signature with `gpg --verify` against
   `release-signing-key.asc` first. Include the SHA256SUMS digest and exact
   validation evidence in release notes.
9. Download the published artifacts into a fresh directory, verify all checksums,
   install via a native mirror and repeat native Terraform/OpenTofu lifecycle
   checks. A tag or successful build alone is not a released-provider proof. The
   archive you verify here is the input to the next release's upgrade proofs.
10. Confirm both registries carry the version and its documentation. The
    Terraform Registry ingests the release through its GitHub webhook and reads
    the pages from the tag's source archive, so before tagging `git archive HEAD | tar -t | grep -c
    '^docs/.*\.md$'` must count every page (3.1.2 and 3.1.3 shipped
    with `/docs export-ignore` and have none there). Check
    `https://registry.terraform.io/v2/providers/irashack/pocketid?include=provider-versions`
    for the version, then `/v2/provider-versions/<id>?include=provider-docs` for
    its pages; the OpenTofu registry's
    `https://api.opentofu.org/registry/docs/providers/irashack/pocketid/index.json`
    lists versions as it picks them up. The Terraform Registry copies the GitHub
    repository description onto each version when it ingests it: keep that
    description current before publishing.

The GoReleaser GitHub workflow is for an explicit manual release run from
`main-maintenance` (the branch the workflow accepts), accepting only an existing
stable tag on that branch. It validates the tagged source, runs `make check`,
`make vuln` and `make test-acc-matrix` (the `TestAcc` tests, not the full
`make test-acc-supported` run of step 3), and creates a draft. Add the checksum-manifest
digest from the run summary and the validation results to its notes before
explicitly publishing. Existing released tags must never be moved or rebuilt in
place. Routine CI runs on branch/PR changes. Automatic development releases,
cleanup and contributor-edit jobs are not enabled in this project; the only
automatic releases are the security patches below. The provider is registered on the Terraform and OpenTofu registries as
`irashack/pocketid`; each ingests a published release on its own (step 10).

## Automatic security releases

`scripts/auto-release.py` releases security patches without a person: a newer Go
toolchain or module that fixes a vulnerability in the latest release, nothing
else. The maintainer runs it hourly from a clean checkout of the private remote's
`main-maintenance`; each run takes at most one step and exits, and `--dry-run`
shows the step it would take without writing anything. Once a week it scans the published linux_amd64
binary with govulncheck. A finding with a fix becomes a pull request
`auto/security-vX.Y.Z` that bumps the toolchain or modules and prepares the release
commit as step 1 does (trailer `Auto-release: vX.Y.Z`); later runs merge it once
its checks pass, require the acceptance push run and a release-proofs run on the
merged commit (dispatching the latter), run `make vuln` again, tag it, and then do
steps 8 to 10 with short-lived GitHub tokens (an hour each, this repository
only, never stored). A finding with no fix goes to the issue "Unfixed
vulnerabilities in the latest release".

It refuses, rather than releases, anything that is not such a patch: since the
last release tag only go.mod, go.sum, the changelog, README.md, INSTALL.md,
TESTING.md, docs/, templates/index.md.tmpl and the bug template may change, and
every commit must be the maintainer's and either an automatic release commit or
docs-only. Any other change (provider code, scripts/, the Makefile, workflows)
means a release by hand with this checklist. Every failure opens or comments on
an issue titled "Automatic release: <step> failed", and runs stay blocked until it
is closed. Left by hand after an automatic release: the TESTING.md evidence record
and INSTALL.md's digest, as for 3.2.3, and telling whoever installs a pinned
commit to pick it up.

## Release v3.1.4

A documentation release with no provider change (`git diff v3.1.3 v3.1.4 --stat
-- internal main.go go.mod go.sum tests scripts` is empty). `.gitattributes` no
longer export-ignores `docs/`, so the Terraform Registry, which reads pages from
the tag's source archive, gets the documentation 3.1.2 and 3.1.3 lack. Every
resource and data source page now has an example, every importable resource an
import section, and the prose drops the "OpenTofu registry pending" wording. The
release workflow's gates are the acceptance gate; TESTING.md ("Release 3.1.4
evidence") records the rest.

## Release v3.1.3

A patch release that changes only `.goreleaser.yml` and documentation: the
32-bit ARM Linux build is one GOARM 6 archive named `linux_arm`. The Terraform
Registry refused v3.1.2 as a whole because its `linux_armv6` and `linux_armv7`
archives are not Terraform platform names, so archive names must stay
`{os}_{arch}` with Terraform's architecture names. The provider code and
dependencies are v3.1.2's (`git diff v3.1.2 v3.1.3 --stat -- internal main.go
go.mod go.sum tests scripts` is empty); the release workflow's gates are the
acceptance gate. TESTING.md ("Release 3.1.3 evidence") records the local run.
Publication as for v3.1.2; the Terraform Registry ingests the release through
its webhook, and the OpenTofu registry through its submissions.

## Release v3.1.2

A patch release with no provider code change: `git diff v3.1.1 v3.1.2 --stat
-- internal main.go tests scripts` names only
`internal/provider/resource_user_unresolved_acc_test.go`, whose two proxy
helpers move from `ReverseProxy.Director` (deprecated by Go 1.26, which
staticcheck then flags) to `Rewrite`; the two tests they serve ran on a
disposable 2.18.0 before tagging. `go.mod` and
`go.sum` change for Go 1.26 as the language version, the go1.27.2 toolchain and
golang.org/x/net 0.60.0 with the x/ modules it requires (x/mod 0.41.0, x/crypto
0.57.0, x/sync 0.23.0, x/sys 0.48.0, x/text 0.42.0, x/tools 0.49.0), because
`make vuln` reported reachable vulnerabilities that go1.27.2 and x/net 0.60.0
fix; the Makefile's golangci-lint moves to 2.14.0, since 2.13.2 cannot read
go1.27.2's export data. It adds release signing for the registries (`.goreleaser.yml` `signs`, the
workflow's key import and verification, `release-signing-key.asc`) and the
documentation of 2026-10-12 (attribution, upstream review). Step 2's checks ran;
steps 3 and 4 were not repeated for an identical provider tree, and the release
workflow's `make test-acc-matrix` is the acceptance gate for this release.
TESTING.md ("Release 3.1.2 evidence") records the local run, including a signed
snapshot build verified with the public key alone. Publication: set the
`GPG_PRIVATE_KEY` secret, push `main-maintenance` and `v3.1.2` to the public
repository, run the release workflow for `v3.1.2`, verify the draft's assets and
`SHA256SUMS.sig`, publish, then submit the key and provider to the registries.

## Release v3.1.1

A minor release: Pocket ID 2.18.0 support, `preset` on `pocketid_client_logo` and
the `pocketid_logo_presets` data source. 3.1.0 was tagged in the private Forgejo
repository and built for the homelab, but its commit carried a local committer
address, so the same tree was recommitted and ships as 3.1.1; the private v3.1.0
tag stays where it is and was never published. Upgrade proofs run from the
published 3.0.1 archive on 2.18.0 with both tools; TESTING.md ("Release 3.1.1
evidence") records the run. Publication: push `main-maintenance` and `v3.1.1` to
the public repository, run the release workflow for `v3.1.1`, verify the draft's
assets and the downloaded binary, then publish.

## Release v3.0.1

v3.0.0 was tagged and pushed but never released: its release workflow run failed
`TestAccResourceScimSync_runsTheSyncDuringTheApply` on the Linux runner, whose
container could not reach the test's SCIM server. Pushed tags are not moved, so its
content ships as 3.0.1 with a test-fixture fix; the provider's behavior is
unchanged, and everything below about 3.0.0 holds for 3.0.1 (the changelog's 3.0.0
section stays the list of changes from 2.4.x).

A major release: the changelog's 3.0.0 section collects the deliberate breaking
changes (`allowed_user_groups` as a set, an immutable `client_id`, the Go module
path, data sources without password attributes, stricter plan-time validators).
Supported Pocket ID servers are 2.14.0 through 2.17.0, and the project is
maintained independently of upstream (UPSTREAM.md). The state-compatibility rule
covers state written by 2.4.103 and 2.4.104; the upgrade proofs run from the
published 2.4.104 archive on 2.17.0 with both tools, as in step 4, and
`application_config.py` needs a target build with write-only attributes and
Terraform or OpenTofu 1.11 or later. TESTING.md ("Which native proofs a release
runs") lists the 3.0.0 matrix: every `tests/native/*.py` script on 2.17.0 with
Terraform and OpenTofu, `lifecycle.py` also on 2.14.0, the old provider taken
from the verified 2.4.104 archive (its unpacked binary for
`upgrade_users_groups.py`). Publication, as for earlier releases, is
owner-run: push the branch and tag, run the release workflow for `v3.0.1`, verify
the draft's assets and the downloaded binary, then publish. Then follow INSTALL.md's
upgrade section for 3.0.1.

## Earlier releases

The notes below record how earlier releases were published, as they were then.

### Release v2.4.104

A same-address patch on 2.4.103 for Pocket ID 2.17.0: application-configuration
updates, revocation of the secret 2.17.0 creates with a client, and the new optional
`pocketid_client.backchannel_logout_url`. No schema version change; 2.4.103 state
plans empty. `git ls-remote --tags upstream` showed no v2.4.104 on 2026-10-02 (the
newest upstream tag was v2.5.0); check again before tagging. The release workflow's
`make test-acc-matrix` now runs four fixture versions (2.14.0 to 2.17.0). The upgrade
proof is `tests/native/upgrade.py` from the published 2.4.103 archive on 2.17.0 with
both tools; TESTING.md records the local run. Publication, as for earlier releases,
is owner-run: push the branch and tag, run the release workflow for `v2.4.104`,
verify the draft's assets and downloaded binary, then publish. Then follow
INSTALL.md's "Upgrade from fork 2.4.103 to 2.4.104".

### Release v2.4.103

An additive same-address release on 2.4.102: the new `pocketid_group_membership`
resource and an `email` lookup key on the `pocketid_user` data source. No schema
change to any existing resource or data source, so upgrading is a drop-in patch
with an empty plan for existing configurations. Before tagging, check the
number is not an upstream tag (`git ls-remote --tags upstream`).

### Release v2.4.102

v2.4.101 was tagged and pushed but never built or released; pushed tags are not
moved, so its content ships as 2.4.102.

A same-address patch on 2.4.1 carrying upstream #116 and #103's copy-first
application configuration; no schema change. Fork patch
releases on the 2.4 line are numbered from 2.4.101 because upstream has released
different 2.4.0 to 2.4.2. Before tagging a fork release, check that the number is
not an upstream tag (`git ls-remote --tags upstream`). The upgrade proof is
`tests/native/upgrade.py` from the published 2.4.1 archive. Publication runs
`dist/release-v2.4.102/publish.sh` on the release workstation; it verifies
the draft's assets and runs the downloaded binary through the native lifecycle
before publishing. Then follow INSTALL.md's "Upgrade from fork 2.4.1 to 2.4.102".

### Releases v2.4.0 and v2.4.1

A same-address minor release: new optional attributes, one documented behavior
change, no schema version change and no state-provider replacement. The upgrade
proof for it is `tests/native/upgrade.py` from the published 2.3.2 archive, plus
`tests/native/application_config.py ... 2.4.1 2.3.2`. 2.4.1 is a patch on 2.4.0 from an
independent post-release review. Publication commands:

```sh
git push origin main-maintenance
git push origin v2.4.1
gh workflow run release.yml --repo irashack/terraform-provider-pocketid --ref main-maintenance -f tag=v2.4.1
```

Then verify the draft as described below for v2.3.2, substituting the version, and
follow INSTALL.md's "Upgrade from fork 2.3.2 or 2.4.0 to 2.4.1".

### Prepared patch v2.3.2

The candidate follows maintenance commit `327dafd` and adds the SMTP fix and
current/prior minor-series support policy. The configured release remote is
`origin` (`https://github.com/irashack/terraform-provider-pocketid.git`); this
checkout has no Forgejo remote. Repository authority/remotes were not changed.
Local commit/tag and packaging do not publish or install a provider.

After local validation and tag creation, the remaining publication commands are:

```sh
git push origin main-maintenance
git push origin v2.3.2
gh workflow run release.yml --repo irashack/terraform-provider-pocketid --ref main-maintenance -f tag=v2.3.2
```

Wait for the existing workflow to produce its draft. Verify its assets, add the
**published build's** SHA256SUMS digest and native validation evidence to the
notes, then explicitly publish the draft. Local and CI archive hashes can differ;
consumers must pin the published assets. Follow INSTALL.md for a same-address
2.3.1 → 2.3.2 upgrade; no state-provider replacement or development override.
Registry registration/signing remains separate and pending.
