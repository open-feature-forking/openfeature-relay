# Use Case: Evaluate flagd Flags With WebAssembly

## Overview

**Use Case ID:** UC-024  
**Use Case Name:** Evaluate flagd Flags With WebAssembly  
**Primary Actor:** Distribution Builder  
**Secondary Actors:** none  
**Goal:** Build and run a distribution that evaluates flagd flags with the WASM evaluator in place of the JsonLogic evaluator, so that clients get the answers of flagd-evaluator with everything else of flagd unchanged.  
**Trigger:** Distribution Builder wants to serve flagd flags with flagd-evaluator ([#338](https://github.com/open-feature-forking/openfeature-relay/issues/338))  
**Status:** Implemented  

**Requirements:** [FR-064](../requirements.md)

## Preconditions

- The component module `evaluator/flagd-wasm` (factory type `flagd-wasm`, configuration format `flagd`) is available; it depends on `github.com/open-feature/flagd-evaluator/go`, which runs flagd-evaluator on wazero in pure Go, without cgo.
- The manifest selects flagd's configuration format (`configformat/flagd`).
- The experimental manifests `distributions/flagd-minimal-wasm` and `distributions/flagd-testbed-wasm` are identical to `flagd-minimal` and `flagd-testbed` except for the evaluator module.

## Main Success Scenario

1. Distribution Builder lists `evaluator/flagd-wasm` in place of `evaluator/flagd` in a manifest, or takes `distributions/flagd-minimal-wasm`.
2. Distribution Builder builds the distribution with the builder (UC-001).
3. Operator starts the distribution with flagd sources; System creates the WASM evaluator as the evaluator of the configuration format `flagd`.
4. System validates and keeps each flag configuration with flagd's configuration format, which stores a fingerprint per flag, as it does with the JsonLogic evaluator.
5. A client requests a flag through the flag evaluation or OFREP service endpoint, with a selector or without one.
6. System picks the flag the store returns for the key and selector (the highest-priority source without a selector), answers `FLAG_NOT_FOUND` for a missing flag and `DISABLED` for a disabled one, and hands every other flag to flagd-evaluator (BR-002).
7. The WASM evaluator prepares the flag once per fingerprint and keeps the prepared flag (BR-003); flagd-evaluator picks the variant, the reason and the flag's metadata.
8. System returns the record's value of that variant with the flag-set metadata, mapping types and errors as the JsonLogic evaluator does, and the client gets the answer the JsonLogic evaluator gives wherever the two engines agree (BR-004).
9. Operator stops the distribution; System closes the WASM evaluator.

## Alternative Flows

### A1: Both Evaluators Listed

**Trigger:** The manifest lists `evaluator/flagd` and `evaluator/flagd-wasm` (step 1)  
**Flow:**

1. System refuses to start, because two evaluators resolve the configuration format `flagd` (UC-007 BR-001).
2. Distribution Builder removes one of them from the manifest.
3. Use case continues at step 2.

### A2: Flag flagd-evaluator Cannot Prepare

**Trigger:** flagd-evaluator rejects a flag flagd's configuration format accepted (step 7)  
**Flow:**

1. System logs the flag key and the reason once per definition of the flag, remembering the rejection under its fingerprint until the flag changes, and answers `PARSE_ERROR` for that flag on every request; the other flags of the request are evaluated.
2. Use case continues at step 5.

### A3: Flag Changed or Removed

**Trigger:** A source delivers a flag configuration in which a flag changed or is gone (step 4)  
**Flow:**

1. System keeps the change in the store as before; a changed flag gets a new fingerprint.
2. After the change, the WASM evaluator forgets every prepared flag whose fingerprint no document of the store lists any more, and keeps those that another source or flag set still uses (BR-003).
3. The next request for a changed flag prepares it again; use case continues at step 5.

### A4: Request After Close

**Trigger:** An evaluation reaches the WASM evaluator after it was closed (step 9)  
**Flow:**

1. System answers the evaluation with `GENERAL`.
2. Use case ends.

### A5: Compilation Cache Directory Configured

**Trigger:** Operator sets the WASM evaluator's `compilationCacheDir` under `evaluator-settings.flagd-wasm` in the configuration file (step 3)  
**Flow:**

1. System creates the directory with mode 0700 if it does not exist.
2. System refuses to start, naming the setting and the offending path, if the directory or anything already in it is a symbolic link, is not a directory where one is expected, is writable by its group or by others, or is not owned by the user the distribution runs as (BR-007).
3. System loads the compiled flagd-evaluator module from the directory, or compiles it and writes it there when the directory holds none.
4. Use case continues at step 4.

### A6: Validation Mode Configured

**Trigger:** Operator sets the WASM evaluator's `validationMode` under `evaluator-settings.flagd-wasm` in the configuration file (step 3)  
**Flow:**

1. System refuses to start, naming the setting and the allowed values, if the value is not `strict`, `permissive` or `off`.
2. System starts flagd-evaluator in that validation mode (BR-004); without the setting, in `permissive`.
3. With `strict`, a flag the flagd flag schema rejects is not prepared and resolves as in A2; with `permissive` or `off`, every flag flagd's configuration format accepted is prepared.
4. Use case continues at step 4.

## Postconditions

### Success Postconditions

- The distribution serves flagd flags evaluated by flagd-evaluator through its flag evaluation and OFREP service endpoints, with flagd's configuration format, store, selectors, source priority and flag sync unchanged.
- The WASM evaluator holds a prepared flag only for fingerprints a document of the store lists.

### Failure Postconditions

- A distribution never runs with two evaluators for the configuration format `flagd`.
- A flag flagd-evaluator cannot prepare never changes the answers for the other flags.

## Business Rules

### BR-001: Experimental, One Evaluator for flagd

The WASM evaluator is experimental. It replaces the JsonLogic evaluator in a manifest and is never listed with it (UC-007 BR-001). No standard distribution lists it, the existing distributions do not gain its dependency, and nothing is released for `flagd-minimal-wasm` or `flagd-testbed-wasm`. It is tested like the contrib component modules: not under FIPS 140-3 and not in the benchmark comparison.

### BR-002: The Relay Picks the Flag

flagd's configuration format, the store, selectors, source priority, merging, the bulk rules and flag sync are unchanged. The relay picks the flag (`View.Get` with the selector, or the highest-priority source), answers `FLAG_NOT_FOUND` and disabled flags as the JsonLogic evaluator does, and adds the flag-set metadata. flagd-evaluator receives that one flag and returns variant, reason and flag metadata.

### BR-003: Prepared Once per Definition

The WASM evaluator keeps each prepared flag under the fingerprint flagd's configuration format stores for the flag (the document's `Value`), prepares on a miss, and after every change of the store's flags forgets the prepared flags whose fingerprint no document lists any more. It never forgets a prepared form that an entry still in use shares, so sources and flag sets with the same flag definition share one prepared flag.

### BR-004: Validation and Results Stay flagd's

Validation is flagd's configuration format's: every flag the WASM evaluator sees passed it, whatever the validation mode. flagd-evaluator runs in permissive validation mode unless the setting `validationMode` selects another (A6), so by default the WASM evaluator accepts what flagd accepts. `strict` checks each flag against the flagd flag schema a second time when it is prepared, and `off` never loads flagd-evaluator's validator module; for the prepared flags the evaluator hands over, `permissive` and `off` prepare the same flags. The value is the record's value of the variant flagd-evaluator picks, and the result mapping (`TYPE_MISMATCH`, bulk typing, error messages) is the JsonLogic evaluator's.

### BR-005: Accepted Differences

Where flagd-evaluator answers differently from the JsonLogic evaluator, the difference is listed with its cause in [the WASM evaluator page](../relay/flagd-wasm.md); the module records under `testdata/` every line of its typed characterization that differs from the JsonLogic evaluator's golden, and its test fails on any other. A difference not on that list is a defect.

### BR-006: Closed by the Runtime

The WASM evaluator implements `io.Closer`; the runtime closes it when the distribution stops.

### BR-007: Compilation Cache Is Opt-In

Without `compilationCacheDir` the WASM evaluator compiles flagd-evaluator in memory at every start and writes nothing to disk. With it, the machine code in the directory is executed as it is found, so the directory and everything in it must be writable only by the user the distribution runs as; anything else is refused at startup (A5). The parents of the directory and changes after startup are not checked. The setting is supported on Unix systems only.

## Accepted Test Gaps

This use case is `Implemented`: the pull request that adds it is merged ([#372](https://github.com/open-feature-forking/openfeature-relay/pull/372)). The evaluator stays experimental (BR-001). It moves to `Tested` when the gaps below are accepted with their owners ([#338](https://github.com/open-feature-forking/openfeature-relay/issues/338)).
[TC-010](../test_cases/TC-010-flagd-flags-through-the-wasm-evaluator.md) covers the main success scenario and A1 to A6 with automated tests that run on every pull request.
These parts stay open, each with its owner:

- The provider test suites (RPC and in-process) against `flagd-testbed-wasm` run manually ([#338](https://github.com/open-feature-forking/openfeature-relay/issues/338)) and by the non-required nightly job `testbed-wasm` ([#377](https://github.com/open-feature-forking/openfeature-relay/issues/377)), which builds the image through the testbed Dockerfile and compares the pass sets with the launchpad's.
- A2 is tested with a store record flagd's configuration format cannot produce, because flagd-evaluator's permissive mode prepares every flag the format accepts that the tests tried.
- Performance (endpoint benchmarks, load, resync, memory, binary size) is measured by hand with `test/perfcheck` and reported on [the WASM evaluator page](../relay/flagd-wasm.md) ([#402](https://github.com/open-feature-forking/openfeature-relay/issues/402), [#440](https://github.com/open-feature-forking/openfeature-relay/issues/440)); this use case states no target for it, and no CI job compares it.
