# Use Case: Run Provider Test Suites Against the Testbed

## Overview

**Use Case ID:** UC-022  
**Use Case Name:** Run Provider Test Suites Against the Testbed  
**Primary Actor:** Provider Author  
**Secondary Actors:** GitHub Actions, flagd Test Harness  
**Goal:** Run a provider's Gherkin suite against the flagd being released, with the outages the suite controls, without changing the suite.  
**Trigger:** A provider suite starts the testbed through the flagd-testbed compose file  
**Status:** Implemented  

**Requirements:** [FR-056, FR-057, NFR-014, NFR-015](../requirements.md)

## Preconditions

- The testbed image is built from the manifest `distributions/flagd-testbed`.
- The flagd-testbed data (flags, configurations, certificates, compose file and Gherkin features) is the pinned `test-harness`, unmodified.

## Main Success Scenario

1. GitHub Actions starts the compose stack with the testbed image.
2. The control module combines the raw flags in memory and builds the runtime from the testbed configuration `default`, with `flags/allFlags.json` read from the testbed source. When the runtime is ready, the control module renders `allFlags.json` from the in-memory state, writes the selector files next to it, and ports 8013 to 8015 open. Port 8080 of the control API opens only after the `default` configuration has started, as in flagd-testbed, and the suite waits for it.
3. The suite calls `/start` for the configuration `default` in every scenario. The testbed restores the baseline flags. When it is open already it loads them into the running runtime and answers once the store holds them; otherwise it closes the listener gate, resets and reloads the store, and opens the gate when the runtime is ready again.
4. The suite evaluates flags over RPC, in-process sync or the rendered file.
5. The suite calls `/change`. The testbed toggles `changing-flag` in the in-memory state, loads the new version into the store, and renders `allFlags.json` atomically once the store holds it. Then it toggles the metadata change file (`selector-metadata-change-flags.json`: the flag set metadata `version` and `metadata-change-modified-flag`) the same way, renders its copy, and answers. It waits only for the sources the configuration in use reads: under the configuration `metadata`, which reads no `allFlags.json`, only for the metadata change file.
6. The suite calls `/restart?seconds=N`. The testbed answers at once, closes the gate and removes the rendered `allFlags.json`; providers see refused connections, broken streams and a missing file. After N seconds it starts as in step 3, which renders the file again.
7. The providers reconnect and fire their ready events; the suite passes the same scenarios as against the flagd-testbed image.

## Alternative Flows

### A1: Configuration Switch

**Trigger:** The suite calls `/start` with a configuration other than the one in use (step 3)  
**Flow:**

1. The testbed closes the gate and cancels the runtime.
2. The testbed builds a new runtime in the same process from that configuration and runs it; a `/start` with the configuration in use rebuilds nothing and is step 3. The control module stays up with its in-memory state, and a `/start` restores the baseline flags, so no toggle made by `/change` survives the switch.
3. When the runtime is ready, the testbed renders `allFlags.json`, opens the gate and answers `200`.
4. Use case continues at step 4.

### A3: Invalid Seconds

**Trigger:** `/restart` is called with `seconds` that is not a non-negative integer (step 6)  
**Flow:**

1. The testbed answers `400` with the message `'seconds' must be a non-negative integer` and changes nothing.
2. Use case ends.

### A4: Stop

**Trigger:** The suite calls `/stop` instead of `/restart` (step 6)  
**Flow:**

1. The testbed cancels a pending restart, closes the gate and answers `200`.
2. The gate stays closed until the next `/start`.
3. Use case ends.

### A7: Change Times Out

**Trigger:** The store does not hold the changed version within the change timeout of 5 seconds, the store rejects the load, or `/change` follows a switch that failed (step 5)  
**Flow:**

1. The testbed answers with a plain-text `500`.
2. Use case ends.

### A8: Runtime Not Ready in Time

**Trigger:** The runtime is not ready within the start timeout of 10 seconds (step 3, A1)  
**Flow:**

1. The testbed answers `500` with the message `Failed to start flagd: flagd health check timed out`.
2. The gate stays closed.
3. Use case ends.

### A9: Unknown Configuration

**Trigger:** `/start` names a configuration the testbed does not have (step 3)  
**Flow:**

