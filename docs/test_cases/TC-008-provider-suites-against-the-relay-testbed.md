# Test Case: Provider Suites Against the Relay Testbed

## Overview

**ID:** TC-008  
**Goal:** GitHub Actions runs the flagd provider test suites against the relay testbed in place of the flagd-testbed image, drives it through start, change and restart over the control API, and the providers pass the same scenarios as against the flagd-testbed image.  
**Priority:** High  
**Status:** Implemented

## Roles

- GitHub Actions (builds both images and runs the suites)
- Provider test suite (calls the control API and evaluates flags)

## Preconditions

- The `test-harness` submodule is checked out; it provides the flagd-testbed image (`test-harness/flagd/Dockerfile`, built as `testbed-launchpad:local`), the raw flags and the Gherkin suites.
- The relay testbed image is `flagd-testbed:local`, built from `distributions/flagd-testbed/Dockerfile` by `make testbed-relay-image`; run 48970972151 used `flagd-testbed:layout` instead, which `.github/scripts/image-testbed.sh` loads from the registry's `flagd-testbed:main` and CI passes as `TESTBED_RELAY_IMAGE`.
- Docker (or podman, with `CONTAINER_ENGINE=podman`) is available (`testbed` job).
- The contract dials each container by its address. Where the host cannot reach one (rootless podman with pasta), the test falls back to the ports the container publishes on `127.0.0.1`; `TESTBED_REQUIRE_DIRECT=1` turns that fallback into a failure, and the `testbed`, `testbed-grpc-sync` and `testbed-v4-contract` jobs set it so that CI keeps testing the direct path.
  `testbed-control`, the one job of these that runs on pull requests, does not set it, so a pull request run can fall back to the published ports without failing.

## Flow

