#!/usr/bin/env bash
# Runs one language's flagd provider suites against the upstream flagd-testbed image and against the relay testbed image, and
# fails when the two pass different scenarios (#353). The provider repositories are cloned read-only at the commits below;
# nothing is pushed or posted to them.
#
# usage: provider-suites.sh <java|java-tck|python|js>
#
# java runs the Java provider's legacy e2e suites, java-tck its TCK (RpcTest, InProcessTest, FileTest), both through
# test/testbed/java-dropin.sh.
#
# The relay image is built from this checkout through distributions/flagd-testbed/Dockerfile with the test-harness data of the
# version the provider's own test-harness submodule pins (its version.txt), so that both images carry the same data. The
# checkout's test-harness submodule is moved to that tag for the build and back to its own pin afterwards.
#
# Python and JS hardcode the image name; the script patches that line of the clone so that FLAGD_TESTBED_IMAGE and
# FLAGD_TESTBED_VERSION override it. Java's suites take IMAGE and VERSION already (test/testbed/java-dropin.sh).
#
# Needs a Docker daemon with the compose plugin that the suites' Testcontainers reach (a local daemon in CI; under rootless
# podman a Docker daemon in a container, see docs/relay/testbed.md), CONTAINER_ENGINE (default docker) for the image build
# and pull on that same daemon, git, and the language's toolchain: JDK 17 for Java, uv for Python, node (the clone's
# .nvmrc) and npm for JS. Runs from the root of the repository.
#
# Output in $PROVIDER_SUITES_OUT (default provider-suites-out/<name>): cases-upstream.tsv and cases-relay.tsv, one
# "scenario<TAB>result" line per scenario, and the raw reports. A suite that fails scenarios is compared, not fatal: the
# pass sets decide. A run that produced no report is fatal.
set -euo pipefail

name="${1:-}"
language="${name}"
suite=e2e
if [ "${name}" = java-tck ]; then
  language=java
  suite=tck
fi
engine="${CONTAINER_ENGINE:-docker}"
root="$(pwd)"
out="${PROVIDER_SUITES_OUT:-provider-suites-out/${name}}"
case "${language}" in
  java)
    repo=java-sdk-contrib
    ref=baf68fdb9cd3de4d37f2f0722d2f8fa9ae9593f5
    harness=providers/flagd/test-harness
    ;;
  python)
    repo=python-sdk-contrib
    ref=324af88fcaec77c23207430e1f068d94f36f2d3a
    harness=providers/openfeature-provider-flagd/openfeature/test-harness
    ;;
  js)
    repo=js-sdk-contrib
    ref=adc808ffe0aeefe3e94e529d46faaaa60d616745
    harness=libs/shared/flagd-core/test-harness
    ;;
  *)
    echo "usage: provider-suites.sh <java|java-tck|python|js>" >&2
    exit 2
    ;;
esac
mkdir -p "${out}"
out="$(cd "${out}" && pwd)"
work="$(mktemp -d "${PROVIDER_SUITES_WORK:-${RUNNER_TEMP:-${TMPDIR:-/tmp}}}/provider-suites.XXXXXX")"
trap 'rm -rf "${work}"; git -C "${root}" submodule update --init test-harness >/dev/null 2>&1 || true' EXIT

echo "::group::Clone ${repo} at ${ref}"
git init -q "${work}/src"
git -C "${work}/src" remote add origin "https://github.com/open-feature/${repo}.git"
git -C "${work}/src" fetch -q --depth 1 origin "${ref}"
git -C "${work}/src" checkout -q FETCH_HEAD
case "${language}" in
  java) git -C "${work}/src" submodule update -q --init --depth 1 -- providers/flagd/test-harness ;;
  python) git -C "${work}/src" submodule update -q --init --depth 1 -- providers/openfeature-provider-flagd/openfeature ;;
  js) git -C "${work}/src" submodule update -q --init --depth 1 -- libs/shared/flagd-core ;;
esac
version="$(tr -d '[:space:]' <"${work}/src/${harness}/version.txt")"
echo "the provider's test-harness is ${version}"
echo "::endgroup::"

echo "::group::Build the relay testbed image with the ${version} data"
git -C "${root}" submodule update -q --init --depth 1 test-harness
git -C "${root}/test-harness" fetch -q --depth 1 origin "refs/tags/v${version}:refs/tags/v${version}"
git -C "${root}/test-harness" checkout -q "v${version}"
relay_image="flagd-testbed-relay-suites"
relay_tag="v${version}"
"${engine}" build -f distributions/flagd-testbed/Dockerfile -t "${relay_image}:${relay_tag}" .
git -C "${root}" submodule update -q --init test-harness
upstream_image="ghcr.io/open-feature/flagd-testbed"
"${engine}" pull -q "${upstream_image}:v${version}"
echo "::endgroup::"

