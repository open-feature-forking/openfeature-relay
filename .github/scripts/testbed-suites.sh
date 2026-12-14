#!/usr/bin/env bash
# Runs the Gherkin suites of test/integration, TestRPC and TestInProcess, against the upstream launchpad image and the
# relay testbed, and fails when the two pass different scenarios (UC-022 Q14, Q16).
#
# usage: testbed-suites.sh [outages]
#
# With "outages", only TestRPC runs, with the @reconnect, @events and @grace scenarios included.
#
# The images are built by make testbed-launchpad-image and make testbed-relay-image; TESTBED_RELAY_IMAGE names the relay
# testbed image (default flagd-testbed:local). Needs Docker or podman (CONTAINER_ENGINE) and the Go toolchain,
# and runs from the root of the repository. The go test -json output of each image is kept in $TESTBED_OUT (default:
# testbed-out, which CI uploads on a failure); a run that failed prints its failed tests' output and lists them (#190).
set -euo pipefail

mode="${1:-standard}"
out="${TESTBED_OUT:-testbed-out}"
mkdir -p "${out}"

# Scenarios switched on for both images, on top of the tags test/integration excludes (see TESTBED_ENABLE_TAGS there).
# Each is a flagd behaviour the relay testbed serves; one tag is added per change, after a run of both suites with it.
enabled_tags=(@contextEnrichment @customCert @sync-port @sync-payload)
enabled="$(IFS=,; echo "${enabled_tags[*]-}")"

# Scenarios switched off for both images (TESTBED_DISABLE_TAGS): the launchpad image runs upstream flagd v0.19.0, which predates the
# resolve operator, so the @resolve scenarios of TestRPC fail there and pass on the relay testbed, whose flagd has the operator. The
# default run of test/integration, which builds flagd from this checkout, still runs them.
disabled_tags=(@resolve)
disabled="$(IFS=,; echo "${disabled_tags[*]-}")"

run='TestRPC|TestInProcess'
suites=(TestRPC TestInProcess)
env_extra=()
if [ "${mode}" = outages ]; then
  run='TestRPC'
  suites=(TestRPC)
  env_extra=(TESTBED_RPC_OUTAGES=true)
fi

# The @customCert scenarios hand the provider the path ../flagd-testbed/ssl/custom-root-cert.crt, relative to the test
# package (the layout of go-sdk-contrib's own tests), which is test/flagd-testbed here; the link makes it the harness's ssl dir.
cert_link=test/flagd-testbed
[ -e "${cert_link}" ] || { ln -s ../test-harness "${cert_link}"; trap 'rm -f "${cert_link}"' EXIT; }

for side in launchpad relay; do
  case "${side}" in
    launchpad) image=testbed-launchpad:local ;;
    relay) image="${TESTBED_RELAY_IMAGE:-flagd-testbed:local}" ;;
  esac
  # a failing scenario is compared, not fatal here: the suites may fail the same scenarios on both images
  (cd test/integration && env GOWORK=off FLAGD_TESTBED_IMAGE="${image}" TESTBED_ENABLE_TAGS="${enabled}" TESTBED_DISABLE_TAGS="${disabled}" ${env_extra[@]+"${env_extra[@]}"} go test -count=1 -json -timeout 60m -run "^(${run})\$" .) \
    >"${out}/${side}.json" || {
      echo "::notice::the ${side} run reported failures; the pass sets decide"
      echo "::group::Failed tests of the ${side} run"
      python3 .github/scripts/testbed-failures.py "${out}/${side}.json" "${out}/${side}.log" || true
      echo "::endgroup::"
      python3 .github/scripts/test-failures.py --log "${out}/${side}.log" --job "testbed ${mode} ${side}" ${GITHUB_STEP_SUMMARY:+--summary "${GITHUB_STEP_SUMMARY}"} || true
    }
done

python3 .github/scripts/compare-pass-sets.py "${out}/launchpad.json" "${out}/relay.json" "${suites[@]}"
