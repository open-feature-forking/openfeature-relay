# test/testbed

The launchpad contract (UC-022): what a flagd testbed image does on its control port, as the provider test suites rely
on it. The test is parameterized by image, so the same cases run against the upstream testbed images (the 3.x launchpad and the
4.x beta) and against the relay testbed.

```bash
make testbed-launchpad-image                       # builds testbed-launchpad:local from the test-harness submodule
make testbed-contract IMAGE=testbed-launchpad:local
make testbed-contract IMAGE=<relay testbed image> KIND=relay
```

`make testbed-contract-both` builds both images (`testbed-launchpad:local` and the relay testbed, `flagd-testbed:local`)
and runs the contract against each, the launchpad as `KIND=launchpad` and the relay testbed as `KIND=relay`.

`KIND` is `launchpad` (the default), `launchpad-v4` (see "The 4.x launchpad") or `relay`. Four cases pin quirks of the upstream launchpad that the relay testbed
fixes on purpose, and each has a branch per kind:

| Quirk | `KIND=launchpad` | `KIND=relay` |
|---|---|---|
| 1. A failed `/start?config=nope` is remembered | a restart and a bare `/start` fail too | `/restart?seconds=0` reaches ready and a bare `/start` answers `200` |
| 2. An unknown configuration answers late | `500` after at least 10 s, "health check timed out" | `400` within 100 ms, `Failed to start flagd: unknown configuration "nope"` |
| 3. `/change` rewrites `rawflags/changing-flag.json` | the layout is a golden | the file is unchanged |
| 4. A failed start leaves nothing listening | 8013, 8014 and 8015 refuse connections | 8013 still serves |

Every other case runs on both kinds. The relay branches run against any `IMAGE` with `KIND=relay`.

The launchpad image is the oracle. `make testbed-launchpad-image` builds the testbed Dockerfile of the test-harness
submodule with its default base, upstream flagd v0.19.0 pinned by digest, and not the way `test/integration` builds flagd.
The ends of the idle event and sync streams during an outage are recorded in `testdata/outage-stream-ends.golden` from
that image, and the relay testbed must end them the same way.

The goldens in `testdata/` are the bytes of `/flags/allFlags.json` at start and after one and two `/change` calls.
`TESTBED_UPDATE_GOLDEN=1` rewrites them from the image under test; review the diff before committing.

The test runs the image with the engine in `CONTAINER_ENGINE` (`docker` by default, `podman` works too) on the same host (Linux, or WSL). It dials the container's address. Where the host cannot reach one (rootless podman with pasta) it dials the ports published on 127.0.0.1 and reads the listening sockets from `/proc/net/tcp` inside the container; it logs which path it uses, and `TESTBED_REQUIRE_DIRECT=1` (set in CI) turns the fallback into a failure. The `/flags` mount has `:z` for SELinux.

## The 4.x launchpad

`make testbed-contract-v4` runs the contract against the published flagd-testbed 4.x beta image (no submodule, no local build) as
`KIND=launchpad-v4`, and against the relay testbed as `KIND=relay`. The image, tag and digest, is the `FROM` line of
`launchpad-v4/Dockerfile`, which Dependabot bumps. `launchpad-v4` takes every branch that is not the relay's (`kind(t) != kindRelay`).

The goldens are shared: `golden()` reads `testdata/v4/<name>` for `launchpad-v4` when it exists and `testdata/<name>` otherwise
(at `v4.0.0-beta.3` there is no `testdata/v4`: the v3.12.0 test-harness flags are the 4.x flags). `TESTBED_UPDATE_GOLDEN=1` with
`KIND=launchpad-v4` never writes a shared file: it writes `testdata/v4/<name>` where the bytes differ and removes it where they do not.

`testLaunchpadV4` adds the 4.x behaviours: `/start` of a running backend restores the baseline (an earlier `/change` is discarded),
and `/start` and `/change` answer only once the new state is served. It also pins where the 4.x launchpad keeps the change and the
relay testbed does not: `/start` after `/stop`, `/start?config=<other>` on a running backend, `/start` while a `/restart` is pending
(and, not pinned, `/start` of a flagd that is not ready). The image has no `/reset` and no `/healthz`. CI runs it as the
non-required, nightly or manual job `testbed-v4-contract`.

## The control API description

The contract of the control port is the OpenFeature provider TCK's description of it, `specification/assets/provider-tck/openapi/control-api.yaml` of open-feature/spec (version 0.0.1). This repository does not carry a copy: `go.mod` pins the Go module that embeds it, `github.com/open-feature/spec/specification/assets/provider-tck`, at v0.1.0, and the test reads the file from there.
(The `spec` submodule is at v0.9.0, which has no provider-tck assets, and moving it would move the specification that the other suites read.)
A new release of the description arrives as a bump of that module.

- `openapi_test.go`: the description is valid; every request and response of the control port is validated against it (`bed.call` does it for the whole contract, for both kinds); the control API runs on a fake target with no container (`TestRelayControlAPIConformsOnAFakeTarget`);
  a completeness check reads the routes and statuses of the sources of the relay testbed and of the launchpad (the `test-harness` submodule) and compares them with the description (`TestDescriptionIsCompleteForTheServers`).
- `openapi_image_test.go` (`TestTestbedDescription`): the optional operations, unknown paths and methods, the promises of the description (served when the answer comes, the baseline of `/start`, state across a restart), `/reset`, the health endpoints of flagd, the TLS certificate, the configurations of the image against the launchpad's `configs` directory, concurrent calls and a failing `/change`.

An answer the description lacks is listed in `undescribed` in `openapi_test.go`, with the reason; the test fails on an unlisted one and on a listed one that no source gives any more. Where the launchpad does not keep a promise of the description, the test logs `DISAGREEMENT (launchpad)` and the relay testbed must keep it.

With podman, point `DOCKER_HOST` at its socket and run the test where the container addresses are routable:

```bash
export DOCKER_HOST=unix://$XDG_RUNTIME_DIR/podman/podman.sock
cd test/testbed && podman unshare --rootless-netns env TESTBED_IMAGE=<image> TESTBED_KIND=<kind> go test -count=1 -v ./...
```