1. The testbed answers at once, within 100 milliseconds, with `400` and the message `Failed to start flagd: unknown configuration "<name>"`, as the TCK control API describes it.
2. Nothing is started or stopped: the gate, the runtime, the flags and a pending restart stay as they were, and the last good configuration stays remembered.
3. Use case ends.

### A10: Default Configuration Does Not Start

**Trigger:** The runtime is not ready within the start timeout for the `default` configuration when the testbed starts (step 2)  
**Flow:**

1. The testbed exits with an error naming `failed to start flagd`; port 8080 never opens and ports 8013 to 8015 stay closed.
2. The suite cannot reach the control API, and its first `/start` fails.
3. Use case ends.

### A11: Reset Fails or Times Out

**Trigger:** The suite calls `/reset`, and the store rejects the baseline flags or a selector file, or does not hold them within the change timeout of 5 seconds (step 5; BR-010)  
**Flow:**

1. The testbed answers `500` with the JSON message `Failed to reset flagd: <reason>`; a timeout says `Flags were not updated in time`.
2. When the store refused the combined flags, the in-memory flags and the selector files keep the change.
3. When the combined flags timed out, the baseline stays the in-memory document, so the next `/change` toggles from it, and no selector file is handed over: the testbed keeps the files the target holds.
4. When a selector file fails after the combined flags were taken in, the testbed keeps for each file what the target holds: the baseline for the files the target took in (a timeout included), the previous file for the one it refused and the ones not handed over.
5. The rendered `allFlags.json` and selector files keep the changed state, because nothing is rendered after a failure.
6. Use case ends.

## Postconditions

### Success Postconditions

- The suite has passed the same scenarios against the testbed as against the flagd-testbed image.
- The runtime still runs; state outside the store (the event bus, the process start time) survives every start with the configuration in use. A configuration switch (A1) builds a new runtime, and only the control module's in-memory state survives it.

### Failure Postconditions

- No source file the testbed was built with (raw flags, selector and metadata flags, configurations) has changed; the rendered `allFlags.json` and the copies of the selector files next to it are the only files the testbed writes.
- A failed start leaves the last good configuration remembered.

## Business Rules

### BR-001: Compatible API

The control API keeps the Launchpad API of the pinned launchpad: endpoints, paths, payload shapes (JSON `{"status","message"}` with a trailing newline), messages and status codes, except the differences below. This is the whole list of differences between the relay testbed and the launchpad (the pinned one and the 4.x beta), and the place that states them; TC-008 links here.

Where the relay testbed follows the TCK control API description (BR-010) and the launchpad does not (flagd-testbed 4.x does not adopt this either; the semantics are relay-owned):

- only the methods of the description are served: `POST` on `/start`, `/stop`, `/restart`, `/change` and `/reset`, `GET` on `/healthz`. Any other method is answered `405` with an `Allow` header and does nothing; the launchpad answers any method on every path. `/healthz` also takes `HEAD`, so the `Allow` header of its `405` reads `GET, HEAD`; `HEAD /healthz` is answered `200` without a body, as the `GET`: the unit and the image tests send it, and the contract test lists it as an exception (`isHeadHealthz`). One interim exception, pending the maintainer's decision: `/start`, `/stop`, `/restart` and `/change` also answer `GET`, because the released Go test harness (the `testframework` of go-sdk-contrib `tests/flagd`, GET on its `main` too) calls them that way and the Go provider suites run against the relay testbed. It is the single switch `acceptLaunchpadGET` of `testbed/control/server.go` and the list `launchpadGET` of the conformance test; `HEAD` and the other methods stay `405` (`Allow: GET, POST` on those four paths); `/reset` follows the description strictly, and `/healthz` adds only `HEAD`;
- an unknown configuration on `/start` is answered `400`, at once and without waiting for a call that holds the control lock, where the launchpad answers `500` after its readiness timeout (A9). `500` stays the answer of a start that did not get ready;
- `/reset` and `/healthz` exist (BR-010); both launchpads answer `404`.

Four quirks of the pinned launchpad are fixed:

- a failed start no longer replaces the remembered configuration;
- an unknown configuration is answered at once (A9) and not after the readiness timeout;
- `/change` rewrites no file; it alters the in-memory state;
- an unknown configuration takes no port down and cancels no pending restart: flagd-testbed stops flagd before it starts the new configuration, so a `/start` with an unknown configuration takes 8013 to 8015 down, and the testbed leaves the gate, the runtime and a pending restart as they were (A9).

One behaviour is taken from later upstream: `/start` restores the baseline flags, so a `/change` does not survive it. It follows flagd-testbed#396 and the TCK control API, and is stricter than the pinned launchpad on a full start, which keeps the changed flags; `/restart` still keeps them.

The 4.x launchpad restores the baseline on a `/start` only when it reuses a running, ready backend of the same configuration with no pending restart, and answers `/start` and `/change` only once the new state is served. Where the relay testbed serves the baseline, the 4.x launchpad keeps the change of an earlier `/change` on a `/start` after `/stop`, on a `/start` of another configuration and on a `/start` during a pending `/restart`; the contract pins these three (TC-008).

One more divergence is deliberate: raw flags without `selector-metadata-change-flags.json` make `/change` toggle `changing-flag` only and answer `200`, where the pinned launchpad answers `500` because it cannot read the file; a testbed for another vendor's flags need not carry it. The data of the pinned test harness always has the file.

Unchanged: `/restart` answers at once and a later call cancels a pending restart; `/stop` cancels a pending restart; the start timeout is 10 seconds and the change timeout 5 seconds.

### BR-002: Outages Close Sockets

Closing the gate closes every listener of the runtime and gives every open connection a plain close, with no application-level goodbye, as when a process is killed; providers see refused connections and broken streams. The control port is outside the gate and stays up.

### BR-003: Cleaned Store per Start

Every start serves the baseline flags and opens the gate only when every source has been accepted. A start on the configuration in use, with the gate open, restores the baseline in place: it loads the baseline into the source and waits until the runtime accepts it, without closing the gate or emptying the store. Any other start (after a stop, a restart or a failed start, or for another configuration) loads the baseline into the source and resets or rebuilds the runtime.

### BR-004: The Runtime Reads No File the Testbed Changes

The combined flags and the selector files reach the runtime through the testbed source, each under the URI of its source; the files of the raw flags are read once, at start. The source files from `test-harness` never change.

### BR-005: Minimal Testbed

The testbed contains only the components a pinned provider suite exercises: the file and testbed sync providers, the flagd configuration format and evaluator, the flag evaluation, deprecated flag evaluation (`service/flag-evaluation-legacy`, which the manifest links and `TestTestbedManifestIsMinimal` requires) and flag sync service endpoints, and its own `cmd`. It has no OFREP service endpoint, event collector, other sync provider or OpenTelemetry (noop telemetry).

### BR-006: Test-Only

No standard distribution contains a testbed module (NFR-015).

### BR-007: Data Stays Upstream's

Flags, configurations, certificates, the compose file and the Gherkin features are unmodified; the one rewrite, of the sources `flags/allFlags.json` and `rawflags/selector-*.json` to the testbed source with their URIs kept, happens when the configuration is loaded.

### BR-008: Reusable Control

The control module knows no flagd type; a target supplies the behaviour (start, stop, load, readiness), so the provider conformance suite or another vendor's testbed can reuse the control module, the API and the contract test unchanged (FR-056).

### BR-009: Rendered Output

`allFlags.json` is rendered from the in-memory state only after the store holds that state. It is byte-identical to what the pinned launchpad writes for the same state, it is written atomically with a temporary file and a rename in its directory, and the runtime never reads it. It is rendered at start, after every `/change`, after every `/reset` and after every start, and removed while a `/restart` keeps the gate closed. A `/change` or a `/reset` during that outage renders it again with the state it now holds, so the file is back before the restart ends, and a call that timed out renders nothing. The selector files are written next to it as the pinned launchpad copies them: with the bytes of the raw flags, and the metadata change file after a `/change` with the bytes the pinned launchpad writes for it. A `/restart` leaves them in place.

### BR-010: The Provider TCK Description Is the Contract

