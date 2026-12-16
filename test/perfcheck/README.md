# Performance checkup: flagd-minimal against released flagd

One repeatable comparison of the relay's `flagd-minimal` distribution, built from this checkout, with the latest released flagd binary (#399).
It is run by hand; CI does not run it.

```bash
test/perfcheck/run.sh --smoke   # one round, 2 s warm-up, 10 s per measurement: proves the script works
test/perfcheck/run.sh           # the full run: 3 rounds, 10 s warm-up, 20 s per measurement, image sizes
```

## Method

- Both servers run as native linux/amd64 binaries: flagd-minimal from `distributions/flagd-minimal/manifest.yaml`, and released flagd from its GitHub release archive (`FLAGD_VERSION`, default 0.19.0).
  The archive is checked against `FLAGD_SHA256` (pinned for 0.19.0), or for another version against the sha256 digest GitHub publishes for the release asset; a cached download is used only if it matches.
  `IMPLS="released minimal minimal-wasm"` adds flagd-minimal-wasm (the experimental WASM evaluator) as a third server.
  To compare builds with each other, `PREBUILT="name=path ..."` runs the binary at `path` as the server `name` instead of building `flagd-name` from the checkout, `SERVER_CONFIG="name=path ..."` starts the server `name` with `--config path` (one binary can run as several servers, each with its own configuration file), and `BASE` names the server the summary compares the others with (default `released`).
- The load generator is k6 (`K6_VERSION`, default 2.3.0, the version `make test-load` pins), the static binary from its GitHub release, checked against the release's checksums.
  `k6/perf.js` holds every scenario.
- CPU pinning: the server runs on `SERVER_CPUS` (default `0-3`, the P-cores of the machine it was written for) with `GOMAXPROCS=SERVER_PROCS` (4).
  k6 and the helpers run on `LOADGEN_CPUS` (`4-11`, the E-cores) with `GOMAXPROCS=LOADGEN_PROCS` (8).
  Check `lscpu -e` and set them for another machine.
- Load is fixed: k6's `constant-arrival-rate` executor at the same rates for every server.
  Each measurement runs `WARMUP` seconds at the rate, then `DURATION` seconds that are recorded.
  Latency percentiles, error rate and dropped iterations come from k6; server CPU (cores) and RSS from `/proc` over the recorded window.
- Rounds are interleaved: released, minimal, released, minimal, and so on.
  The order within a round is fixed, the order of `IMPLS`, so an effect of the order, such as the machine warming up, cannot be told apart from a difference between the servers.
  Within a round one server process serves all scenarios of one flag file, so the RSS peak of a later scenario includes heap from the earlier ones.
  Every server is restarted for each flag file, which also measures the time to readiness and the idle RSS.
- Before the first round, the script waits up to `QUIET_WAIT` seconds (600) for a quiet machine: no `cargo`, `rustc`, `java`, `mvn`, `dotnet` or `pytest` process, and a 1-minute load average below `QUIET_LOAD` (1.5).
  Then it starts anyway; `env.txt` records the outcome, and every result line records the load average.

## Scenarios

| Scenario | What clients do |
|---|---|
| `rpc-bool`, `rpc-targeting` | gRPC `flagd.evaluation.v2.Service/ResolveBoolean` on a static flag and on a flag with targeting (`ends_with` and `fractional`) |
| `connect-bool` | the same call over Connect with JSON |
| `ofrep-single`, `ofrep-bulk` | OFREP evaluation of the targeting flag, and of all 100 flags |
| `fetch-10`, `fetch-10000` | in-process providers: `FetchAllFlags` with 10 and 10,000 flags |
| `streams-N` | in-process providers: N held `SyncFlags` streams; time to the first payload and from a flag file change to its arrival |
| `mixed` | RPC, OFREP and held streams against the same server at once, with flag file changes |
| `resync-full-N`, `resync-incremental-N` (`RESYNC=1`) | after the other measurements on 100 and on 10,000 flags: `RESYNC_CHANGES` changes (10) of every flag or of the one targeting flag, each timed until an OFREP bulk evaluation serves it; the RSS before the first change and 2 s after the last |
| `startup/*`, `size` | time from process start to `/readyz`, idle RSS, binary and image size |

The flag file changes come from `perfcheck changer`: every `CHANGE_EVERY`, plus a random wait of up to `CHANGE_JITTER`, it writes the current Unix milliseconds into the `generation` flag.
The file keeps its length, and each change is one write.
Each stream subtracts that time from the arrival time.
`all_streams_*` is the time until the slowest stream had a change.

The servers are started with `-f file:<path>`, and released flagd and the relay builds alike read such a file with the `fileinfo` trigger, which polls it once a second.
The times from a change therefore include the wait for the next poll, anywhere between 0 and 1 s.
Without the jitter that wait stays nearly the same for a whole run, since the changes keep one phase to the poll, and differs from run to run.
`poll_wait_*` is that wait, from the change to the server's log line for it (`filepath event: … WRITE`, millisecond resolution).
`detected_to_all_streams_*` is the time from that log line until the slowest stream had the change, which leaves the poll out: it is the one compared.
The summary gives no verdict on `poll_wait_*`, `all_streams_*`, `propagation_*` and `write_to_served_*`.

`perfcheck resync` first rewrites the flag file with a metadata stamp on every flag and waits until it is served.
For each change it stamps every flag (`full`) or only `targeted` (`incremental`) with the write time, writes the file in place with one write, and sends OFREP bulk requests back to back until every changed flag carries the new stamp.
A bulk request evaluates every flag, so the request that first sees the change also prepares every changed flag: `changed_request_*` is its duration, and `steady_request_*` the median of five requests right after, when nothing is left to prepare.
`write_to_served_*` is the time from the write to that response, the file poll included.

`flagd-minimal` serves `flagd.evaluation.v2` only (UC-010, FR-063), and v2 has no `ResolveAll`.
That is why bulk evaluation is compared through OFREP.

## Output

Everything goes to `~/.cache/relay-perfcheck/<UTC time>/`:

- `env.txt`: versions, checksums, power profile, load average
- `results.jsonl`: one line per measurement
- `k6/`: k6 summaries and console logs
- `logs/`: server logs
- `summary.md`: one table per scenario, with the median across rounds, the range, Δ against released flagd, and whether the ranges overlap; "worse" or "better" marks ranges that do not overlap, which with two or three rounds is a flag, not a significance test

Rates, stream counts and durations are environment variables at the top of `run.sh`.