| Step | Name | Description | Test Data | Use Case | Covered by |
|------|------|-------------|-----------|----------|------------|
| 1 | Start testbed | GitHub Actions starts the relay testbed image as the testbed's compose file does | `flagd-testbed:local` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestTestbedContract` (`test/testbed`, `make testbed-contract-both`); `make testbed-suites` |
| 2 | Build default runtime | The control module combines the raw flags in memory, builds the runtime from the configuration `default`, renders `allFlags.json`, opens ports 8013 to 8015, and only then opens the control port | ports `8013`–`8015`, `8080`, `flags/allFlags.json` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestServeOpensThePortWhenTheDefaultConfigurationIsReady`, `TestCombineSkipsSelectorFilesAndMergesDeeply`, `TestRenderLifecycle`, `TestRawFlagsAreNeverWritten` (`testbed/control`); `TestNewFactoriesServeDefault` (`testbed/source`); contract `control-port-opens-ready` (`test/testbed`) |
| 3 | Verify control API ready | The control port answers once the `default` configuration has started | `8080` | - | contract `control-port-opens-ready` and `api` (`test/testbed`) |
| 4 | Start configuration | The suite calls `/start` for `default`; the testbed restores the baseline flags (in place when the configuration is running and open, otherwise through a closed gate and a reload of the store), opens the gate when ready and answers | `/start`, configuration `default` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestStartRestoresBaselineInPlace`, `TestFullStartServesBaseline`, `TestStartDuringRestartServesBaseline`, `TestSameNameDoesNotRebuild` (`testbed/cmd`); `TestAPITexts` (`testbed/control`); contract `api` (`test/testbed`) |
| 5 | Evaluate flags | The suite evaluates flags over RPC and over in-process sync | Gherkin `@rpc`, `@in-process` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestRPC`, `TestInProcess` (`test/integration`, run by `make testbed-suites` against both images) |
| 6 | Change flag | The suite calls `/change`; the testbed toggles `changing-flag`, loads the new version into the store and then renders `allFlags.json` atomically | `/change`, `changing-flag` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestChangeThroughTrigger`, `TestLoadReturnsAfterAccept` (`testbed/cmd`); `TestRenderIsAtomic`, `TestDocumentIsWhatIsRendered` (`testbed/control`); `TestLoadFetchesNow` (`testbed/source`) |
| 7 | Restart testbed | The suite calls `/restart`; the testbed answers at once, closes the gate, removes the rendered file and starts again after the delay | `/restart?seconds=3` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestRestartAnswersAtOnceAndStartsAfterTheDelay` (`testbed/control`); `TestRestartClosesEveryRuntimePort`, `TestChangeSurvivesRestart` (`testbed/cmd`); contract `outage`, `files`, `change-after-restart` (`test/testbed`) |
| 8 | Verify providers reconnect | The providers reconnect and fire their ready events after the restart | Gherkin `@reconnect`, `@events`, `@grace` | - | in-process: `TestInProcess` (`make testbed-suites`, whose tags keep these scenarios); RPC: `TestRPC` with `TESTBED_RPC_OUTAGES=true` (`make testbed-rpc-outages`, `testbed-rpc-outages` job), see Gaps |
| 9 | Verify same scenarios pass | The suites pass the same scenarios against the relay testbed as against the flagd-testbed image | `launchpad.json`, `relay.json` | - | `.github/scripts/compare-pass-sets.py` in `make testbed-suites` |
| 10 | Reset testbed | The suite calls `/reset`; the testbed restores the baseline flags and selector files without an outage; a failed load answers `500` (UC-022 A11) | `/reset`, `/healthz` | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestResetRestoresTheBaselineWithoutAnOutage`, `TestResetFailureKeepsTheChange`, `TestResetTimeoutKeepsTheBaseline`, `TestResetWithNoRuntimeSucceeds`, `TestHealthzAnswersDuringAnOutage` (`testbed/control`) |
| 11 | Reset selector files | The same `/reset` restores the selector files with the flags; a refused or timed out load keeps for each file what the target holds | `/reset`, selector files | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestResetRestoresTheMetadataChangeFile`, `TestResetCombinedTimeoutKeepsTheSelectorFiles`, `TestResetCombinedRefusalRestoresEverything`, `TestResetSelectorFailureKeepsEachFile` (`testbed/control`) |
| 12 | Refuse what the description lacks | A method the description lacks is answered `405` with an `Allow` header and does nothing; an unknown configuration on `/start` is answered `400` at once, without waiting for a call that holds the control lock (UC-022 BR-001) | `PUT /stop`, `/start` of an unknown configuration | [UC-022](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md) | `TestAPIAnswersTheMethodsOfTheDescription`, `TestUnknownConfigurationDoesNotWaitForTheLock` (`testbed/control`) |

The `testbed/*` modules run in the `test` job (`make test`, through `test-contrib`) on every pull request. On a pull request that touches the testbed's own inputs (`testbed/`, `test/testbed/`, `distributions/flagd-testbed/`, `test-harness`, the `Makefile` or `build.yaml`), the `testbed-control` job runs `make testbed-contract-both`. `make testbed-contract-both` and `make testbed-suites` run in the `testbed` job, which runs only with `FULL_CI`, on the nightly schedule or from a manual run.

`make testbed-contract-v4` runs in the non-required job `testbed-v4-contract`, with `FULL_CI`, on the nightly schedule or from a manual run: the contract against the flagd-testbed 4.x beta image.
Where the 4.x launchpad differs from the relay testbed is listed in [UC-022 BR-001](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md).

## Validation

1. **Same verdicts**: The set of passing scenarios is the same against `flagd-testbed:local` as against `testbed-launchpad:local`.
2. **Same contract**: The launchpad contract of `test/testbed` passes against both images, with the four launchpad quirks fixed on the relay testbed only. Where the relay testbed follows the TCK control API description and the launchpad does not ([UC-022 BR-001](../use_cases/UC-022-run-provider-test-suites-against-the-testbed.md)), the contract asserts each kind's own behaviour (`TESTBED_KIND`); the launchpad assertions are unchanged.
   The one interim exception (UC-022 BR-001) is that the relay testbed also answers `GET` on `/start`, `/stop`, `/restart` and `/change`, and the contract asserts it.

## Postconditions

- The local images `testbed-launchpad:local` and `flagd-testbed:local`; the containers the suites start are removed when the tests end.
- The `go test` output of both runs in `$TESTBED_OUT`, a temporary directory by default.

## Gaps

| Step | Gap |
|------|-----|
| 8 | The RPC provider's reconnect, event and grace scenarios run only in the `testbed-rpc-outages` job, with `FULL_CI`, on the nightly schedule or from a manual run; the `testbed` job excludes them from `TestRPC`. |
| 9 | The Go provider's suites compare the two images in the `testbed` job, the `@customCert` scenarios included. The Java legacy e2e, the Java TCK, Python and JS provider suites compare them in the non-required nightly job `provider-suites` (`.github/scripts/provider-suites.sh`, #353). The `@unixsocket` scenarios run in none of them, a permanent gap; the relay's socket support is tested without the testbed (TC-005 step 3a): see UC-022 Accepted Test Gaps. |
