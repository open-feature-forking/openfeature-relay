---
description: What works today and what comes next
---

# Status and roadmap

OpenFeature Relay is a proof of concept.
The specification is complete enough to build against, and the code follows it: the component types, the runtime, the builder and the standard distributions exist on `main`.
What runs by default is flagd-full, which is flagd built from this repository by the relay builder.

## Done

Steps 1 to 16 of the proof of concept are done; step 12's release runs as a dry run.
A use case counts as done when its **Status** line reads `Implemented`, or `Tested` once a test case under `docs/test_cases/` covers it.
A use case is `Tested` when a test case covers its main success scenario: every step the relay owns names an automated test there, and every remaining gap is a step that belongs to someone else (the Container Registry, a provider) or to a later use case, and says so with its owner. A use case with a main-scenario step of the relay's own that no test covers, or with a gap that names no owner, stays `Implemented`, and its gap section says which.
A test case is `Draft` while it is written, and `Implemented` once every step of its flow names an automated test that exists and runs in CI, with the steps that are not covered listed under Gaps. A test case whose covering job is red stays `Draft`.

- **Evaluator without telemetry, with a boundary**: the evaluator no longer imports OpenTelemetry, and `depguard` rules and a CI check keep OpenTelemetry, gRPC, ConnectRPC, Kubernetes and cloud SDKs out of its dependencies (FR-040, NFR-005).
- **Configuration format and evaluator as modules**: the configuration format is split out of the evaluator, with document versions ([UC-018](../use_cases/UC-018-develop-configuration-format-extension.md)), and the evaluator and flagd's format are dependency-free modules that an in-process provider can embed ([UC-014](../use_cases/UC-014-embed-evaluator-in-in-process-provider.md)).
- **Component factories**: sync providers ([UC-003](../use_cases/UC-003-develop-sync-provider-extension.md)),
    evaluators ([UC-007](../use_cases/UC-007-develop-evaluator-extension.md)),
    service endpoints ([UC-004](../use_cases/UC-004-develop-service-endpoint-extension.md)),
    middleware ([UC-005](../use_cases/UC-005-develop-middleware-extension.md)), telemetry providers ([UC-006](../use_cases/UC-006-develop-telemetry-provider-extension.md)) and event sinks ([UC-020](../use_cases/UC-020-develop-event-sink-extension.md)), with the event bus and the runtime registry behind them.
- **Contract tests** for every component type ([UC-008](../use_cases/UC-008-run-contract-tests.md)).
- **The builder**: `relay-builder` turns a manifest into the source of a distribution and compiles it ([UC-001](../use_cases/UC-001-build-custom-distribution.md)).
    The `flagd/` module in this repository is what the builder generates from `distributions/flagd-full/manifest.yaml`, and CI checks that it stays so.
- **flagd-full as the builder's output**, with the differential test that runs the pinned flagd release and flagd-full side by side and the list of accepted differences ([UC-009](../use_cases/UC-009-upgrade-to-flagd-full.md)).
- **Standard distributions**: flagd-minimal, flagd-cloud, flagd-kubernetes and flagd-sync, each with a manifest under `distributions/` ([UC-010](../use_cases/UC-010-adopt-standard-distribution.md), [UC-017](../use_cases/UC-017-run-configuration-proxy.md)).
    `flagd components` lists what is compiled into a binary ([UC-011](../use_cases/UC-011-inspect-distribution-components.md)).
- **Event export**: an event sink receives evaluation data, the webhook sink ships in flagd-full, and the event collector endpoint accepts events from providers.
    Operators switch them on in flagd's configuration file ([UC-021](../use_cases/UC-021-export-evaluation-data.md)).
