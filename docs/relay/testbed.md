---
description: The flagd testbed built by the relay builder, and how its control module drives a runtime
---

# The testbed

The provider test suites run against a flagd testbed: flagd plus a control API on port 8080 that the suites call to start, stop, restart, change and reset flagd, and to check that it is up ([UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md)).
In this repository the testbed is a distribution, built by the relay builder from `distributions/flagd-testbed/manifest.yaml`.
It is a drop-in for the flagd-testbed image: the suites, the compose file, the flags and the configurations of `test-harness` are used unchanged, and the nightly CI run of the RPC and in-process suites runs them against both images and compares the scenarios that pass.

The testbed is a test harness.
No standard distribution contains a module under `testbed/` (NFR-015).

## The pieces

| Piece | Module | What it does |
|-------|--------|--------------|
| control module | `testbed/control` | serves the control API on its own port: `POST` on `/start`, `/stop`, `/restart`, `/change` and `/reset`, `GET` on `/healthz`; holds the combined flags in memory, renders them to `allFlags.json`, and drives a runtime through a control target |
| listener gate | `service/transport/gate` | the layer through which the runtime opens its listeners; closing it closes every port the way a killed process does |
| runtime reset | `runtime` (`Runtime.Reset`) | empties the store and loads every source again, so a start serves the baseline flags of the sources |
| testbed source | `testbed/source` | a sync provider with the scheme `testbed:` that serves the combined flags from memory, so the runtime reads no file the testbed changes |
| flagd target | `testbed/cmd` | the control target for flagd: the gate, the reset, the testbed source and a configuration switch |

The manifest holds only what the pinned suites use: the file and testbed sync providers, flagd's configuration format and evaluator, the flag evaluation and flag sync endpoints, and noop telemetry.
`TestTestbedManifestIsMinimal` fails when a component is added without a suite that needs it.

## The listener gate

`/stop` and `/restart` must look like a stopped process to a provider: new connections are refused and open streams break.
A middleware that rejects requests would leave the port open and the streams alive, and providers would take another code path.

The runtime opens every listener through the gate's `Listen`, which has the signature of `net.Listen`.

- **Close** closes every listener, so new connections are refused, and closes every accepted connection with a plain close: a FIN, with no `GOAWAY` or other goodbye at the application level.
- **Open** binds the same addresses again, a port chosen by the system included.
- The runtime keeps running behind a closed gate, and the control port is outside it.

## The reset

A `/start` with the configuration in use keeps the process and the runtime, and restores the baseline flags: the combined flags as they were read from the raw flags, so a `/change` does not survive it.
While the testbed is open to its clients, it does not reset the runtime. It loads the baseline document the way `/change` does, waits until the store holds it, renders `allFlags.json` and answers, with the gate open throughout; when the baseline is in force already it loads nothing. After a `/stop` or `/restart`, and after a failed start, the testbed closes the gate, calls `Runtime.Reset`, and opens the gate once the runtime is ready again.

`Reset` removes every flag and document in one step, takes the runtime out of readiness, and has every sync provider deliver its full flag configuration again, an unchanged source included.
It returns when every source is accepted again, or names the sources that were not when the start timeout ends.
Once every provider has delivered again, `Reset` waits at most 5 s (the time a service endpoint has to stop) for the delivery loops to reach its marker: a configuration format that has not returned from an earlier delivery then fails the `Reset` with `a delivery did not return within 5s` and the sources not accepted, where the start timeout of 10 s used to be the limit.
A `/start` with another configuration builds a new runtime in the same process instead.

`/change` toggles `changing-flag` in the control module's in-memory state and hands the new document to the target.
The target fires the testbed source and waits until the store holds that version (`Runtime.WaitAccepted`), and only then does the control module render `allFlags.json`, atomically.
The raw flag files are never written.

## The control module and its target

The control module knows no flagd type, so the testbed of another provider SDK or vendor can reuse the server, its texts and timeouts, and its tests.
It drives what is under test through `control.Target`:

```go
type Target interface {
    Start(ctx context.Context, config string) error              // clean and ready, still closed to clients
    Open(ctx context.Context) error                              // open to clients, after the render
    Stop(ctx context.Context) error                              // closed to clients, still running
    Load(ctx context.Context, document []byte, version string) error // after /change: return once held
    Ready() bool
}
```

