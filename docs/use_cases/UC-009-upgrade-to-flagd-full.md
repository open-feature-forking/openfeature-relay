# Use Case: Upgrade to flagd-full

## Overview

**Use Case ID:** UC-009  
**Use Case Name:** Upgrade to flagd-full  
**Primary Actor:** Operator  
**Goal:** Replace a running flagd from before the builder with flagd-full without changing the start command, configuration file, environment variables, ports or image name, and keep the same evaluation results.  
**Trigger:** Operator decides to move a flagd deployment to the first release built as flagd-full  
**Status:** Tested  

**Requirements:** [FR-020, FR-033, FR-034, FR-052, NFR-002, NFR-007, C-003](../requirements.md)

## Preconditions

- Operator runs a flagd from before the builder with a working start command, configuration file and environment variables.
- The flagd-full binary and image of the target release are published (UC-012).

## Main Success Scenario

1. Operator selects the flagd-full release of the same kind as the current deployment: the binary, or the image `ghcr.io/open-feature/flagd` with the new version tag.
2. Operator starts flagd-full with the unchanged start command, configuration file and environment variables.
3. System reads the settings from the command line, the configuration file and the environment variables with the same names and the same order of precedence as before.
4. System recognizes the scheme of every source and starts a sync provider for each one.
5. System merges the flag configurations of all sources so that a later source overrides flag keys of an earlier one.
6. System starts the flag evaluation, OFREP and flag sync service endpoints and the management port on the configured ports.
7. System reports readiness on the management port once every source has delivered a flag configuration that its configuration format accepted, as before; no staleness limit applies unless the Operator configures one.
8. Operator checks with `flagd version --verbose` that the running binary names flagd-full, its manifest version and the target release.
9. Operator sends evaluation requests that the previous deployment answered and receives the same results.
10. Operator retires the previous flagd; the deployment now runs flagd-full with no change to its configuration.

## Alternative Flows

### A1: FIPS Build in Use

**Trigger:** The current deployment runs the FIPS build of flagd (step 1)  
**Flow:**

1. Operator builds a FIPS build of flagd-full with the builder, as [Build a FIPS distribution](../relay/fips.md) shows: the relay's releases publish no FIPS archive and no `-fips` image, unlike today's flagd (C-009). CI does not verify the FIPS build.
2. Use case continues at step 2.

### A2: Source With Unrecognized Scheme

**Trigger:** A source starts with a scheme that no sync provider of flagd-full handles (step 4)  
**Flow:**

1. System refuses to start and names the source and the schemes it accepts.
2. Operator corrects the source, which was equally invalid before the upgrade.
3. Use case continues at step 2.

### A3: Deprecated Setting in Configuration

**Trigger:** The configuration contains a setting that today's flagd accepts only for compatibility, such as a keep-alive setting of the flag sync service endpoint (step 3)  
**Flow:**

1. System accepts the setting and ignores it, exactly as the previous flagd did.
2. Use case continues at step 4.

### A4: Source Not Reachable

**Trigger:** A source does not deliver flag configurations at startup (step 4)  
**Flow:**

1. System keeps retrying the source and reports it as not ready, with the retry and readiness behaviour that the migration notes describe: a failed first fetch or connect no longer exits the process.
2. Operator restores access to the source.
3. Use case continues at step 5.

### A5: Different Behaviour Observed

**Trigger:** An evaluation result, an endpoint, the readiness behaviour or the shape of the traces differs from the previous deployment (step 9)  
**Flow:**

1. Operator rolls back to the previous flagd release with the unchanged configuration.
2. Operator reports the difference to the Maintainers as a compatibility defect.
3. Use case ends.

### A6: Deployment Uses Unix Sockets

**Trigger:** The start command sets `--socket-path`, `--sync-socket-path` (or `FLAGD_SOCKET_PATH`, `FLAGD_SYNC_SOCKET_PATH`), or a source `grpc://unix:///<path>` (step 4)  
**Flow:**

1. System listens for flag evaluation on the first socket and for flag sync on the second, and opens no TCP port for either; the management and OFREP ports stay open.
2. System reads flag sync from an upstream flagd that serves it on a socket through a `grpc://unix:///<path>` source, and takes up a change as it does over TCP.
3. Use case continues at step 7.

## Postconditions

### Success Postconditions

- flagd-full serves every flag of the configured sources on the same ports and endpoints as the previous deployment.
- Every evaluation returns the same result as the previous deployment returned for the same request.
- The start command, configuration file, environment variables and image name are unchanged.

### Failure Postconditions

- The start command, configuration file and environment variables remain usable with the previous flagd release, so a rollback needs no configuration change.
- No source or flag configuration is modified by the attempt.

## Business Rules

### BR-001: Unchanged Operator Surface

flagd-full accepts every CLI flag, short flag, configuration file key and environment variable of the previous release with the same default values, and keeps its ports, endpoints and image name `ghcr.io/open-feature/flagd` (C-003). An Operator never needs to edit a configuration to upgrade.

### BR-002: Same Source Precedence

When several sources define the same flag key, the source given later on the command line or in the sources list overrides the one given earlier, as before the builder.

### BR-003: Same Scheme Coverage

