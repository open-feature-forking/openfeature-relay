# Use Case: Adopt Standard Distribution

## Overview

**Use Case ID:** UC-010  
**Use Case Name:** Adopt Standard Distribution  
**Primary Actor:** Operator  
**Goal:** Run the smallest standard distribution that contains every component the deployment uses, without running the builder, so that the deployment carries fewer dependencies and less code.  
**Trigger:** Operator decides to replace flagd-full with a smaller standard distribution for a deployment  
**Status:** Tested  

**Requirements:** [FR-021, FR-022, FR-023, FR-024, FR-034, FR-052, FR-063, NFR-003, NFR-004, NFR-011, C-009](../requirements.md)

## Preconditions

- The standard distributions of the target release are published with their manifests, binaries and images (UC-012).
- Operator has a working start command, configuration file and environment variables for the deployment.

## Main Success Scenario

1. Operator determines the schemes and configuration formats of the deployment's sources, the service endpoints its clients use and the evaluation services they call, whether flagd evaluates flags or only forwards flag configurations to in-process providers, and whether it exports telemetry.
2. Operator compares these needs with the published manifests of flagd-minimal, flagd-minimal-otel, flagd-cloud, flagd-kubernetes, flagd-sync and flagd-full, or with the text or JSON listing of `flagd components` of each (UC-011).
3. Operator selects the smallest standard distribution that covers every need, as a binary or as the image `ghcr.io/open-feature/flagd-<distribution>`.
4. Operator starts the selected distribution with the unchanged start command, configuration file and environment variables.
5. System checks every setting and the scheme of every source against the components compiled into the distribution.
6. System starts a sync provider for each source and the service endpoints the distribution contains.
7. System reports readiness on the management port once every source has delivered a flag configuration that its configuration format accepted and none is stale.
8. Operator checks with `flagd version --verbose` that the running binary names the selected distribution and its manifest version.
9. Operator sends evaluation requests and receives the same results as from flagd-full.
10. Operator keeps the selected distribution for the deployment; it runs with only the components the deployment uses.

## Alternative Flows

### A1: FIPS Build Required

**Trigger:** The deployment must use FIPS 140-3 validated cryptography (step 3)  
**Flow:**

1. Operator builds a FIPS build of the chosen standard distribution with the builder, as [Build a FIPS distribution](../relay/fips.md) shows, and tags its image with the `-fips` suffix: the relay's releases publish no FIPS build (C-009). CI does not verify the FIPS build.
2. Use case continues at step 4.

### A2: Scheme Not in Distribution

**Trigger:** A source uses a scheme for which the distribution contains no sync provider (step 5)  
**Flow:**

1. System refuses to start and names the source, its scheme and the schemes the distribution supports. For a source of the configuration file that names a provider the distribution lacks, it names the provider and the distribution.
2. Operator selects a standard distribution that contains a sync provider for the scheme.
3. Use case continues at step 4.

### A3: Setting for an Absent Component

**Trigger:** The configuration sets a setting of a component the distribution does not contain, such as an OpenTelemetry collector URI in a distribution with the noop telemetry provider (step 5)  
**Flow:**

1. System refuses to start and names each such setting and the component it belongs to.
2. Operator removes the setting or selects a standard distribution that contains the component.
3. Use case continues at step 4.

### A4: No Standard Distribution Fits

**Trigger:** No standard distribution smaller than flagd-full covers every need (step 3)  
**Flow:**

1. Operator either keeps flagd-full or asks a Distribution Builder for a custom distribution (UC-001).
2. Use case ends.

### A5: Configuration Proxy Selected

**Trigger:** The selected distribution is flagd-sync, which contains no evaluator (step 9)  
**Flow:**

1. Operator connects an in-process provider to the flag sync endpoint and confirms that it receives the same flag configurations as from flagd-full; running and operating the configuration proxy is UC-017.
2. Use case continues at step 10.

### A6: Different Behaviour Observed

**Trigger:** An evaluation result or a forwarded flag configuration differs from flagd-full for the same request (step 9)  
**Flow:**

1. Operator returns the deployment to flagd-full with the unchanged configuration.
2. Operator reports the difference to the Maintainers as a defect of the standard distribution.
3. Use case ends.

### A7: Client Uses a Deprecated Evaluation Service

**Trigger:** A client calls `schema.v1` or `flagd.evaluation.v1`, such as the deprecated flagd-web provider or an old release of an RPC provider, and the distribution is not flagd-full (step 9)
**Flow:**

1. System answers HTTP 404 for the paths of those services, which gRPC and ConnectRPC clients report as `Unimplemented`; `flagd.evaluation.v2` and OFREP are unchanged.
2. Operator selects flagd-full or a custom distribution that lists `flag-evaluation-legacy` (UC-001), or moves the client to `flagd.evaluation.v2` or OFREP, the deprecated flagd-web provider to the ofrep-web provider.
3. Use case continues at step 4.

## Postconditions

### Success Postconditions