# patch NAME FILE OLD NEW: replaces the one exact occurrence of OLD, and fails when there is none
patch() {
  python3 -I - "$1" "$2" "$3" <<'PY'
import sys
path, old, new = sys.argv[1:]
text = open(path, encoding="utf-8").read()
if text.count(old) != 1:
    sys.exit("cannot patch %s: %r occurs %d times" % (path, old, text.count(old)))
open(path, "w", encoding="utf-8").write(text.replace(old, new))
PY
}

case "${language}" in
  python)
    suite_dir="${work}/src/providers/openfeature-provider-flagd"
    patch "${suite_dir}/tests/e2e/flagd_container.py" 'image: str = "ghcr.io/open-feature/flagd-testbed"' \
      'image: str = os.environ.get("FLAGD_TESTBED_IMAGE", "ghcr.io/open-feature/flagd-testbed")'
    patch "${suite_dir}/tests/e2e/flagd_container.py" 'os.environ["VERSION"] = f"v{self._version}"' \
      'os.environ["VERSION"] = os.environ.get("FLAGD_TESTBED_VERSION", f"v{self._version}")'
    ;;
  js)
    suite_dir="${work}/src"
    compose="${work}/src/libs/providers/flagd/src/e2e/tests/flagdComposeContainer.ts"
    patch "${compose}" "imageBase = 'ghcr.io/open-feature/flagd-testbed';" \
      "imageBase = process.env['FLAGD_TESTBED_IMAGE'] ?? 'ghcr.io/open-feature/flagd-testbed';"
    patch "${compose}" 'VERSION: `v${this.version}`,' "VERSION: process.env['FLAGD_TESTBED_VERSION'] ?? \`v\${this.version}\`,"
    patch "${compose}" 'console.log(`Using image: ${FlagdComposeContainer.imageBase}:v${this.version}`);' \
      'console.log(`Using image: ${FlagdComposeContainer.imageBase}`);'
    (cd "${suite_dir}" && npm ci --no-audit --no-fund)
    ;;
  java) suite_dir="${work}/src" ;;
esac

# run SIDE IMAGE TAG: the suites against one image, to cases-SIDE.tsv
run() {
  local side="$1" image="$2" tag="$3" status=0 report
  export TESTCONTAINERS_RYUK_DISABLED="${TESTCONTAINERS_RYUK_DISABLED:-true}"
  echo "::group::${language} suites against ${side} (${image}:${tag})"
  case "${language}" in
    java)
      "${root}/test/testbed/java-dropin.sh" "${suite_dir}" "${suite}" "${image}" "${tag}" "${out}/${side}" || status=$?
      # 0 and 1 are a sound run (1: some scenario failed); 3 a missing class, 4 a container that did not start
      [ "${status}" -le 1 ] || { echo "::error::the ${side} Java run was not sound (exit ${status}), see ${out}/${side}/maven.log"; return 1; }
      cp "${out}/${side}/cases.tsv" "${out}/cases-${side}.tsv"
      ;;
    python)
      report="${out}/${side}-junit.xml"
      (cd "${suite_dir}" && FLAGD_TESTBED_IMAGE="${image}" FLAGD_TESTBED_VERSION="${tag}" \
        uv run --python 3.12 --group dev pytest tests/e2e -q -p no:cacheprovider --junitxml="${report}") || status=$?
      [ -s "${report}" ] || { echo "::error::the ${side} Python run wrote no report (exit ${status})"; return 1; }
      python3 -I "${root}/.github/scripts/compare-provider-results.py" cases junit "${report}" >"${out}/cases-${side}.tsv"
      ;;
    js)
      report="${out}/${side}-jest.json"
      (cd "${suite_dir}" && FLAGD_TESTBED_IMAGE="${image}" FLAGD_TESTBED_VERSION="${tag}" NODE_OPTIONS=--experimental-vm-modules \
        npx nx run providers-flagd:e2e --skip-nx-cache --json --outputFile="${report}") || status=$?
      [ -s "${report}" ] || { echo "::error::the ${side} JS run wrote no report (exit ${status})"; return 1; }
      python3 -I "${root}/.github/scripts/compare-provider-results.py" cases jest "${report}" >"${out}/cases-${side}.tsv"
      ;;
  esac
  echo "the ${side} run exited ${status}; $(grep -c 'passed$' "${out}/cases-${side}.tsv" || true) scenarios passed"
  echo "::endgroup::"
}

run upstream "${upstream_image}" "v${version}"
run relay "${relay_image}" "${relay_tag}"

summary="${GITHUB_STEP_SUMMARY:-/dev/null}"
{
  echo "### ${name} provider suites: scenarios passed on the upstream flagd-testbed ${version} and the relay testbed"
  echo
  echo '```'
} >>"${summary}"
status=0
python3 -I "${root}/.github/scripts/compare-provider-results.py" compare "${out}/cases-upstream.tsv" "${out}/cases-relay.tsv" \
  | tee -a "${summary}" || status=$?
echo '```' >>"${summary}"
exit "${status}"