The machine-readable contract of the control API is `specification/assets/provider-tck/openapi/control-api.yaml` of open-feature/spec ("OpenFeature Provider TCK — Backend Control API"), consumed at a pinned release of the Go module that embeds it (`test/testbed/go.mod`); the repository carries no description of its own.
The control API serves every operation of it, the optional ones too: `POST /reset` restores the baseline flags and selector files in the running target without an outage, answers once the baseline is served, and starts no stopped target; `GET /healthz` answers `200 {"status":"ok"}` while the control port is open, during an outage as well.
Both answer the method of the description only (BR-001).
A `/reset` with no runtime to load into, which is the case after a failed switch, answers `200`, renders the baseline, and the baseline is what the next start serves.
The flagd-testbed launchpad serves neither (`404`, which the description allows).

The contract test validates every request and response of the control port, for both images, against the description.
An answer the description lacks (`500` of `/start`, `/stop`, `/change` and `/reset`, `400` of `/restart`; for the launchpad also `500` of `/start` for an unknown configuration) is a listed difference, and the test fails on an answer that is not listed and on a listed one that no source of either image gives any more.
A request with a method the description lacks must get `405` with an `Allow` header from the relay testbed, except `GET` on the four paths of the interim exception (BR-001), which is listed too, as is `HEAD` on `/healthz` (`200`, no body); the launchpad's answer to it is not validated.
Candidates for the description, which says nothing about them: `500` for a failed `/start`, `/stop`, `/change` and `/reset`, `400` for a `seconds` that is no non-negative integer, and `405` for a method it lacks.
A promise of the description that the launchpad does not keep (the answer of `/start` and `/change` before the new flags are served, a `/start` that keeps the changes of `/change`, overlapping calls) is only logged for the launchpad as `DISAGREEMENT (launchpad)`, because the race is not deterministic.
The relay testbed must keep every promise, and the test fails when it does not.
A completeness check compares the paths and statuses that the sources of the testbed and the launchpad route and answer with the description.

## Accepted Test Gaps

This use case is `Implemented`: the main success scenario, every alternative flow and every business rule have an automated test, and both the flagd-testbed image and the relay testbed pass the RPC and in-process suites with the same scenarios in CI (`testbed` job).
TC-008 is `Implemented`: its full run 48970972151 of `build` on `ce94fc52`, which contains #326, is green, and every step names a test that exists and whose package or job passed in it.
These parts are accepted gaps:

- The OFREP service on port 8016 of the upstream flagd-testbed compose file: NFR-014 and BR-005 disagree. Which use case delivers it is the open decision of #314; until it is made, the gap names no owner, which keeps this use case `Implemented` rather than `Tested` ([status](../relay/status.md)); it also keeps NFR-014 ("the same scenarios") from reading `Verified` against a scenario set that leaves OFREP out.
- Fault injection and `/faults`: #194.
- A public `/fetch` call: #195.
- An event sink that records evaluation events for tests to query: #196.
- The suites' `@unixsocket` scenarios run nowhere ([#353](https://github.com/open-feature-forking/openfeature-relay/issues/353)): the Java, Python and JS provider suites exclude the tag, the Go suites' `socket` provider asks the testbed to start the configuration `socket`, which the harness's launchpad does not have (`400`, on the relay testbed too) and which would need a socket shared with the provider's host. This is a permanent gap of the suites (the maintainer's decision of 2026-12-14: the testbed need not serve a socket configuration). The relay's own Unix socket support is proven without the testbed: UC-009 A6 and BR-010, TC-005 step 3a (`TestServeEvaluationAndSyncOnUnixSockets` and its siblings in `test/distributions`). The `@customCert` scenarios (the `ssl` configuration) run on both images in the Go suites (`TestRPC`, `TestInProcess` and the outages run, jobs `testbed` and `testbed-rpc-outages`) and in the Java, Python and JS provider suites. The Java legacy e2e suites, the Java TCK, the Python and JS provider suites run in the non-required nightly job `provider-suites`. The RPC outage scenarios (`@reconnect`, `@events`, `@grace` over RPC) run in the gated `testbed-rpc-outages` job, with `FULL_CI`, on the nightly schedule or from a manual run, not on every pull request.
- The scenarios `@fractional-v1` and `@fractional-v2` stay excluded (tracked in #47).
