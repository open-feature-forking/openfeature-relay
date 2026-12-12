# Test Case: flagd Flags Through the WASM Evaluator

## Overview

**ID:** TC-010  
**Goal:** The WASM evaluator, created from its factory for the configuration format `flagd`, serves the flags flagd's configuration format keeps in the store with the answers of the JsonLogic evaluator, apart from the listed differences; it prepares each flag once per definition, forgets changed and removed flags, and refuses to run next to the JsonLogic evaluator.  
**Priority:** Low  
**Status:** Draft

## Roles

- Distribution Builder (lists `evaluator/flagd-wasm` in place of `evaluator/flagd`)
- Client (requests flags, played by the tests through the evaluator interface and the typed adapter)

## Preconditions

- The module `evaluator/flagd-wasm` with its dependency `github.com/open-feature/flagd-evaluator/go` v0.2.0.
- The testbed's evaluator suite, read by `test/evaluator-testkit` from the pinned `test-harness`.
- The JsonLogic evaluator's typed characterization golden (`evaluator/flagd/testdata/typed_characterization.golden`).

## Flow

| Step | Name | Description | Test Data | Use Case | Covered by |
|------|------|-------------|-----------|----------|------------|
| 1 | Create from the factory | The factory has the type `flagd-wasm` and the configuration format `flagd`, refuses settings without a store and creates an evaluator that closes idempotently | `NewFactory()` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestFactory` (`evaluator/flagd-wasm`) |
| 2 | Refuse two evaluators for flagd | A router with two evaluators for one configuration format is refused | two routes for `a` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestNewRejectsBadRoutes` (`core/pkg/evaluator/router`) |
| 3 | Pass the evaluator contract | The WASM evaluator passes the evaluator contract with the JsonLogic evaluator's samples: static values, disabled flag, absent default, unknown key, bulk equal to single, flag sets, concurrent resolution | the samples of `contract_test.go` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWASMEvaluatorPassesTheContract` (`evaluator/flagd-wasm`) |
| 4 | Pass the flagd evaluator suite | Every scenario of the testbed's evaluator suite passes against the WASM evaluator | 163 scenarios | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWASMEvaluatorPassesFlagdSuite` (`test/evaluator-testkit`) |
| 5 | Compare with the JsonLogic evaluator | The JsonLogic evaluator's typed characterization runs against the WASM evaluator, and every line that differs from its golden is one the module records in its `testdata/` next to its own golden | the recorded differences: the five calls with a context holding NaN, where the JsonLogic evaluator answers `GENERAL` and the WASM evaluator `INVALID_CONTEXT`, and the fractional flag resolves because the WASM evaluator sends only the context keys the rule reads | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestTypedResolutionCharacterization` (`evaluator/flagd-wasm`) |
| 6 | Prepare once per definition | Repeated evaluations of an unchanged flag prepare it once; sources and flag sets with the same definition share one prepared flag; many flag sets and selectors are served by one evaluator | two sources with the same flag | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestPreparesEachDefinitionOnce`, `TestSourcesShareAPreparedFlag`, `TestServesManyFlagSetsAndSelectors` (`evaluator/flagd-wasm`) |
| 7 | Forget changed and removed flags | After a change of the store's flags, the prepared form of a changed or removed flag is forgotten, and evaluations running while the flags change see no data race | a changed variant, a removed flag | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestForgetsAChangedFlag`, `TestForgetsARemovedFlag`, `TestEvaluatesWhileTheFlagsChange` (`evaluator/flagd-wasm`, `-race`) |
| 8 | Close | Evaluations after Close are `GENERAL` errors | - | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestEvaluationsAfterCloseAreErrors` (`evaluator/flagd-wasm`) |

The `evaluator/flagd-wasm`, `core` and `test/evaluator-testkit` tests run in the `test` job (`make test`) on every pull request.

## Validation

1. **Same answers**: The WASM evaluator passes the evaluator contract and the testbed's evaluator suite, and its typed characterization differs from the JsonLogic evaluator's only in the lines the module records.
2. **Prepared once**: A flag is prepared once per definition and forgotten when no document lists its fingerprint any more.
3. **One evaluator for flagd**: The WASM evaluator never runs next to the JsonLogic evaluator.

## Postconditions

- No state outside the tests' stores; every evaluator the tests create is closed when the test ends.

## Gaps

This test case stays `Draft` until the `test` job of the pull request that adds it is green.
No step builds or starts `flagd-minimal-wasm` or `flagd-testbed-wasm`; the provider test suites (RPC and in-process) against `flagd-testbed-wasm` are not yet run in CI, only manually in #338.
A flag flagd-evaluator cannot prepare (UC-024 A2) has no test of its own: the samples hold no flag that flagd's configuration format accepts and flagd-evaluator rejects.
