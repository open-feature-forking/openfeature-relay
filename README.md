# OpenFeature Relay

**Build the flag relay you need, from components — with flagd as the reference implementation.**

> [!IMPORTANT]
> This is an independent **proof of concept**, incubated by a flagd maintainer.
> It is **not** an official OpenFeature or CNCF project, and nothing here is endorsed by the OpenFeature Technical Committee.
> If the idea holds up, the pieces are shaped so they can be proposed to [open-feature/flagd](https://github.com/open-feature/flagd) later.
> Until then there are no releases and no images; build from source.

## What is it?

A **flag relay** is a process that syncs flag configurations from somewhere, keeps them, evaluates them and serves them to OpenFeature clients — over [OFREP](https://github.com/open-feature/protocol), flagd's flag evaluation API, flag sync for in-process providers, or something else.
[flagd](https://flagd.dev) is one. So are a vendor's edge proxy and relay proxy.

OpenFeature Relay is a **runtime and a builder** for flag relays, in the way the [OpenTelemetry Collector Builder](https://opentelemetry.io/docs/collector/custom-collector/) is for collectors:

- you list the components you want in a **manifest**,
- the **builder** generates and compiles a **distribution** that contains exactly those components,
- anyone can write a component in their own Go module and build it in, without forking.

flagd is the reference implementation, and the code starts from flagd's (this repository carries flagd's full history).
Today's flagd becomes the **flagd-full** distribution: same CLI, configuration, ports, endpoints and behaviour.

## Why?

flagd today ships as one binary with every sync provider (file, HTTP, gRPC, Kubernetes, GCS, Azure Blob, S3), every service endpoint and the full OpenTelemetry SDK.

- Its `core` module pulls in roughly 700 transitive dependencies, whatever you actually use.
- Adding a sync provider or an endpoint means changing flagd itself.
- In-process providers embed flagd's evaluator and, until recently, got its tracing spans whether they wanted them or not.
- A vendor that wants OFREP, flag sync, event streams and telemetry for its own flag engine has to build all of it again.

OpenFeature Relay keeps the parts that every relay needs — polling, the store, change events, OFREP with its event stream, flag sync, telemetry, event delivery — shared, and makes everything else a selectable component.

## Concepts

```mermaid
flowchart LR
  src[(Source)] --> sp[Sync provider]
  sp --> cf[Configuration format]
  cf --> st[(Store)]
  st --> ev[Evaluator]
  ev --> se[Service endpoint<br/>OFREP · flag evaluation]
  st --> fs[Service endpoint<br/>flag sync]
  cf -. configuration change .-> bus{{Event bus}}
  se -. evaluation .-> bus
  bus --> sink[Event sink]
```

| Component type | What it does | flagd-full ships |
|----------------|--------------|------------------|
| Sync provider | Reads flag configurations from a kind of source | file, HTTP, gRPC, Kubernetes, GCS, Azure Blob, S3 |
| Configuration format | Validates flag configurations of one format and keeps them in the store as documents | flagd's JSON schema |
| Evaluator | Resolves flags for an evaluation context from its paired format's documents; emits no telemetry | flagd's JsonLogic evaluator |
| Service endpoint | Serves flags to clients over a protocol | flag evaluation (gRPC/Connect), OFREP, flag sync, event collector (off until configured) |
| Middleware | Wraps an endpoint's HTTP handler (auth, CORS, rate limits) | none; configured in flagd's configuration file |
| Telemetry provider | Tracing and metrics for endpoints and middleware | OpenTelemetry |
| Event sink | Delivers configuration change, evaluation and tracking events elsewhere | webhook (off until configured) |

A configuration format and its evaluator can ship together as an **engine module** — that is how vendors ship their engines.
Each format keeps its own documents in the store, so flagd's flag model stays unchanged while a vendor's stays the vendor's.
All terms are defined in the [glossary](docs/glossary.md).

## Distributions

| Distribution | Contents | Purpose |
|--------------|----------|---------|
| **flagd-full** | every component maintained in this repository | today's flagd, unchanged |
| **flagd-sync** | sync providers, flagd's format, flag sync — no evaluator | a configuration proxy: in-process providers get validated flag configurations from one place |
| flagd-minimal, flagd-minimal-otel, flagd-cloud, flagd-kubernetes | subsets | smaller binaries without the SDKs you don't use |
| **vendor distribution** | a vendor's sync provider and engine behind OFREP | e.g. the Flagsmith engine or GO Feature Flag's, serving OpenFeature clients in place of the vendor's edge proxy |
| your own | whatever your manifest lists | custom sources, endpoints, sinks |

## Performance

flagd-minimal against released flagd **v0.19.0**, measured on 2026-12-13 on one laptop (Intel Core Ultra X9 388H, Linux, `performance` power profile) with every server as a native binary, built with go1.27.4.
Method: k6 at fixed arrival rates, identical for every server, with each server pinned to the same 4 P-cores and `GOMAXPROCS=4`, and k6 on separate cores; 2 rounds, each running the servers in the same fixed order (v0.19.0 first), with a warm-up before each 20 s measurement.
Values are the median of the rounds, with the range in brackets; the Δ is flagd-minimal against v0.19.0, in bold where the ranges do not overlap and flagd-minimal is worse.
With two rounds, non-overlapping ranges only mark a difference that held in both rounds; they are not a significance test, and an effect of the fixed order, such as the machine warming up, cannot be ruled out.
Sizes and memory are in MiB.
The rows are from the second run (flagd-minimal from `main` at `8f8744a4`), except the image sizes and the 50,000/s row, which only the first run measured.

| | flagd v0.19.0 | flagd-minimal | Δ |
|---|---|---|---|
| Binary / image size (image: first run) | 115 / 118 MiB | 28.2 / 31.4 MiB | -76% / -73% |
| Ready, 100 flags | 24.8 ms (21.3–28.3) | 14.9 ms (14.6–15.3) | -40% |
| Ready, 10,000 flags | 173 ms (172–174) | 192 ms (184–200) | **+11%** |
| Idle RSS, 100 flags | 64.2 MiB (64.2–64.2) | 24.1 MiB (24.1–24.2) | -62% |
| Idle RSS, 10,000 flags | 133 MiB (132–135) | 97.7 MiB (95.5–99.8) | -27% |
| RSS peak, 20 sync streams on 10,000 flags | 560 MiB (536–583) | 489 MiB (479–500) | -13% |
| RSS peak, mixed run (RPC, OFREP and 100 sync streams) | 126 MiB (124–128) | 73.1 MiB (70.7–75.6) | -42% |
| gRPC `ResolveBoolean` with targeting, 5000/s: p99, server CPU | 0.43 ms (0.43–0.43), 0.84 cores | 0.41 ms (0.41–0.41), 0.76 cores | -3.7%, -9.5% |
| OFREP single, 5000/s: p99, server CPU | 0.48 ms (0.47–0.49), 0.66 cores | 0.39 ms (0.39–0.39), 0.51 cores | -19%, -22% |
| OFREP single, 10,000/s: p50 | 0.087 ms (0.087–0.087) | 0.142 ms (0.142–0.143) | **+63%** |
| OFREP bulk (100 flags) at 10,000/s: achieved | 7,831/s (7,820–7,842), p99 332 ms | 9,990/s (9,990–9,991), p99 4.2 ms | +28% |
| `FetchAllFlags`, 10,000 flags, 10/s: p50 | 22.0 ms (21.8–22.1) | 20.8 ms (20.7–20.9) | -5.5% |
| A change to a 10,000-flag file, from the server seeing it to all 20 sync streams: p50 | 431 ms (431–431) | 407 ms (407–407) | -5.6% |
| Achieved at 50,000/s offered, gRPC with targeting (first run; flagd-minimal's value is a lower bound, see below) | 30,883/s (30,541–31,225) | 37,300/s (37,297–37,302) | +21% |
| _flagd-minimal-wasm (experimental, flagd-evaluator go/v0.3.0): ready, 100 flags_ | 24.8 ms | _1,036 ms (1,027–1,045)_ | **+4080%** |
| _flagd-minimal-wasm: idle RSS, 100 flags (bimodal)_ | 64.2 MiB | _118 MiB (82.1–154)_ | **+84%** |
| _flagd-minimal-wasm: idle RSS, 10,000 flags_ | 133 MiB | _146 MiB (145–146)_ | **+9.2%** |
| _flagd-minimal-wasm: RSS peak, mixed run_ | 126 MiB | _136 MiB (136–136)_ | **+8.0%** |
| _flagd-minimal-wasm: RSS peak, 20 sync streams on 10,000 flags_ | 560 MiB | _591 MiB (585–598)_ | **+5.7%** |

flagd-minimal is slower than v0.19.0 in these places:

- it needs 11% longer to become ready with 10,000 flags (18% in the first run, before #410 and the other changes on `main` since);
- the median of a single OFREP evaluation at 10,000/s is 0.142 ms instead of 0.087 ms, with a lower p99;
- a new sync stream on 10,000 flags got its first payload after 168 ms instead of 136 ms at the median; in the first run the two overlapped (162 ms against 151–197 ms);
- the median of a plain gRPC evaluation at 5000/s is 2% higher, and it used 10% more CPU (0.013 against 0.012 cores) to serve 100 sync streams with a change every 2–3 s.

Everywhere else it was as fast or faster with the same or up to 34% less CPU, used less memory (about half under evaluation load), and sustained more load where v0.19.0 fell behind.
The changes from the first run: flagd-minimal now gets a seen change to a 10,000-flag file to every sync stream 6% faster than v0.19.0 (it was 12% slower), and in the mixed run in 13 ms against 16 ms (it was 15 ms against 12.5 ms); the run now adds a random wait of up to 1 s between changes, so this is not a like-for-like comparison of the two runs.
At 50,000/s offered, k6 itself used 8.8 of its 12 cores against flagd-minimal (7.2 against v0.19.0), while flagd-minimal used 3.4 of its 4 and v0.19.0 3.6: flagd-minimal's ceiling may have been set partly by the load generator, so the +21% is a lower bound on the difference, not a measured ceiling.
flagd-minimal-wasm, the experimental WASM evaluator, takes about 1 s to become ready and uses more memory than v0.19.0 in every scenario (9–141% more when idle).
Its gRPC and single OFREP latency and CPU are within a few percent of flagd-minimal's; OFREP bulk is 13–29% slower at the median with 3–17% more CPU, and at 10,000/s it fell behind (9,731/s achieved, p99 157 ms, against 9,990/s and 4.2 ms).
flagd-evaluator go/v0.3.0 lowered its RSS peak by 4–15% against go/v0.2.0 in the same run in every load scenario but two; idle memory is about the same (-2 to -4%), and its idle RSS with 100 flags is 82 or 154 MiB depending on the round, so no change can be read from it; under 20 sync streams on 10,000 flags its peak was 6% higher, under OFREP bulk at 10,000/s the two overlapped, and it took 2–3.5% longer to become ready.
flagd-evaluator go/v0.4.0 ([#440](https://github.com/open-feature-forking/openfeature-relay/issues/440), one pass against go/v0.3.0) brings flagd-minimal-wasm's idle RSS with 100 flags from 63 to 47.5 MiB and its time to ready from 988 to 747 ms; OFREP bulk used 7–19% more CPU.
Its RSS peak under load is 24–39% lower with 100 flags and 18–22% lower with 10 flags; with 10,000 flags it is 8–9% lower under `FetchAllFlags` and unchanged under 20 sync streams.
With the new setting `validationMode: strict` it becomes ready after 1.1 s, holds 11 MiB more when idle, and the first requests after a change of all 10,000 flags wait 8 s.
The modes are compared on [the WASM evaluator page](docs/relay/flagd-wasm.md#validation-modes-measured), and the full tables are in [`test/perfcheck/results/2026-12-16-flagd-evaluator-0.4.0.md`](test/perfcheck/results/2026-12-16-flagd-evaluator-0.4.0.md).
With `-f file:`, every server polls the flag file once a second (the `fileinfo` trigger), so a change waits up to 1 s before the server sees it; the change times above are therefore taken from the server log line for the change, which leaves that wait out.
No request failed in any run, and no server dropped a request below 10,000/s.
The script is [`test/perfcheck`](test/perfcheck/README.md); the full tables are in [`test/perfcheck/results/2026-12-13-flagd-0.19.0.md`](test/perfcheck/results/2026-12-13-flagd-0.19.0.md) (first run) and [`test/perfcheck/results/2026-12-13-flagd-evaluator-0.3.0.md`](test/perfcheck/results/2026-12-13-flagd-evaluator-0.3.0.md) (second run), and the method and discussion in [#399](https://github.com/open-feature-forking/openfeature-relay/issues/399).

## Status

Proof of concept. The specification is complete enough to build against, and the code follows it: the component types, the runtime, the builder (`relay-builder`) and the standard distributions are on `main`, and flagd-full is built by the builder from its manifest.

| | |
|---|---|
| **Done** | Steps 1 to 11 of the plan, and most of step 12: the component factories and contract tests, the builder and manifest, flagd-full and the standard distributions, event export, a Flagsmith distribution behind OFREP, the reference image and the CI checks. |
| **In progress** | The release of the distributions and component modules ([UC-012](docs/use_cases/UC-012-release-distributions-and-component-modules.md)), and the flagd testbed as a distribution. |
| **Deferred** | Recovering from a snapshot ([UC-016](docs/use_cases/UC-016-recover-from-snapshot.md)). Provider migration (formerly UC-015) is a follow-up after the proof of concept, [#156](https://github.com/open-feature-forking/openfeature-relay/issues/156). |

The full order and what each check verifies are in [Status and roadmap](docs/relay/status.md); each use case's `Status` line in [docs/use_cases/](docs/use_cases/) says where it stands.

## Try it

You need Go (the version in `flagd/go.mod`), `make` and `curl`.

```sh
git clone https://github.com/open-feature-forking/openfeature-relay.git
cd openfeature-relay
git submodule update --init
make workspace-init
make build-flagd
./bin/flagd start --uri file:./config/samples/example_flags.flagd.json
```

Evaluate a flag over flagd's evaluation API (port 8013):

```sh
curl -X POST "http://localhost:8013/flagd.evaluation.v1.Service/ResolveBoolean" \
  -H "Content-Type: application/json" -d '{"flagKey":"myBoolFlag","context":{}}'
```

…or over OFREP (port 8016):

```sh
curl -X POST "http://localhost:8016/ofrep/v1/evaluate/flags/myBoolFlag" \
  -H "Content-Type: application/json" -d '{"context":{}}'
```

Run the tests with `make test`.
On Windows, use WSL for Go and Docker.

## flagd

Everything flagd does, flagd-full does.
flagd's documentation lives in [docs/](docs/flagd/index.md) in this repository and, for released flagd, at [flagd.dev](https://flagd.dev).
flagd itself is developed at [open-feature/flagd](https://github.com/open-feature/flagd) by [its contributors](https://github.com/open-feature/flagd/graphs/contributors); this repository merges upstream regularly.
For production use, use [released flagd](https://flagd.dev/installation/), not this repository.

## How it's built

The specification is the contract, written with the AI Unified Process:
[vision](docs/vision.md), [requirements](docs/requirements.md), [glossary](docs/glossary.md), [use cases](docs/use_cases/) and [research](docs/research/cross-vendor-evaluation.md).

The code is written by AI agents in a fixed loop, with a human approving each plan and able to stop any pull request:

| Role | Does |
|------|------|
| planner | turns a use case into steps, characterization tests and gates |
| opposer | attacks the plan before code is written |
| implementer / mechanic | implements the approved steps, with the gate output |
| reviewer | re-runs the gates and reviews the pull request |

Agent definitions are in [.claude/agents/](.claude/agents/), plans and their reviews in [.claude/plans/](.claude/plans/), the working agreement in [CLAUDE.md](CLAUDE.md).
Every slice lands as a pull request in this repository, and flagd's own gates — unit tests, lint, benchmarks, the test-harness acceptance suites — have to stay green.

## Contributing

Ideas, questions and criticism of the approach are the most useful contribution right now: open an issue.
For code, read [CONTRIBUTING.md](CONTRIBUTING.md); commits need a DCO sign-off.

## License

[Apache License 2.0](LICENSE), as flagd.
