#!/usr/bin/env bash
# Performance checkup: flagd-minimal built from this checkout against the latest released flagd (#399).
#
# Both servers run as native binaries with the same flag files, the same CPU pinning and GOMAXPROCS, under the same k6
# load at fixed arrival rates (k6/perf.js). Rounds are interleaved: released, minimal, released, minimal, ...
#
#   test/perfcheck/run.sh            the full run (ROUNDS rounds, WARMUP + DURATION seconds per measurement)
#   test/perfcheck/run.sh --smoke    one round, 2 s warm-up, 10 s per measurement, no images: proves the script works
#
# Everything is kept under OUT (default ~/.cache/relay-perfcheck/<UTC time>): env.txt, results.jsonl, the k6 summaries
# and console logs, the server logs and summary.md. Downloads are cached in ~/.cache/relay-perfcheck/dl.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
HERE="$ROOT/test/perfcheck"
SMOKE=0
[[ "${1:-}" == "--smoke" ]] && SMOKE=1

FLAGD_VERSION=${FLAGD_VERSION:-0.19.0}
K6_VERSION=${K6_VERSION:-2.3.0}
# The sha256 of the flagd release archive; for another FLAGD_VERSION the digest GitHub publishes for the asset.
FLAGD_SHA256=${FLAGD_SHA256:-$([[ $FLAGD_VERSION == 0.19.0 ]] && echo 63a8a6c7adcb026b76e11f76fdd5c2b9bae74a4df30cbee81c82dac02061df8c)}
ROUNDS=${ROUNDS:-3}
WARMUP=${WARMUP:-10}
DURATION=${DURATION:-20}
IMAGES=${IMAGES:-1}
# The servers, in the order of each round. minimal-wasm (flagd-minimal-wasm, the experimental WASM evaluator, FR-064)
# is opt-in: IMPLS="released minimal minimal-wasm".
IMPLS=${IMPLS:-"released minimal"}
# The server the summary compares every other one with.
BASE=${BASE:-released}
# PREBUILT="impl=path ..." runs the binary at path as impl instead of building flagd-impl from this checkout, and
# SERVER_CONFIG="impl=path ..." starts impl with --config path: one binary can run as several impls, each with its own
# configuration file.
PREBUILT=${PREBUILT:-}
SERVER_CONFIG=${SERVER_CONFIG:-}
# RESYNC=1 adds, after the streams of eval-100 and sync-10000, RESYNC_CHANGES changes of every flag (resync-full) and of
# one flag (resync-incremental), each timed until OFREP bulk evaluation serves it, and the RSS after them.
RESYNC=${RESYNC:-0}
RESYNC_CHANGES=${RESYNC_CHANGES:-10}
if ((SMOKE)); then ROUNDS=1 WARMUP=2 DURATION=10 IMAGES=0; fi

# CPU layout of the machine this was written for (lscpu -e): 0-3 P-cores, 4-11 E-cores, 12-15 LP-E cores. The server
# gets the P-cores, k6 and the helpers the E-cores; the LP-E cores are left to the rest of the system.
SERVER_CPUS=${SERVER_CPUS:-0-3}
SERVER_PROCS=${SERVER_PROCS:-4}
LOADGEN_CPUS=${LOADGEN_CPUS:-4-11}
LOADGEN_PROCS=${LOADGEN_PROCS:-8}

# Fixed arrival rates (requests per second), the same for every server, chosen from a smoke run so that released
# flagd sustains them too: it fell behind at Connect 10000/s, OFREP bulk 2000/s and FetchAllFlags of 10,000 flags 50/s.
# The 10000/s rates of RPC, OFREP and FetchAllFlags of 10 flags are the exception: an overload point, where falling behind is the finding.
# Every rate is one measurement per round. ONLY (a regular expression) limits the run to the matching measurements.
RATES_RPC=${RATES_RPC:-"1000 2500 5000 10000"}
RATES_CONNECT=${RATES_CONNECT:-"1000 2500 5000"}
RATES_OFREP=${RATES_OFREP:-"1000 2500 5000 10000"}
RATES_OFREP_BULK=${RATES_OFREP_BULK:-"200 500 1000 10000"}
RATES_FETCH_SMALL=${RATES_FETCH_SMALL:-"500 1000 2000 10000"}
RATES_FETCH_LARGE=${RATES_FETCH_LARGE:-"5 10 20"}
STREAMS=${STREAMS:-100}
STREAMS_LARGE=${STREAMS_LARGE:-20}
CHANGE_EVERY=${CHANGE_EVERY:-2s}
# A random extra wait of up to the file source's 1 s poll interval, so the changes do not keep one phase to the poll.
CHANGE_JITTER=${CHANGE_JITTER:-1s}
MIXED_RPC_RATE=${MIXED_RPC_RATE:-2000}
MIXED_OFREP_RATE=${MIXED_OFREP_RATE:-2000}
VUS=${VUS:-100}