The server calls one method at a time.
`Start` returns an error wrapping `control.ErrUnknownConfiguration` for a configuration the target does not have, and the server answers it with `400` at once and leaves the target as it was.
When `Config.Configs` names a directory (the default `/configs`), the server checks the name against it before it takes the lock, and a name with no file there is answered without calling the target; a name with a file is passed to the target, which may still answer `ErrUnknownConfiguration`, and the server answers that `400` too after the lock.
With `Config.NoConfigs` the target decides every name.
A target reads the combined flags from `Server.Document` when it loads that source.
A target that also implements the optional `SelectorLoader` interface, `LoadSelector(ctx, name, data, version) error`, is handed each selector file the server holds when that file changes: after a `/change`, and when a `/start` restores the baseline in place.
A target without it reads the selector files itself.

A second target needs only those five methods:

```go
type myTarget struct{ srv *mytestbed.Server }

func (t *myTarget) Start(ctx context.Context, config string) error { return t.srv.Restart(ctx, config) }
func (t *myTarget) Open(context.Context) error                     { return t.srv.Listen() }
func (t *myTarget) Stop(context.Context) error                     { return t.srv.CloseListeners() }
func (t *myTarget) Load(ctx context.Context, doc []byte, v string) error { return t.srv.Apply(ctx, doc, v) }
func (t *myTarget) Ready() bool                                    { return t.srv.Healthy() }

func main() {
    s := control.New(control.Config{}, &myTarget{srv: mytestbed.New()})
    log.Fatal(s.Serve(context.Background()))
}
```

`control.Config` defaults reproduce the pinned launchpad (glossary: Launchpad API): port 8080, `/configs`, `/rawflags`, `/flags/allFlags.json`, a start timeout of 10 seconds and a change timeout of 5 seconds.
The flagd testbed reads overrides from `TESTBED_*` environment variables.

For the interim exception to the description's methods, `/start`, `/stop`, `/restart` and `/change` also answer `GET`, as the launchpad does: the switch is `acceptLaunchpadGET` in `testbed/control/server.go`, and every other method is `405` ([UC-022 BR-001](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md#br-001-compatible-api)).

