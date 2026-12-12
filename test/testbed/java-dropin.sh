#!/usr/bin/env bash
# Runs the Java flagd provider's suites from a java-sdk-contrib checkout against one flagd-testbed image, to compare the
# image built from distributions/flagd-testbed with ghcr.io/open-feature/flagd-testbed (#307).
#
# The suites start providers/flagd/test-harness/docker-compose.yaml with Testcontainers, which takes the image from IMAGE
# and VERSION. Compare like with like: the checkout's test-harness submodule must be at the version of the image's data.
# The engine is Testcontainers' default (the local Docker socket) unless DOCKER_HOST names another. It must accept
# container links: Testcontainers' compose support starts a socat ambassador with links, which podman's API refuses
# ("link is not supported"). docs/relay/testbed.md shows a Docker daemon run inside podman for that.
#
# Scenarios run in parallel and an outline's rows are all called "Example #n.m", so the run asks Cucumber for long test
# names, which carry the feature and the scenario.
#
# The run deletes providers/flagd/target/surefire-reports in the checkout first, so that no earlier run's reports are
# read. The out dir receives the surefire reports, the Maven log, summary.txt (one line per test class) and cases.tsv
# (class, scenario, result), which diff across images.
#
# Exit status: Maven's when the run is sound, which is non-zero whenever a scenario fails (the e2e suites at a harness
# newer than the provider fail some scenarios on every image); 3 when a test class is missing or ran no scenario; 4 when
# a container did not start. A diff of cases.tsv means something only when neither run exited 3 or 4.
set -euo pipefail

usage="usage: test/testbed/java-dropin.sh <java-sdk-contrib dir> <tck|e2e> <image> <tag> <out dir>"
if [ $# -ne 5 ]; then
	echo "$usage" >&2
	exit 2
fi
java_dir=$(cd "$1" && pwd)
suite=$2
image=$3
tag=$4
out=$(mkdir -p "$5" && cd "$5" && pwd)

case "$suite" in
tck)
	mvn_args=(-Ptck,'!codequality' -pl providers/flagd -am test)
	classes=RpcTest,InProcessTest,FileTest
	;;
e2e)
	mvn_args=(-Pe2e,e2e-only,'!codequality' -pl providers/flagd -am verify)
	classes=RunRpcTest,RunInProcessTest,RunFileTest
	;;
*)
	echo "$usage" >&2
	exit 2
	;;
esac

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

check=0
python3 -I - "$out" "$classes" <<'EOF' || check=$?
import glob, os, re, sys
import xml.etree.ElementTree as ET

out, expected = sys.argv[1], sys.argv[2].split(",")
# what Testcontainers and docker-java report when a compose stack or a container does not come up
start_failure = re.compile(
    r"ContainerLaunchException|Could not start container|Container startup failed"
    r"|Current container state was: CONSTRUCTED|Could not find a valid Docker environment"
    r"|Timed out waiting for container port")

summary, cases, counts, start_failures = [], [], {}, []
for path in sorted(glob.glob(os.path.join(out, "surefire-reports", "TEST-*.xml"))):
    suite = ET.parse(path).getroot()
    name = suite.get("name").rsplit(".", 1)[-1]
    summary.append("%s tests=%s failures=%s errors=%s skipped=%s flakes=%s" % (
        name, suite.get("tests"), suite.get("failures"), suite.get("errors"), suite.get("skipped"),
        suite.get("flakes", "0")))
    counts[name] = 0
    for case in suite.iter("testcase"):
        counts[name] += 1
        result = "passed"
        for tag in ("failure", "error", "skipped", "flakyFailure", "flakyError"):
            element = case.find(tag)
            if element is not None:
                result = tag
                if start_failure.search((element.get("message") or "") + (element.text or "")):
                    start_failures.append("%s: %s" % (name, case.get("name")))
                break
        cases.append("%s\t%s\t%s" % (name, case.get("name"), result))
with open(os.path.join(out, "summary.txt"), "w") as f:
    f.write("".join(line + "\n" for line in summary))
with open(os.path.join(out, "cases.tsv"), "w") as f:
    f.write("".join(line + "\n" for line in sorted(cases)))
print("\n".join(summary) if summary else "no surefire reports, see maven.log")

with open(os.path.join(out, "maven.log"), errors="replace") as f:
    if start_failure.search(f.read()):
        start_failures.append("maven.log")
if start_failures:
    print("a container did not start (%d reports, first %s), see maven.log" % (len(start_failures), start_failures[0]),
          file=sys.stderr)
    sys.exit(4)
empty = [c for c in expected if counts.get(c, 0) == 0]
if empty:
    print("no scenarios from %s, see maven.log" % ", ".join(empty), file=sys.stderr)
    sys.exit(3)
EOF
echo "maven exit status: $status"
if [ "$check" -ne 0 ]; then
	exit "$check"
fi
exit "$status"
