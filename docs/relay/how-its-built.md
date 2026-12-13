---
description: The specification and the agent loop that implements it
---

# How it's built

## The specification is the contract

The specification follows the AI Unified Process:

- [Vision](../vision.md): the problem, the idea, scope and success criteria.
- [Requirements](../requirements.md): functional requirements as user stories, non-functional requirements and constraints, each with an id.
- [Glossary](../glossary.md): the terms used in code, commits and pull requests, with the words to avoid.
- [Use cases](../use_cases/UC-001-build-custom-distribution.md): one per goal of a role, with main success scenario, alternative flows and business rules.
- [Research](../research/cross-vendor-evaluation.md): studies that informed the design.

A behaviour the specification does not state is a question, not a decision.

## The agent loop

The code is written by AI agents in a fixed loop, one role per agent, with the project lead approving each plan and able to stop any pull request:

| Role | Writes code | Does |
|------|-------------|------|
| planner | no | turns a use case into steps, characterization tests, gates and risks |
| opposer | no | attacks the plan before code is written; a blocker sends it back |
| implementer | yes | implements the approved steps on its own branch, with the real gate output |
| mechanic | yes | does the steps the plan marks as mechanical |
| reviewer | no | re-runs the gates and reviews the pull request |

Every slice lands on `main` as a pull request in this repository, and flagd's gates — unit tests, lint, the evaluator boundary, benchmarks and the flagd test harness — have to stay green.

The agent definitions are in [`.claude/agents/`](https://github.com/open-feature-forking/openfeature-relay/tree/main/.claude/agents), the plans and their reviews in [`.claude/plans/`](https://github.com/open-feature-forking/openfeature-relay/tree/main/.claude/plans), and the working agreement in [`CLAUDE.md`](https://github.com/open-feature-forking/openfeature-relay/blob/main/CLAUDE.md).

## The reference Dockerfile

[`builder/reference/Dockerfile`](https://github.com/open-feature-forking/openfeature-relay/blob/main/builder/reference/Dockerfile) packages a distribution's generated source as an image, the way flagd's own Dockerfile does: the same two pinned digests (Go toolchain and distroless `static:nonroot`), the same build flags, and the FIPS variant against the certified Go Cryptographic Module. It is a static file; the Builder does not emit it.

- **Build arguments:** `DIST_PATH` (the source directory in the context, default `.`), `VERSION`, `COMMIT`, `DATE`, `FIPS=on` for the FIPS variant and `GOFLAGS` (empty by default; see [Reproducible builds](#reproducible-builds)).
- **Context:** a custom distribution without `replaces` uses its source directory. A distribution of this repository replaces modules with directories of the repository, so its context is the repository root and `DIST_PATH` is the generated directory.
- **Entrypoint:** `/flagd-build`, as in flagd's image, so that a Deployment with `command:` keeps working when it swaps flagd's image for a distribution's. The image runs as `65532:65532` and has no shell and no labels; `version --verbose` reports the distribution, its version, the commit and the date.
- **Platforms:** the builder stage runs on the build platform and cross-compiles, so a multi-platform build needs no emulation.

`flagd/build.Dockerfile` and `flagd-proxy/build.Dockerfile` stay as they are; flagd-full is still built from them.

## Reproducible builds

Each tool stamps the build date it is given:

| Tool | Build date when none is given |
|---|---|
| Builder (`relay-builder`) | `SOURCE_DATE_EPOCH` if set and not empty, else the committer date of the commit the manifest's directory is at, else `unknown`. `--date` overrides it. |
| `.github/scripts/release-build.sh` | its fourth argument if given; else `SOURCE_DATE_EPOCH`; else the committer date of the commit argument. Converting the date needs GNU `date`. |
| `builder/reference/Dockerfile`, `flagd/build.Dockerfile` | the `DATE` build argument, as given. Neither reads `SOURCE_DATE_EPOCH` or git, and an empty `DATE` stamps an empty date. |

`SOURCE_DATE_EPOCH` is seconds since 1970, digits only, at most 253402300799 (the end of year 9999). Anything else fails the build before anything is generated. Dates are UTC, RFC 3339.

The release workflow stamps the day of the commit it runs for (`.github/workflows/release-please.yaml`, the `date` step, from the push event's commit timestamp), in the format it always used (`2026-12-13`), and passes it to `release-build.sh` and to the images' `DATE`. It used to stamp the day of the run. The workflow is disabled in this repository.

A binary keeps the directory it was built in, and Go can stamp the repository's state (commit, commit time, whether the tree is modified) into a binary built from a checkout.
Both are off by default, and `GOFLAGS="-trimpath -buildvcs=false"` removes them.
`release-build.sh` uses them unless `GOFLAGS` is set (to the empty string for the old behaviour), and the release workflow passes them as the `GOFLAGS` build argument of the images of `flagd` and `flagd-proxy`.
`make` and the Dockerfiles' own defaults are unchanged: a build outside the release keeps them off.
The change is item "Released binaries are built reproducibly" of #78.

With those flags, two builds of one commit in different directories give the same binary, with the same Go toolchain and module versions. A build from a modified tree still carries the commit's date, and its source differs, so it is not that commit's binary.

Effects of the flags:

- Stack traces name module paths (`example.test/probe/main.go:3`) in place of the host's paths.
- `go version -m` shows `-trimpath=true` and no longer lists the `-ldflags` setting or the `vcs.*` settings that scanners and SBOM tools read. The version, commit and date stay in the binary: `flagd version` prints them.

The check that proves it, `.github/scripts/release-reproducible-check.sh`, is the `reproducible` part of the release dry run (`release-dry-run.sh`, `DRY_RUN_PART=reproducible`; the matrix of `build.yaml` and `release-check.yaml`).
It clones the commit twice, into directories of different names and depths, and builds `flagd`, `flagd-proxy` and the five standard distributions with `release-build.sh` for linux/amd64 (the second checkout has older file times and its build starts later).
Then it compares the SHA-256 of every binary.
The builds run with `REPRO_GOFLAGS`, which defaults to `-trimpath -buildvcs=false`, so the check does not depend on the default of `release-build.sh`.
When two binaries differ it prints the diff of their `go version -m` and runs `diffoscope` if installed.
Without the flags the two builds differ, as expected: the build directory is in the binary. With them, all seven binaries are identical.

Not reproducible, whatever the flags:

- The SBOM: each run writes a new serial number and a timestamp.
- The release archives: their entries keep the file modification times of the checkout.
- Container image layers: not checked here.
