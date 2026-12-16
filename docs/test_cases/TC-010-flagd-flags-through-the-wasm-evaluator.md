# Test Case: flagd Flags Through the WASM Evaluator

## Overview

**ID:** TC-010  
**Goal:** The WASM evaluator, created from its factory for the configuration format `flagd`, serves the flags flagd's configuration format keeps in the store with the answers of the JsonLogic evaluator, apart from the listed differences; it prepares each flag once per definition, forgets changed and removed flags, and refuses to run next to the JsonLogic evaluator.  
**Priority:** Low  
**Status:** Implemented

## Roles

- Distribution Builder (lists `evaluator/flagd-wasm` in place of `evaluator/flagd`)
- Client (requests flags, played by the tests through the evaluator interface and the typed adapter)

## Preconditions

- The module `evaluator/flagd-wasm` with its dependency `github.com/open-feature/flagd-evaluator/go` v0.4.0.
- The testbed's evaluator suite, read by `test/evaluator-testkit` from the pinned `test-harness`.
- The JsonLogic evaluator's typed characterization golden (`evaluator/flagd/testdata/typed_characterization.golden`).

## Flow

| Step | Name | Description | Test Data | Use Case | Covered by |
|------|------|-------------|-----------|----------|------------|
| 1 | Create from the factory | The factory has the type `flagd-wasm` and the configuration format `flagd`, refuses settings without a store and creates an evaluator that closes idempotently | `NewFactory()` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestFactory` (`evaluator/flagd-wasm`) |
| 2 | Build the distributions | The Builder builds `flagd-minimal-wasm` and `flagd-testbed-wasm`; both link the WASM evaluator and flagd-evaluator, and neither links the JsonLogic engine | the two manifests | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWASMDistributionsLinkTheWASMEvaluator` (`test/distributions`) |
| 3 | Serve OFREP from flagd-minimal-wasm | `flagd-minimal-wasm` starts on a flag file and answers OFREP single and bulk requests with the variant its targeting rule picks, and `FLAG_NOT_FOUND` for a missing flag | a `sem_ver` `^` rule | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestFlagdMinimalWASMServesOFREP` (`test/distributions`) |
| 4 | Refuse two evaluators for flagd | A router with two evaluators for one configuration format is refused | two routes for `a` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestNewRejectsBadRoutes` (`core/pkg/evaluator/router`) |
| 5 | Pass the evaluator contract | The WASM evaluator passes the evaluator contract with the JsonLogic evaluator's samples and two flags whose targeting rule picks a variant other than the default: static values, disabled flag, absent default, unknown key, bulk equal to single, flag sets, concurrent resolution | the samples of `contract_test.go` | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWASMEvaluatorPassesTheContract` (`evaluator/flagd-wasm`) |
| 6 | Pass the flagd evaluator suite | Every scenario of the testbed's evaluator suite passes against the WASM evaluator | 163 scenarios | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWASMEvaluatorPassesFlagdSuite` (`test/evaluator-testkit`) |
| 7 | Compare with the JsonLogic evaluator | The JsonLogic evaluator's typed characterization and a set of probe flags run against both evaluators, and every answer that differs is one the recorded goldens list | the typed characterization: of the five calls with a context holding NaN, four answer `INVALID_CONTEXT` where the JsonLogic evaluator answers `GENERAL`, and the fractional flag resolves because the WASM evaluator sends only the context keys the rule reads; the probes: arithmetic on missing or non-numeric values and `==` between a number and a non-numeric string | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestTypedResolutionCharacterization` (`evaluator/flagd-wasm`), `TestWASMEvaluatorDifferences` (`test/evaluator-testkit`) |
| 8 | Prepare once per definition | Repeated evaluations of an unchanged flag prepare it once; sources with the same definition share one prepared flag; many flag sets and selectors are served by one evaluator | two sources with the same flag | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestPreparesEachDefinitionOnce`, `TestSourcesShareAPreparedFlag`, `TestServesManyFlagSetsAndSelectors` (`evaluator/flagd-wasm`) |
| 9 | Forget changed and removed flags | After a change of the store's flags, the prepared form of a changed or removed flag is forgotten, a compiled form a kept entry shares is not, an evaluation whose view predates the sweep keeps no entry, and evaluations running while the flags change see no data race | a changed variant, a removed flag | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestForgetsAChangedFlag`, `TestForgetsARemovedFlag`, `TestRetainKeepsACompiledFormAKeptEntryShares`, `TestAStaleViewAddsNoEntryAfterTheSweep`, `TestRacingEvaluationsLeaveOnlyLiveEntries`, `TestEvaluatesWhileTheFlagsChange` (`evaluator/flagd-wasm`, `-race`) |
| 10 | A flag that cannot be prepared | A flag the evaluator cannot hand to flagd-evaluator resolves to `PARSE_ERROR`, and the other flags still resolve | a variant JSON cannot encode | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestAFlagThatCannotBePreparedIsAParseError` (`evaluator/flagd-wasm`) |
| 11 | Close | Evaluations after Close are `GENERAL` errors, for a flag prepared before and for one never prepared | - | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestEvaluationsAfterCloseAreGeneralErrors` (`evaluator/flagd-wasm`) |
| 12 | Compilation cache directory | Without `compilationCacheDir` nothing is written; with it a missing directory is created with 0700, the first evaluator writes the compiled module and the second reads it without rewriting it, and a group- or world-writable directory, a file, a symbolic link, a directory of another user, a version subdirectory with mode 0777 or 0770 or behind a link, a cache file with mode 0666 or 0620 or behind a link, a cache file of another user, an unknown setting and a value that is not a path are refused, and a 0750 directory with nothing group-writable in it is accepted; `evaluator-settings` reaches the evaluator and names an evaluator the distribution lists | a temporary directory with modes 0770 and 0707 | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestWithoutTheSettingNothingIsWritten`, `TestCompilationCacheIsCreatedAndReused`, `TestUnsafeCompilationCacheDirectoriesAreRefused`, `TestCompilationCacheDirectoryOfAnotherUserIsRefused`, `TestUnsafeCompilationCacheContentsAreRefused`, `TestGroupReadableCompilationCacheIsAccepted`, `TestCompilationCacheEntryOfAnotherUserIsRefused`, `TestUnknownOrMalformedSettingsAreRefused` (`evaluator/flagd-wasm`), `TestEvaluatorSettings`, `TestInvalidExtensionSettingsStopStartup` (`runtime/cmd`) |
| 13 | Validation mode | Without `validationMode` the evaluator runs in `permissive`; `strict` answers `PARSE_ERROR` for a store record the flagd flag schema rejects (flag metadata holding an object) and resolves the valid flag, `permissive` and `off` resolve both, a rejection in `strict` is logged once (at error level, with the schema errors) for five requests and once more after the flag's definition changed, and any other value (`Strict`, `lenient`, an empty string, a number, a boolean, null) stops startup with an error naming the allowed values | a store record with object-valued flag metadata | [UC-024](../use_cases/UC-024-evaluate-flagd-flags-with-webassembly.md) | `TestValidationModeDefaultsToPermissive`, `TestValidationModeStrictRejectsWhatTheSchemaRejects`, `TestValidationModePermissivePreparesWhatTheSchemaRejects`, `TestValidationModeOffPreparesWhatTheSchemaRejects`, `TestStrictRejectionIsValidatedAndLoggedOncePerDefinition`, `TestInvalidValidationModeStopsStartup` (`evaluator/flagd-wasm`) |

The `evaluator/flagd-wasm`, `core`, `test/distributions` and `test/evaluator-testkit` tests run in the `test` job (`make test`) on every pull request.

## Validation

1. **Same answers**: The WASM evaluator passes the evaluator contract and the testbed's evaluator suite, and its typed characterization differs from the JsonLogic evaluator's only in the lines the module records.
2. **Prepared once**: A flag is prepared once per definition and forgotten when no document lists its fingerprint any more.
3. **One evaluator for flagd**: The WASM evaluator never runs next to the JsonLogic evaluator.

## Postconditions

- No state outside the tests' stores; every evaluator the tests create is closed when the test ends.

## Gaps

`flagd-testbed-wasm` is built but not started by these tests; the provider test suites (RPC and in-process) against its image run manually ([#338](https://github.com/open-feature-forking/openfeature-relay/issues/338)).
Step 10 writes its flag to the store directly: flagd-evaluator's permissive mode prepares every flag flagd's configuration format accepted in the tests.