CACHE=${CACHE:-$HOME/.cache/relay-perfcheck}
OUT=${OUT:-$CACHE/$(date -u +%Y%m%dT%H%M%SZ)$( ((SMOKE)) && echo -smoke)}
DL="$CACHE/dl"
mkdir -p "$OUT"/{bin,flags,k6,logs} "$DL"
RESULTS="$OUT/results.jsonl"
: >"$RESULTS"
export GOTMPDIR=${GOTMPDIR:-$CACHE/gotmp}
mkdir -p "$GOTMPDIR"

log() { printf '%s %s\n' "$(date -u +%T)" "$*" >&2; }

# --- tools and binaries -----------------------------------------------------------------------------------------------

# fetch url file [sha256]: downloads url to file. With a sha256, a cached file is used only if it matches, and a
# download that does not match is an error.
fetch() {
  if [[ -s "$2" ]] && { [[ -z ${3:-} ]] || sha_ok "$2" "$3"; }; then return 0; fi
  rm -f "$2"
  curl -fsSL --retry 3 -o "$2.part" "$1"
  mv "$2.part" "$2"
  [[ -z ${3:-} ]] || sha_ok "$2" "$3" || { log "sha256 of $2 is not $3"; rm -f "$2"; return 1; }
}

sha_ok() { [[ $(sha256sum "$1" | cut -d' ' -f1) == "$2" ]]; }

# flagd_sha256 tgz: the expected sha256 of the release archive: FLAGD_SHA256 if set, else the digest GitHub publishes
# for the release asset.
flagd_sha256() {
  if [[ -n $FLAGD_SHA256 ]]; then echo "$FLAGD_SHA256"; return; fi
  curl -fsSL --retry 3 "https://api.github.com/repos/open-feature/flagd/releases/tags/flagd/v$FLAGD_VERSION" |
    jq -er --arg n "$1" '.assets[] | select(.name == $n) | .digest | select(startswith("sha256:")) | ltrimstr("sha256:")'
}

prepare() {
  log "building perfcheck"
  (cd "$HERE" && GOWORK=off go build -o "$OUT/bin/perfcheck" .)
  PC="$OUT/bin/perfcheck"

  local impl
  for impl in $IMPLS; do
    [[ $impl == released ]] && continue
    if [[ -n $(lookup "$PREBUILT" "$impl") ]]; then
      mkdir -p "$OUT/bin/$impl"
      cp "$(lookup "$PREBUILT" "$impl")" "$OUT/bin/$impl/flagd"
      continue
    fi
    log "building flagd-$impl from $(git -C "$ROOT" rev-parse --short HEAD)"
    (cd "$ROOT/builder" && GOWORK=off CGO_ENABLED=0 go run ./cmd/relay-builder \
      --manifest "$ROOT/distributions/flagd-$impl/manifest.yaml" --output "$OUT/bin/$impl" >>"$OUT/logs/build.log" 2>&1)
  done

  log "fetching flagd v$FLAGD_VERSION"
  local tgz="flagd_${FLAGD_VERSION}_Linux_x86_64.tar.gz"
  local sha
  sha=$(flagd_sha256 "$tgz") || { log "no sha256 for $tgz: set FLAGD_SHA256"; return 1; }
  fetch "https://github.com/open-feature/flagd/releases/download/flagd%2Fv${FLAGD_VERSION}/$tgz" "$DL/$tgz" "$sha"
  mkdir -p "$OUT/bin/released"
  tar -xzf "$DL/$tgz" -C "$OUT/bin/released" ./flagd_linux_x86_64
  RELEASED="$OUT/bin/released/flagd_linux_x86_64"

  log "fetching k6 v$K6_VERSION"
  local k6tgz="k6-v${K6_VERSION}-linux-amd64.tar.gz" sums="k6-v${K6_VERSION}-checksums.txt"
  rm -f "$DL/$sums"
  fetch "https://github.com/grafana/k6/releases/download/v${K6_VERSION}/$sums" "$DL/$sums"
  fetch "https://github.com/grafana/k6/releases/download/v${K6_VERSION}/$k6tgz" "$DL/$k6tgz" \
    "$(awk -v f="$k6tgz" '$2 == f {print $1}' "$DL/$sums")"
  tar -xzf "$DL/$k6tgz" -C "$OUT/bin" --strip-components=1 "k6-v${K6_VERSION}-linux-amd64/k6"
  K6="$OUT/bin/k6"

  "$PC" flags -n 100 -out "$OUT/flags/eval-100.json"
  "$PC" flags -n 10 -out "$OUT/flags/sync-10.json"
  "$PC" flags -n 10000 -out "$OUT/flags/sync-10000.json"
  "$PC" protoset -out "$OUT/flags/flagd.protoset"
}