- The deployment runs a standard distribution that contains a component for every source, setting and service endpoint it uses.
- Every evaluation returns the same result as flagd-full returns for the same request; flagd-sync forwards the same flag configurations as flagd-full's flag sync endpoint.
- The deployment's start command, configuration file and environment variables are unchanged, except for removed settings of components the deployment does not use.

### Failure Postconditions

- A distribution never serves a request while a source scheme or a setting of its configuration has no component in it.
  A source that names a configuration format other than flagd's, and the distribution does not contain, is the one exception: the distribution skips it and serves the other sources (BR-001).
  A source that names no format, or names flagd, in a distribution without flagd's format is not an exception: the distribution stops startup (BR-001).
- The configuration remains usable with flagd-full, so returning to it needs no change.

## Business Rules

### BR-001: Fail on Unavailable Component

A distribution started with a source whose scheme it does not support stops before it serves any request and lists the schemes it supports (FR-022).
A setting of a component the distribution does not contain stops startup the same way, as an invalid component configuration does.
A distribution never skips a source scheme or setting silently.
The one deliberate skip is a source that names a configuration format other than flagd's that the distribution does not contain: the distribution logs an error naming the source and the formats it has, leaves the source out of readiness and serves the other sources (UC-018 BR-011, UC-017 A9).
A source that names no format, or names flagd, in a distribution without flagd's format is not skipped: the distribution stops startup with an error naming the source and the formats it has.

### BR-002: Same Configuration Surface

Every standard distribution, flagd-sync included, accepts flagd-full's CLI flags, configuration file keys and environment variables for the components it contains, with the same names and defaults. A setting of a component it lacks stops startup (BR-001), so a flagd-full command works unchanged only on a distribution that contains every component the command configures.

### BR-003: Telemetry Is a Component

A distribution with the noop telemetry provider contains no observability code and records no traces or metrics (FR-024).

### BR-004: Minimal Distribution Bounds

flagd-minimal is at most 50% of the size of flagd-full for the same OS and architecture (NFR-003), and its binary links no module under `k8s.io`, `cloud.google.com`, `github.com/aws`, `github.com/Azure` or `go.opentelemetry.io/otel/sdk`, and the packages of the distribution import none (NFR-004). What the binary links is what `go version -m` lists, which is what scanners of a release read; the build list of the generated module may hold more, because the modules of the runtime and the sync builder require their tests' dependencies.

### BR-005: Release Names

A standard distribution's image is `ghcr.io/open-feature/flagd-<distribution>` and its binary archives are `flagd-<distribution>_<version>_<OS>_<arch>`; flagd-full keeps `ghcr.io/open-feature/flagd` and `flagd_<version>_<OS>_<arch>` (UC-009 BR-007). No FIPS archive or image of a standard distribution is released; one an Operator builds keeps the crypto boundary of today's FIPS build of flagd (C-009).

### BR-006: Same Evaluation Results

A standard distribution evaluates with the same configuration format and evaluator as flagd-full; for the components it contains it returns the same results as flagd-full.

### BR-007: flagd-sync Is the Configuration Proxy

flagd-sync contains sync providers, a configuration format and the flag sync endpoint but no evaluator, and its binary links no evaluator module and no `github.com/diegoholiveira/jsonlogic` module, and the packages of the distribution import none (NFR-011). It rejects invalid flag configurations the same way flagd-full does (FR-026). Today's flagd-proxy stays a separate program with its own CLI and image and is not affected by adopting a standard distribution.


### BR-008: Deprecated Evaluation Services Only in flagd-full and flagd-testbed

The deprecated evaluation services (`schema.v1`, `flagd.evaluation.v1`) are served by the component `flag-evaluation-legacy`, which flagd-full and flagd-testbed list. flagd-minimal, flagd-minimal-otel, flagd-cloud, flagd-kubernetes and flagd-sync do not (FR-063). The slim distributions serve `flagd.evaluation.v2` and OFREP, and BR-006 holds for the components they contain.

## Delivered by Later Use Cases

This use case is `Tested`: the manifests of flagd-minimal, flagd-minimal-otel, flagd-cloud, flagd-kubernetes and flagd-sync, built by the Builder in CI; the bounds of flagd-minimal and flagd-sync, measured on the binaries and the packages they import (`test/distributions`); the stop at startup for a setting of an absent component and for a scheme the distribution cannot read, both naming what is missing and, with `dist.components_hint` on, pointing to `flagd components`; and the evaluation parity with flagd-full, byte for byte for flagd-sync's flag configurations. These parts are delivered by the use cases named here, and are accepted gaps of this one:

| Gap | Delivered by |
|-----|--------------|
| A1: the FIPS image an Operator builds with the `-fips` tag. The relay's releases publish none; [Build a FIPS distribution](../relay/fips.md) shows how to build one, and CI does not verify it (C-009) | UC-002 |
| BR-005: the image names, the binary archives and the release names of the standard distributions, and their platform matrix (NFR-009) | UC-012 |