- **A vendor's flags behind OFREP**: the flagsmith distribution evaluates Flagsmith environments with Flagsmith's engine ([UC-019](../use_cases/UC-019-serve-vendor-flags.md), [guide](../guides/serve-flagsmith-flags.md)).
- **The reference image and the CI checks**: a reference Dockerfile builds any distribution into an image ([UC-002](../use_cases/UC-002-package-distribution-as-image.md)), and CI verifies a change against the distributions ([UC-013](../use_cases/UC-013-verify-change-against-distributions.md)).
- **A release dry run**: the release's build steps run in CI without publishing or signing anything ([UC-012](../use_cases/UC-012-release-distributions-and-component-modules.md), part of it).
- **The flagd testbed as a distribution**: the testbed the provider suites run against is built by the relay builder, with a control module, a listener gate and a runtime reset, and CI runs the RPC and in-process suites against it and against the flagd-testbed image ([UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md), [the testbed](testbed.md)).
- **Syncing from an upstream flag sync endpoint**: a `grpc` source opts into the Go flagd provider's gRPC sync features with a `grpc` object: its retry policy, fatal status codes, a stream deadline, keepalive, the selector header and readiness on the first payload; without the object it behaves as before ([UC-023](../use_cases/UC-023-sync-from-an-upstream-flag-sync-endpoint.md), [the settings](grpc-source.md)).
- **Faster CI**: the release dry run in parallel parts, a per-job cache, cancelled superseded runs and a light run for markdown-only changes ([#176](https://github.com/open-feature-forking/openfeature-relay/issues/176)).
- **A load test**: flagd-minimal, built with `-race`, answers every OFREP, RPC and flag sync client from the current flags while they change, and every stream sees every change (NFR-017, [the load test](load-test.md)).
- **The deprecated evaluation services as their own component**: `schema.v1` and `flagd.evaluation.v1` are served by the hosted endpoint [`flag-evaluation-legacy`](flag-evaluation-legacy.md), which the flag evaluation endpoint mounts on its port ([#266](https://github.com/open-feature-forking/openfeature-relay/issues/266), [FR-063](../requirements.md)).
    flagd-full and flagd-testbed list it and stay drop-in replacements.
    The standard distributions without it, the slim `:main` images included, serve only `flagd.evaluation.v2` and OFREP: the paths of the deprecated services answer HTTP 404, which gRPC and ConnectRPC clients report as `Unimplemented`.
    A client of the deprecated flagd-web provider needs flagd-full, a custom manifest that lists the component, or OFREP.
- **An experimental WASM evaluator**: `evaluator/flagd-wasm` evaluates flagd flags with flagd-evaluator, flagd's evaluation core compiled to WebAssembly, in place of the JsonLogic evaluator; flagd's configuration format, the store, selectors and flag sync stay as they are ([UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md), [FR-064](../requirements.md), [the WASM evaluator](flagd-wasm.md)).
    The experimental manifests `flagd-minimal-wasm` and `flagd-testbed-wasm` differ from flagd-minimal and flagd-testbed only in the evaluator; no standard distribution lists it and nothing is released for them.
    Where its answers differ from the JsonLogic evaluator's is listed on [its page](flagd-wasm.md).

## How a change is verified

[UC-013](../use_cases/UC-013-verify-change-against-distributions.md) maps to these checks of the `build` workflow.
The workflow does not run for a change that touches only markdown, `docs/**` or `.claude/**`; the light `docs-check` workflow and `Markdown checks` run for those.
A newer push to a pull request cancels its running build.
`FULL_CI=true` or a manual run of `build` runs every gated job.

| Check | Job | Covers |
|-------|-----|--------|
| linters, dependency rules, module and evaluator boundaries, package coverage, the modules flagd-full links, no `golang.org/x/exp` | `lint` | NFR-004, NFR-005, NFR-012 |
| unit tests of every module with `-race`, the examples, the evaluator testkit, and the standard distributions' bounds and verdicts against flagd-full | `test` (`make test`) | NFR-004, NFR-011, FR-026 |
| the generated command line reference matches the code | `docs-check` | |
| flagd-full built from its manifest by the builder, its components checked, the CLI pins and the flagsmith distribution built | `integration-test` (`make build-flagd-full`, `make build-flagsmith`); the generated-source check runs in `lint` | FR-005, FR-006, FR-027, NFR-008 |
| RPC and in-process Test Harness suites against flagd, with the tag selection pinned to today's flagd | `integration-test` | NFR-007, C-010 |
| allocs/op of the tested commit against the newest commit at least 24 hours older, over three runs; ns/op is not compared | `benchmark`, nightly on `main` or a manual run, not on pull requests | NFR-001 |
| the pinned flagd release and flagd-full side by side | `upgrade-test`, on a pull request that changes a Dockerfile, `distributions/`, `builder/`, `flagd/`, `test/upgrade/` or the build; nightly, with `FULL_CI` and on a manual run | FR-009, NFR-007 |
| the reference Dockerfile's images, as OCI layouts and loaded locally | `image-test`, on a pull request that changes `builder/reference/`, `test/image/`, a Dockerfile or the build; nightly, with `FULL_CI` and on a manual run | NFR-009 |
| the release's build steps without publishing | `release-dry-run`, nightly, with `FULL_CI` or on a manual run, not on a push; a reduced set on a pull request labelled `release-check` (`release-check.yaml`) | FR-030, FR-031 |
| the local Docker build and its Trivy vulnerability scan | `docker-local` on a pull request or push that changes `go.mod`, `go.sum`, a Dockerfile or `build.yaml`; nightly, with `FULL_CI` and on a manual run | NFR-009 |
| 60 s of concurrent OFREP, RPC and flag sync clients against a race build of flagd-minimal while its flags change | `load-smoke`, every build | NFR-017 |
| the same for 10 min with more clients | `load-test`, with `FULL_CI` or a manual run | NFR-017 |

CI builds and tests no FIPS build of a standard or custom distribution; only the image tests build one FIPS image of a test distribution, to check the reference Dockerfile's `FIPS=on` ([Build a FIPS distribution](fips.md), C-009).
Branch protection is not set: the project lead decides which of these checks are required for merging.
NFR-001 is compared against the newest commit at least 24 hours older, not against the upstream commit the work branched from (`compare-allocs.py` would need a mapping of the old package paths to the new ones).

## Next

The proof of concept proceeds one use case at a time.
The table shows the order; the sections above say which rows are done.

| # | Use case | Brings in |
|---|----------|-----------|
| 1 | [UC-018](../use_cases/UC-018-develop-configuration-format-extension.md) | configuration format split out of the evaluator, document versions |
| 2 | [UC-014](../use_cases/UC-014-embed-evaluator-in-in-process-provider.md) | evaluator and flagd configuration format as dependency-free modules |
| 3 | [UC-007](../use_cases/UC-007-develop-evaluator-extension.md) | untyped bulk evaluator, typed adapter, evaluation router, engine modules |
| 4 | [UC-003](../use_cases/UC-003-develop-sync-provider-extension.md) | sync factory, fetching sync providers and the shared poller |
| 5 | [UC-004](../use_cases/UC-004-develop-service-endpoint-extension.md) | service factory, event bus, runtime registry |
| 6 | [UC-005](../use_cases/UC-005-develop-middleware-extension.md), [UC-006](../use_cases/UC-006-develop-telemetry-provider-extension.md), [UC-020](../use_cases/UC-020-develop-event-sink-extension.md) | middleware, telemetry provider and event sink factories |
| 7 | [UC-008](../use_cases/UC-008-run-contract-tests.md) | contract tests for every component type |
| 8 | [UC-001](../use_cases/UC-001-build-custom-distribution.md) | module split, builder CLI and manifest |
| 9 | [UC-009](../use_cases/UC-009-upgrade-to-flagd-full.md) | flagd-full built by the builder, flagd test harness green |
| 10 | [UC-011](../use_cases/UC-011-inspect-distribution-components.md), [UC-010](../use_cases/UC-010-adopt-standard-distribution.md), [UC-017](../use_cases/UC-017-run-configuration-proxy.md), [UC-021](../use_cases/UC-021-export-evaluation-data.md) | components command, standard distributions, flagd-sync, event export |
| 11 | [UC-019](../use_cases/UC-019-serve-vendor-flags.md) | a Flagsmith engine module as the cross-vendor proof |
| 12 | [UC-002](../use_cases/UC-002-package-distribution-as-image.md), [UC-012](../use_cases/UC-012-release-distributions-and-component-modules.md), [UC-013](../use_cases/UC-013-verify-change-against-distributions.md) | image, release, CI verification |
| 13 | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | the flagd testbed as a `relay-builder` distribution |
| 14 | [UC-023](../use_cases/UC-023-sync-from-an-upstream-flag-sync-endpoint.md) | the Go flagd provider's gRPC sync features in `sync/flagd-grpc`, opt-in |
| 15 | [#176](https://github.com/open-feature-forking/openfeature-relay/issues/176) | faster CI: the release dry run in parallel parts on `main` and on demand, a per-job cache, the spec lint in CI, cancelled superseded runs and a markdown-only light run; the per-module test matrix was dropped as slower on full runs |
| 16 | [#183](https://github.com/open-feature-forking/openfeature-relay/issues/183) | a load test that flagd-minimal stays correct under concurrent OFREP, RPC and sync clients |

[UC-016 Recover from Snapshot](../use_cases/UC-016-recover-from-snapshot.md) is deferred to a later release.
Provider migration (formerly UC-015) is a follow-up after the proof of concept, [#156](https://github.com/open-feature-forking/openfeature-relay/issues/156).

Three ideas are written down and not scheduled: [on-demand selectors for sources, with flagd-sync replacing flagd-proxy](https://github.com/open-feature-forking/openfeature-relay/issues/149), [the repository layout after the proof of concept](https://github.com/open-feature-forking/openfeature-relay/issues/111) and [linking evaluations to the sync trace that delivered their configuration](https://github.com/open-feature-forking/openfeature-relay/issues/59).

A use case is done when its main success scenario and every alternative flow have an automated test, its pull request is reviewed and merged, and its **Status** line moves to `Implemented`.