record_env() {
  {
    echo "date: $(date -u +%FT%TZ)"
    echo "mode: $( ((SMOKE)) && echo smoke || echo full) rounds=$ROUNDS warmup=${WARMUP}s duration=${DURATION}s"
    echo "host: $(uname -srm)"
    echo "cpu: $(lscpu | sed -n 's/^Model name: *//p')"
    echo "power profile: $(powerprofilesctl get 2>/dev/null || echo unknown)"
    echo "loadavg at start: $(cat /proc/loadavg)"
    echo "server: taskset -c $SERVER_CPUS, GOMAXPROCS=$SERVER_PROCS"
    echo "k6 and helpers: taskset -c $LOADGEN_CPUS, GOMAXPROCS=$LOADGEN_PROCS"
    echo "go: $(go version)"
    echo "relay checkout: $(git -C "$ROOT" rev-parse HEAD) (origin/main $(git -C "$ROOT" rev-parse origin/main 2>/dev/null || echo unknown))"
    for impl in $IMPLS; do
      [[ $impl == released ]] || echo "flagd-$impl: $(sha256sum "$(binary "$impl")" | cut -d' ' -f1) $(stat -c %s "$(binary "$impl")") bytes"
    done
    echo "released flagd: v$FLAGD_VERSION archive sha256 $(sha256sum "$DL/flagd_${FLAGD_VERSION}_Linux_x86_64.tar.gz" | cut -d' ' -f1)"
    echo "released flagd binary: $(sha256sum "$RELEASED" | cut -d' ' -f1) $(stat -c %s "$RELEASED") bytes"
    [[ -n $PREBUILT ]] && echo "prebuilt: $PREBUILT"
    [[ -n $SERVER_CONFIG ]] && echo "server config: $SERVER_CONFIG"
    ((RESYNC)) && echo "resync: $RESYNC_CHANGES changes per measurement"
    echo "k6: $("$K6" version | head -n1), archive sha256 $(sha256sum "$DL/k6-v${K6_VERSION}-linux-amd64.tar.gz" | cut -d' ' -f1)"
    echo "rates: rpc=[$RATES_RPC] connect=[$RATES_CONNECT] ofrep=[$RATES_OFREP] ofrep-bulk=[$RATES_OFREP_BULK] fetch-10=[$RATES_FETCH_SMALL] fetch-10000=[$RATES_FETCH_LARGE]"
    echo "streams: $STREAMS (10 and 100 flags), $STREAMS_LARGE (10000 flags), a change every $CHANGE_EVERY plus up to $CHANGE_JITTER; mixed: rpc $MIXED_RPC_RATE/s, ofrep $MIXED_OFREP_RATE/s, $STREAMS streams"
    echo
    lscpu -e
  } >"$OUT/env.txt"
  for impl in $IMPLS; do
    emit "{\"scenario\":\"size\",\"impl\":\"$impl\",\"round\":0,\"metrics\":{\"binary_bytes\":$(stat -c %s "$(binary "$impl")")}}"
  done
}

emit() { echo "$1" >>"$RESULTS"; }

# lookup "k=v k=v" k: the value of k, or nothing.
lookup() {
  local kv
  for kv in $1; do [[ ${kv%%=*} == "$2" ]] && { echo "${kv#*=}"; return; }; done
  return 0
}