Four launchpad quirks are fixed ([UC-022 BR-001](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md#br-001-compatible-api)): a failed start keeps the last good configuration, an unknown configuration is answered at once, an unknown configuration takes no port down and cancels no pending restart, and `/change` rewrites no file.

## Running it

| Command | What it runs |
|---------|--------------|
| `make testbed-relay-image` | builds the relay testbed image `flagd-testbed:local` |
| `make testbed-contract-both` | the launchpad contract against the flagd-testbed image and the relay testbed; on a pull request that touches the testbed's inputs (job `testbed-control`), and in the `testbed` job nightly on `main`, with `FULL_CI=true`, or from a manual run |
| `make testbed-contract-v4` | the contract against the flagd-testbed 4.x beta launchpad image (`test/testbed/launchpad-v4/Dockerfile`) and the relay testbed; the non-required job `testbed-v4-contract`, nightly on `main`, with `FULL_CI=true`, or from a manual run |
| `make testbed-suites` | the RPC and in-process suites against both images, with the passing scenarios compared; the nightly `testbed` job, with `FULL_CI=true` or from a manual run, not on pull requests |
| `.github/scripts/provider-suites.sh <java\|java-tck\|python\|js>` | the Java (legacy e2e and TCK), Python and JS flagd provider suites, cloned read-only at pinned commits, against the upstream flagd-testbed image and the relay testbed built with the same data version; identical sets of passed scenarios are green. The non-required job `provider-suites`, nightly on `main`, with `FULL_CI=true` or from a manual run. Python and JS hardcode the image, so the script patches that line in its clone |
| `make testbed-rpc-outages` | the RPC outage scenarios (`@reconnect`, `@events`, `@grace`); the job `testbed-rpc-outages`, nightly on `main`, with `FULL_CI=true`, or from a manual run, not on pull requests |

The testbed targets (`testbed-launchpad-image`, `testbed-relay-image`, `testbed-contract*`, `testbed-suites`, `testbed-rpc-outages`), the documentation targets and the `test/testbed` tests call the container engine in `CONTAINER_ENGINE`, which is `docker` by default (a single binary name; empty counts as unset): `make testbed-contract CONTAINER_ENGINE=podman IMAGE=<image> KIND=relay`.
A `TESTBED_RELAY_IMAGE` given on the command line or in the environment names an image that is already there, which is not built.
The contract dials each container's address. Where the host cannot reach one (rootless podman with pasta, the default), it dials the ports the container publishes on random ports of 127.0.0.1 and reads the listening sockets from `/proc/net/tcp` inside the container, because the engine's proxy
accepts connections whether or not anything listens. The test logs which of the two it uses; `TESTBED_REQUIRE_DIRECT=1` (set in CI) makes the fallback a failure. `/flags` is mounted with `:z` for SELinux hosts.
The buildx targets (`docker-build-flagd`, `docker-push-flagd`) and the CI image and release scripts under `.github/scripts` need docker.
`testbed-grpc-sync`, `upgrade-test`, `image-test`, `flagd-integration-test` and the load tests (`test-load-smoke`, `test-load`) use `CONTAINER_ENGINE` too.
Under rootless podman, `image-test` builds with `podman build` and `podman manifest` instead of buildx; the multi-platform test needs QEMU binfmt on the host.
`flagd-integration-test` starts `podman system service` on a socket of its own when none listens, and runs without testcontainers' reaper.
`testbed-grpc-sync` and the grpc scenario of the upgrade differential put the containers that reach each other by address on a network created for the test, because pasta gives containers none.
In `testbed-grpc-sync`, `TESTBED_REQUIRE_DIRECT=1` (set in CI) also makes a testbed, flagd-full or envoy container without a host-reachable address a failure.
podman keeps built images under `localhost/`; `IMAGE=` takes the short name.

### Against the Java provider's suites

`test/testbed/java-dropin.sh` runs the Java flagd provider's TCK (`tck`) or its legacy e2e suites (`e2e`) from a
java-sdk-contrib checkout against one image, and writes a per-scenario `cases.tsv` that diffs across images (#307). The
nightly `provider-suites` job runs the `e2e` suites (`java`) and the TCK (`java-tck`) through it. Check out the checkout's `providers/flagd/test-harness` submodule at the version of the image's data,
and commit that bump locally, because the e2e profile runs `git submodule update` itself. The script deletes the
checkout's `providers/flagd/target/surefire-reports` before each run.

Read the exit statuses and `summary.txt` of both runs before the diff. Exit 3 means a test class is missing or ran
no scenario. Exit 4 means a container did not start. Either way that run's `cases.tsv` compares nothing. Exit 1 only
says that some scenario failed: the e2e suites at a harness newer than the provider's steps fail some scenarios on
every image, so both runs may exit 1 and still compare.

With a local Docker engine, the script needs no setup. Testcontainers' compose support starts a socat ambassador
with container links, which podman refuses (`link is not supported`). Under rootless podman, a Docker daemon in a
container works instead. Its API port and the published port range are free choices; the range carries the ports the
suites map, so pick ones no other service uses:

```bash
DIND=dind-java API=23707 LO=47000 HI=47999
podman run -d --name "$DIND" --privileged -p 127.0.0.1:$API:$API -p 127.0.0.1:$LO-$HI:$LO-$HI \
  --sysctl net.ipv4.ip_local_port_range="$LO $HI" -v "$JAVA_DIR:$JAVA_DIR" \
  docker.io/library/docker:29-dind dockerd --host=tcp://0.0.0.0:$API --tls=false
export DOCKER_HOST=tcp://127.0.0.1:$API
podman save localhost/flagd-testbed:local | docker load
test/testbed/java-dropin.sh "$JAVA_DIR" tck localhost/flagd-testbed local out/relay-tck; echo "relay: $?"
test/testbed/java-dropin.sh "$JAVA_DIR" tck ghcr.io/open-feature/flagd-testbed v3.12.0 out/upstream-tck; echo "upstream: $?"
cat out/upstream-tck/summary.txt out/relay-tck/summary.txt
diff out/upstream-tck/cases.tsv out/relay-tck/cases.tsv
podman rm -f "$DIND"
```

## Not in the testbed yet

- Fault injection and `/faults`: [#194](https://github.com/open-feature-forking/openfeature-relay/issues/194).
- A public `/fetch` call: [#195](https://github.com/open-feature-forking/openfeature-relay/issues/195).
- An event sink that records evaluation events: [#196](https://github.com/open-feature-forking/openfeature-relay/issues/196).
- OFREP, the `@unixsocket` scenarios (no suite runs them, neither image has a `socket` configuration and none is planned; the relay's own socket support is tested in `test/distributions`, TC-005 step 3a), and the `@fractional-v1` and `@fractional-v2` scenarios ([#47](https://github.com/open-feature-forking/openfeature-relay/issues/47)).
