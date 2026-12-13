#!/usr/bin/env bash
# Proves that the release binaries are reproducible (#369): builds the same commit twice, in two directories and at two
# times, and compares the checksum of each linux/amd64 binary. Nothing is pushed or signed.
#
# usage: [REPRO_ITEMS="flagd flagd-proxy"] [REPRO_DISTS="flagd-minimal ..."] [REPRO_GOFLAGS="-trimpath -buildvcs=false"] \
#          release-reproducible-check.sh [version without v] [commit]
#
# Each build is a clean clone of the commit, with the build date the release script derives from the commit (no
# date argument, no SOURCE_DATE_EPOCH). REPRO_GOFLAGS is what the builds run with: the opt-in flags by default, so the
# check does not depend on whether the release script makes them its default. REPRO_DISTS names the standard
# distributions to check (default: all five; empty: none).
#
# When two binaries differ, the build info (`go version -m`) of both is diffed, and diffoscope runs if it is installed.
# Needs cyclonedx-gomod and the Go toolchain on PATH, GNU date, and runs from the root of the repository.
set -euo pipefail

version="${1:-9.9.9}"
commit="${2:-$(git rev-parse HEAD)}"
items="${REPRO_ITEMS-flagd flagd-proxy}"
dists="${REPRO_DISTS-flagd-minimal flagd-minimal-otel flagd-cloud flagd-kubernetes flagd-sync}"
goflags="${REPRO_GOFLAGS-"-trimpath -buildvcs=false"}"
summary="${GITHUB_STEP_SUMMARY:-/dev/null}"
root="$(pwd)"
work="$(mktemp -d "${TMPDIR:-/tmp}/repro.XXXXXX")"
trap 'rm -rf "${work}"' EXIT

failures=0
note() { echo "$*" | tee -a "${summary}"; }
fail() { echo "::error::$*"; echo "- FAILED: $*" >>"${summary}"; failures=$((failures + 1)); }

# the two builds: different directory names, different depth, different time
dir_a="${work}/a/src"
dir_b="${work}/b/deeper/than/a/src"
mkdir -p "${work}/a" "${work}/b/deeper/than/a"
# clones, not worktrees: the Builder reads the repository with a library that does not follow a worktree's .git file
for d in "${dir_a}" "${dir_b}"; do
  git clone -q --no-hardlinks --no-checkout "${root}" "${d}"
  git -C "${d}" checkout -q --detach "${commit}"
done
# the files of the second checkout are older and the clock is later: nothing in the binary may depend on either
find "${dir_b}" -path "${dir_b}/.git" -prune -o -type f -exec touch -d '2001-02-03 04:05:06' {} +

# build <source directory> <output directory>: the binaries of every checked item and distribution
build() {
  local dir="$1" out="$2" item d
  mkdir -p "${out}"
  (
    cd "${dir}"
    export GOFLAGS="${goflags}"
    unset SOURCE_DATE_EPOCH
    for item in ${items}; do
      RELEASE_PLATFORMS=linux/amd64 .github/scripts/release-build.sh "${item}" "${version}" "${commit}" "" "${out}/${item}" >/dev/null
    done
    for d in ${dists}; do
      [ -s "${out}/relay-builder" ] || (cd builder && GOWORK=off go build -o "${out}/relay-builder" ./cmd/relay-builder)
      GOWORK=off "${out}/relay-builder" --manifest "distributions/${d}/manifest.yaml" --skip-compile >/dev/null
      RELEASE_PLATFORMS=linux/amd64 .github/scripts/release-build.sh "${d}" "${version}" "${commit}" "" "${out}/${d}" "distributions/${d}/build" >/dev/null
    done
  )
}

note ""
note "#### Reproducible builds (commit ${commit}, GOFLAGS='${goflags}')"
build "${dir_a}" "${work}/a/out"
sleep 2
build "${dir_b}" "${work}/b/out"

for name in ${items} ${dists}; do
  bin="${name}/${name}_linux_x86_64"
  a="${work}/a/out/${bin}"
  b="${work}/b/out/${bin}"
  sum_a="$(sha256sum "${a}" | cut -d' ' -f1)"
  sum_b="$(sha256sum "${b}" | cut -d' ' -f1)"
  if [ "${sum_a}" = "${sum_b}" ]; then
    note "- ok: ${name}: the binaries of both builds are identical (sha256 ${sum_a})"
  else
    fail "${name}: the binaries differ (sha256 ${sum_a} and ${sum_b})"
    diff <(go version -m "${a}") <(go version -m "${b}") || true
    if command -v diffoscope >/dev/null; then diffoscope --text - "${a}" "${b}" | head -100 || true; fi
  fi
done

if [ "${failures}" -gt 0 ]; then note "${failures} check(s) failed."; exit 1; fi