# Image sizes are not load sensitive: measured once, outside the rounds. The tag is unique to this issue.
images() {
  ((IMAGES)) || return 0
  log "image sizes"
  local rel="ghcr.io/open-feature/flagd:v$FLAGD_VERSION" impl tag
  podman pull -q "$rel" >>"$OUT/logs/build.log" 2>&1
  emit "{\"scenario\":\"size\",\"impl\":\"released\",\"round\":0,\"metrics\":{\"image_bytes\":$(podman image inspect --format '{{.Size}}' "$rel")}}"
  for impl in $IMPLS; do
    [[ $impl == released || -n $(lookup "$PREBUILT" "$impl") ]] && continue
    tag=localhost/relay-399-flagd-$impl:perfcheck
    (cd "$ROOT/builder" && GOWORK=off go run ./cmd/relay-builder \
      --manifest "$ROOT/distributions/flagd-$impl/manifest.yaml" >>"$OUT/logs/build.log" 2>&1)
    podman build -q -f "$ROOT/builder/reference/Dockerfile" --build-arg DIST_PATH="distributions/flagd-$impl/build" \
      --build-arg VERSION=0.0.0 --build-arg COMMIT="$(git -C "$ROOT" rev-parse --short HEAD)" --build-arg DATE=perfcheck \
      -t "$tag" "$ROOT" >>"$OUT/logs/build.log" 2>&1
    emit "{\"scenario\":\"size\",\"impl\":\"$impl\",\"round\":0,\"metrics\":{\"image_bytes\":$(podman image inspect --format '{{.Size}}' "$tag")}}"
    podman rmi -f "$tag" >/dev/null 2>&1 || true
  done
}

# --- servers ----------------------------------------------------------------------------------------------------------

free_ports() {
  local base
  for base in $(seq 19410 10 19590); do
    if ! ss -ltnH | awk '{print $4}' | grep -qE ":($base|$((base + 1))|$((base + 2))|$((base + 3)))\$"; then
      EVAL_PORT=$base MGMT_PORT=$((base + 1)) SYNC_PORT=$((base + 2)) OFREP_PORT=$((base + 3))
      return 0
    fi
  done
  log "no four free ports between 19410 and 19593"
  return 1
}

binary() { if [[ $1 == released ]]; then echo "$RELEASED"; else echo "$OUT/bin/$1/flagd"; fi; }

SERVER_PID= SERVER_LOG=
start_server() { # impl flagfile round label
  local bin
  bin=$(binary "$1")
  until free_ports; do sleep 5; done
  local t0 config=()
  [[ -n $(lookup "$SERVER_CONFIG" "$1") ]] && config=(--config "$(lookup "$SERVER_CONFIG" "$1")")
  t0=$(date +%s%N)
  GOMAXPROCS=$SERVER_PROCS taskset -c "$SERVER_CPUS" "$bin" start "${config[@]}" -f "file:$2" \
    -p "$EVAL_PORT" -m "$MGMT_PORT" -g "$SYNC_PORT" -r "$OFREP_PORT" >"$OUT/logs/server-$3-$1-$4.log" 2>&1 &
  SERVER_PID=$!
  local ready
  SERVER_LOG="$OUT/logs/server-$3-$1-$4.log"
  ready=$(run_lg "$PC" ready -url "http://127.0.0.1:$MGMT_PORT/readyz" -since "$t0" | jq .ready_ms)
  sleep 2
  local idle
  idle=$(awk '/^VmRSS:/ {print $2}' "/proc/$SERVER_PID/status")
  emit "{\"scenario\":\"startup/$4\",\"impl\":\"$1\",\"round\":$3,\"metrics\":{\"ready_ms\":$ready,\"idle_rss_kb\":$idle}}"
}

stop_server() {
  kill -TERM "$SERVER_PID" 2>/dev/null || true
  wait "$SERVER_PID" 2>/dev/null || true
  SERVER_PID=
}
trap 'stop_server' EXIT

run_lg() { GOMAXPROCS=$LOADGEN_PROCS taskset -c "$LOADGEN_CPUS" "$@"; }

# --- measurements -----------------------------------------------------------------------------------------------------