A scheme is the prefix of a source that selects its sync provider and need not be a URI scheme. flagd-full contains a sync provider for every scheme the previous flagd accepted: `file:`, `http://`, `https://`, `grpc://`, `grpcs://`, the custom gRPC name-resolution scheme, `gs://`, `azblob://`, `s3://` and `core.openfeature.dev/`.

### BR-004: Verified Compatibility

A flagd-full release is published only when it passes the flagd test-harness RPC and in-process suites with the previous flagd's tag selection, except that the in-process suite also excludes `@resolve` until the Go provider ships the operator (accepted in #303); a scenario that fails, a step without a definition outside the listed set the testframework cannot match, or a selection below its scenario floor fails the run (NFR-007). A tag in a suite's tag expression that the pinned test-harness does not carry fails the `test` job, so a renamed or removed tag fails at the bump (#346). That set leaves 45 scenarios asserting nothing, an accepted deviation next to `@resolve`.

### BR-005: Startup Time

flagd-full reaches readiness within 10% of the time the previous flagd needs with the same sources, measured over 10 runs (NFR-002).

### BR-006: Same Trace Shape

The flag evaluation and OFREP service endpoints record one evaluation span per evaluation request, a bulk request included, in every distribution with an OpenTelemetry telemetry provider, flagd-full included, so that an Operator's traces keep the shape the previous flagd's evaluator gave them (FR-033).

### BR-007: Release Names

Binary archives follow today's release pattern with the distribution name in the product position: flagd-full keeps `flagd_<version>_<OS>_<arch>`; every other standard distribution is `flagd-<distribution>_<version>_<OS>_<arch>`. flagd-full's image stays `ghcr.io/open-feature/flagd`, the others are `ghcr.io/open-feature/flagd-<distribution>` (UC-012). No FIPS archive or `-fips` image is released (C-009).

### BR-008: No Staleness Limit by Default

flagd-full applies no staleness limit unless the Operator configures one, so readiness behaves as before the upgrade (C-003). With a configured limit, readiness fails while the last contact with a source is older than it (FR-052).

### BR-009: Accepted Differences

The upgrade differential fails on any difference between the pinned flagd release and flagd-full that `test/upgrade/accepted.yaml` does not list, and on a listed observation that no difference matched.
An entry is one of three kinds.
An item of #78 is a behaviour change approved before the drop-in rule; every item of #78 has exactly one entry, and each entry is shown by an observation of a scenario or pinned by a named test.
A known break names the use case that removes it and the sentence of the migration guide that lists it.
An unreleased upstream change names the upstream commit that explains a difference no flagd release has yet, allows exactly the values listed, and fails as unfired once the pin is a release that has the change, which is the signal to remove it.
A difference that fits none of them is a defect, not an accepted change.

The OFREP evaluation span carries the `feature_flag` attributes of upstream change #2106, which is released after flagd v0.19.0 and which this repository carries.
Its entry is an unreleased upstream change, accepted pending the project lead's confirmation: #320 left the decision to the project lead, and none is recorded yet.

### BR-010: Same Socket Behaviour

flagd-full and the standard distributions that serve flag evaluation or flag sync behave on a Unix socket as flagd v0.19.0 does: the socket replaces the endpoint's TCP port, the file is created with the process's umask (`0755` under `022`) and removed at a clean shutdown, a file left by a killed process stops the next start with `bind: address already in use` and exit code 1 (the Operator removes it), and a missing or unwritable directory stops startup with exit code 1. A `grpc://unix:///<path>` source connects to such a socket. A `uds://` source is accepted by both and never connects: flagd v0.19.0 exits with code 1, while flagd-full stays up and not ready, an accepted change of #78 ("A failed first fetch or connect no longer exits flagd"). The wording of the startup error for a listener that cannot be created differs from flagd v0.19.0's, as it does for a busy TCP port; whether to keep it is open for the project lead's decision (#439).

## Delivered by Later Use Cases

This use case is `Tested`: flagd-full is the committed output of the Builder, its binary and image are built from that source with today's names, tags and contents, the upgrade differential shows no difference but the accepted ones, the spans (but for the attributes of an upstream change no release has yet), the startup time and the test-harness suites match, and the migration notes list every accepted change. These parts are delivered by the use cases named here, and are accepted gaps of this one:

| Gap | Delivered by |
|-----|--------------|
| Publishing the release: tagging, pushing the images and archives, signing and the SBOM attestations (the release build steps and their dry run exist) | UC-012 |
| `go install github.com/open-feature/flagd/flagd@<version>`, which needs published component modules without `replace` directives (a known break since UC-014, listed in the migration notes) | UC-012 |
| flagd-proxy words the error for a source file that does not exist differently, because it syncs through this repository's file sync provider (a known break since UC-017, listed in the migration notes) | accepted; owner UC-017 |
| Readiness that fails past a configured staleness limit on a built flagd-full: BR-008 holds, because no limit applies unless the Operator sets one, and the limit is tested on the runtime (`TestReadinessLostWhenStale`, `TestReadinessWithoutStaleAfterIgnoresContact`). FR-052 stays `In Progress` while UC-016 (Deferred) lists it | UC-019 |
