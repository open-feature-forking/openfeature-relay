#!/usr/bin/env bash
# Runs the Java flagd provider's suites from a java-sdk-contrib checkout against one flagd-testbed image, to compare the
# image built from distributions/flagd-testbed with ghcr.io/open-feature/flagd-testbed (#307).
#
#   test/testbed/java-dropin.sh <java-sdk-contrib dir> <tck|e2e> <image> <tag> <out dir>
#
# The suites start providers/flagd/test-harness/docker-compose.yaml with Testcontainers, which takes the image from IMAGE
# and VERSION. Compare like with like: the checkout's test-harness submodule must be at the version of the image's data.
# DOCKER_HOST must name an engine that accepts container links: Testcontainers' compose support starts a socat
# ambassador with links, which podman's API refuses ("link is not supported"). docs/relay/testbed.md shows a Docker
# daemon run inside podman for that.
#
# Scenarios run in parallel and an outline's rows are all called "Example #n.m", so the run asks Cucumber for long test
# names, which carry the feature and the scenario.
#
# The out dir receives the surefire reports, the Maven log, summary.txt (one line per test class) and cases.tsv (class,
# scenario, result), which diff across images.
set -euo pipefail

if [ $# -ne 5 ]; then
	sed -n '5p' "$0" >&2
	exit 2
fi
java_dir=$(cd "$1" && pwd)
suite=$2
image=$3
tag=$4
out=$(mkdir -p "$5" && cd "$5" && pwd)

case "$suite" in
tck) mvn_args=(-Ptck,'!codequality' -pl providers/flagd -am test) ;;
e2e) mvn_args=(-Pe2e,e2e-only,'!codequality' -pl providers/flagd -am verify) ;;
*)
	echo "suite must be tck or e2e" >&2
	exit 2
	;;
esac

: "${DOCKER_HOST:?set DOCKER_HOST to the engine the suites start their containers on}"
export TESTCONTAINERS_RYUK_DISABLED=${TESTCONTAINERS_RYUK_DISABLED:-true}

reports="$java_dir/providers/flagd/target/surefire-reports"
rm -rf "$reports"
status=0
(cd "$java_dir" && IMAGE=$image VERSION=$tag ./mvnw -B "${mvn_args[@]}" \
	-Dcucumber.junit-platform.naming-strategy=long) >"$out/maven.log" 2>&1 || status=$?
rm -rf "$out/surefire-reports"
if [ -d "$reports" ]; then
	cp -r "$reports" "$out/surefire-reports"
fi

python3 -I - "$out" <<'EOF'
import glob, os, sys
import xml.etree.ElementTree as ET

out = sys.argv[1]
summary, cases = [], []
for path in sorted(glob.glob(os.path.join(out, "surefire-reports", "TEST-*.xml"))):
    suite = ET.parse(path).getroot()
    name = suite.get("name").rsplit(".", 1)[-1]
    summary.append("%s tests=%s failures=%s errors=%s skipped=%s flakes=%s" % (
        name, suite.get("tests"), suite.get("failures"), suite.get("errors"), suite.get("skipped"),
        suite.get("flakes", "0")))
    for case in suite.iter("testcase"):
        result = "passed"
        for tag in ("failure", "error", "skipped", "flakyFailure", "flakyError"):
            if case.find(tag) is not None:
                result = tag
                break
        cases.append("%s\t%s\t%s" % (name, case.get("name"), result))
with open(os.path.join(out, "summary.txt"), "w") as f:
    f.write("\n".join(summary) + "\n")
with open(os.path.join(out, "cases.tsv"), "w") as f:
    f.write("\n".join(sorted(cases)) + "\n")
print("\n".join(summary) if summary else "no surefire reports, see maven.log")
EOF
echo "maven exit status: $status"
exit "$status"