# measure impl round name flagfile [ENV=VALUE...]: one k6 run with the server sampler, and with the changer when the
# run holds streams. Writes one line to results.jsonl.
measure() {
  local impl=$1 round=$2 name=$3 file=$4
  shift 4
  [[ -n ${ONLY:-} && ! $name =~ $ONLY ]] && return 0
  local tag="r$round-$impl-${name//[\/@]/_}"
  local summary="$OUT/k6/$tag.json" console="$OUT/k6/$tag.console.log"
  log "round $round $impl $name"
  env "$@" HOST=127.0.0.1 EVAL_PORT="$EVAL_PORT" SYNC_PORT="$SYNC_PORT" OFREP_PORT="$OFREP_PORT" \
    PROTOSET="$OUT/flags/flagd.protoset" WARMUP="$WARMUP" DURATION="$DURATION" VUS="$VUS" SUMMARY="$summary" \
    GOMAXPROCS=$LOADGEN_PROCS taskset -c "$LOADGEN_CPUS" "$K6" run -q --no-color --no-usage-report \
    --console-output="$console" "$HERE/k6/perf.js" >"$OUT/k6/$tag.out" 2>&1 &
  local k6pid=$!
  until grep -q '^.*START [0-9]' "$console" 2>/dev/null; do
    kill -0 "$k6pid" 2>/dev/null || break
    sleep 0.05
  done
  run_lg "$PC" sample -pid "$SERVER_PID" -loadgen-pid "$k6pid" -after "${WARMUP}s" -d "${DURATION}s" >"$OUT/k6/$tag.proc.json" &
  local sampler=$! changer=
  if [[ " $* " == *" STREAMS="[1-9]* ]]; then
    # The last change leaves one interval for the streams to receive it before k6 closes them.
    run_lg "$PC" changer -file "$file" -after "${WARMUP}s" -every "$CHANGE_EVERY" -jitter "$CHANGE_JITTER" \
      -for "$((DURATION - ${CHANGE_EVERY%s}))s" >"$OUT/k6/$tag.changer.json" &
    changer=$!
  fi
  local rc=0
  wait "$k6pid" || rc=$?
  wait "$sampler" || true
  [[ -n $changer ]] && { wait "$changer" || true; }
  local streams_json='{}'
  if [[ -n $changer ]]; then
    streams_json=$("$PC" props -in "$console" -changes "$(jq .changes "$OUT/k6/$tag.changer.json")" \
      -streams "$(jq '.streams.count // 0' "$summary")" -log "$SERVER_LOG")
  fi
  jq -c --arg impl "$impl" --argjson round "$round" --arg name "$name" --argjson rc "$rc" \
    --arg load "$(cut -d' ' -f1-3 /proc/loadavg)" --slurpfile proc "$OUT/k6/$tag.proc.json" \
    --argjson props "$streams_json" '
    {scenario: $name, impl: $impl, round: $round, k6_exit: $rc, loadavg: $load,
     metrics: ((.protocols | to_entries | map(.key as $p | .value | to_entries
               | map({key: "\($p)_\(.key)", value: .value})) | add // [] | from_entries)
       + {dropped_iterations: .dropped_iterations}
       + (if .streams then {first_payload_p50_ms: .streams.first_payload.p50, first_payload_max_ms: .streams.first_payload.max,
            propagation_p50_ms: .streams.propagation.p50, propagation_p95_ms: .streams.propagation.p95,
            propagation_max_ms: .streams.propagation.max, stream_errors: .streams.errors} else {} end)
       + $props + $proc[0])}' "$summary" >>"$RESULTS" || log "no summary for $tag (k6 exit $rc)"
}

# resync impl round name file n mode: perfcheck resync against the running server. Writes one line to results.jsonl.
resync() {
  local impl=$1 round=$2 name=$3 file=$4 n=$5 mode=$6
  [[ -n ${ONLY:-} && ! $name =~ $ONLY ]] && return 0
  local tag="r$round-$impl-${name//[\/@]/_}"
  log "round $round $impl $name"
  run_lg "$PC" resync -file "$file" -n "$n" -mode "$mode" -changes "$RESYNC_CHANGES" -pid "$SERVER_PID" \
    -url "http://127.0.0.1:$OFREP_PORT/ofrep/v1/evaluate/flags" -log "$SERVER_LOG" >"$OUT/k6/$tag.resync.json" ||
    { log "resync failed for $tag"; return 0; }
  jq -c --arg impl "$impl" --argjson round "$round" --arg name "$name" --arg load "$(cut -d' ' -f1-3 /proc/loadavg)" \
    '{scenario: $name, impl: $impl, round: $round, k6_exit: 0, loadavg: $load, metrics: .}' \
    "$OUT/k6/$tag.resync.json" >>"$RESULTS"
}

run_impl() { # impl round
  local impl=$1 round=$2 f kind rate

  f="$OUT/flags/run-eval-100.json"
  cp "$OUT/flags/eval-100.json" "$f"
  start_server "$impl" "$f" "$round" eval-100
  for kind in rpc-bool rpc-targeting connect-bool ofrep-single ofrep-bulk; do
    local rates=$RATES_RPC
    [[ $kind == connect-bool ]] && rates=$RATES_CONNECT
    [[ $kind == ofrep-single ]] && rates=$RATES_OFREP
    [[ $kind == ofrep-bulk ]] && rates=$RATES_OFREP_BULK
    for rate in $rates; do measure "$impl" "$round" "$kind@$rate" "$f" MODE=eval KIND="$kind" RATE="$rate"; done
  done
  measure "$impl" "$round" "streams-100@$STREAMS" "$f" MODE=streams STREAMS="$STREAMS"
  measure "$impl" "$round" "mixed@rpc$MIXED_RPC_RATE+ofrep$MIXED_OFREP_RATE+streams$STREAMS" "$f" MODE=mixed \
    RPC_RATE="$MIXED_RPC_RATE" OFREP_RATE="$MIXED_OFREP_RATE" STREAMS="$STREAMS"
  if ((RESYNC)); then
    resync "$impl" "$round" resync-full-100 "$f" 100 full
    resync "$impl" "$round" resync-incremental-100 "$f" 100 incremental
  fi
  stop_server

  local n streams rates_fetch
  for n in 10 10000; do
    f="$OUT/flags/run-sync-$n.json"
    cp "$OUT/flags/sync-$n.json" "$f"
    start_server "$impl" "$f" "$round" "sync-$n"
    rates_fetch=$RATES_FETCH_SMALL streams=$STREAMS
    [[ $n == 10000 ]] && rates_fetch=$RATES_FETCH_LARGE streams=$STREAMS_LARGE
    for rate in $rates_fetch; do measure "$impl" "$round" "fetch-$n@$rate" "$f" MODE=fetch RATE="$rate"; done
    measure "$impl" "$round" "streams-$n@$streams" "$f" MODE=streams STREAMS="$streams"
    if ((RESYNC)) && [[ $n == 10000 ]]; then
      resync "$impl" "$round" resync-full-10000 "$f" 10000 full
      resync "$impl" "$round" resync-incremental-10000 "$f" 10000 incremental
    fi
    stop_server
  done
}

# wait_quiet holds the first round until no build or test run of another tool is running (by process name; Maven runs
# as java) and the 1-minute load average is below QUIET_LOAD, for at most QUIET_WAIT seconds; then it starts anyway.
# The outcome goes to env.txt.
QUIET_LOAD=${QUIET_LOAD:-1.5}
QUIET_WAIT=${QUIET_WAIT:-600}
busy_builds() {
  pgrep -a -x 'cargo|rustc|java|mvn|dotnet|pytest' || true
  pgrep -a -f '^python[0-9.]* (-m pytest|\S*/pytest)( |$)' || true
}
wait_quiet() {
  local start=$SECONDS load builds
  while :; do
    load=$(cut -d' ' -f1 /proc/loadavg)
    builds=$(busy_builds)
    if [[ -z $builds ]] && awk -v l="$load" -v max="$QUIET_LOAD" 'BEGIN { exit !(l < max) }'; then
      echo "quiet check: passed after $((SECONDS - start)) s, loadavg $(cat /proc/loadavg)" >>"$OUT/env.txt"
      return 0
    fi
    if ((SECONDS - start >= QUIET_WAIT)); then
      {
        echo "quiet check: NOT quiet after $QUIET_WAIT s, started anyway; loadavg $(cat /proc/loadavg)"
        [[ -n $builds ]] && echo "$builds" | cut -c1-200 | sed 's/^/  running: /'
      } >>"$OUT/env.txt"
      log "not quiet after ${QUIET_WAIT}s (loadavg $load), starting anyway"
      return 0
    fi
    log "waiting for a quiet machine: loadavg $load${builds:+, builds running}"
    sleep 15
  done
}

main() {
  prepare
  record_env
  images
  wait_quiet
  local round impl
  for round in $(seq 1 "$ROUNDS"); do
    log "round $round, loadavg $(cut -d' ' -f1-3 /proc/loadavg)"
    echo "loadavg before round $round: $(cat /proc/loadavg)" >>"$OUT/env.txt"
    for impl in $IMPLS; do run_impl "$impl" "$round"; done
  done
  echo "loadavg at end: $(cat /proc/loadavg)" >>"$OUT/env.txt"
  "$PC" summarize -in "$RESULTS" -env "$OUT/env.txt" -base "$BASE" >"$OUT/summary.md"
  log "done: $OUT/summary.md"
}

main
