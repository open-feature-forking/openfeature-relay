# Performance checkup 2026-12-16: flagd-evaluator go/v0.4.0 in flagd-minimal-wasm, per validation mode

The measurement of [#440](https://github.com/open-feature-forking/openfeature-relay/issues/440), with the harness and on the machine of [#402](https://github.com/open-feature-forking/openfeature-relay/issues/402) and [#436](https://github.com/open-feature-forking/openfeature-relay/pull/436): native binaries, server on cores 0-3 with `GOMAXPROCS=4`, k6 and helpers on cores 4-11, power profile `performance`.
The method is in [`../README.md`](../README.md).
Memory is in KiB in the tables perfcheck generated (`_kb`) and in MiB in the text.

Four servers ran in one pass (`ROUNDS=1`), every scenario at the default rates, with `RESYNC=1` (10 changes per resync measurement), in this order:

- `wasm030`: flagd-minimal-wasm built from `origin/main` at `3a9f3a4a`, flagd-evaluator `go/v0.3.0`; the base every Δ compares with;
- `wasm040-permissive`, `wasm040-strict`, `wasm040-off`: one binary built from this change (flagd-evaluator `go/v0.4.0`), started with `--config` setting `evaluator-settings.flagd-wasm.validationMode` to the mode. Without the setting the evaluator runs in `permissive`, the default.

One pass has no spread: the tables give no "better" or "worse" verdict, and a difference of a few percent is within the noise of earlier runs.
The quiet check passed at the start (load average 0.37, no build tools running).
Within a pass one server process serves all scenarios of one flag file, so a later scenario's RSS includes heap from the earlier ones; that is the same for every server.

## Results

| | v0.3.0 | v0.4.0 permissive | v0.4.0 strict | v0.4.0 off |
|---|---|---|---|---|
| ready, 100 flags | 988 ms | 747 ms | 1,108 ms | 749 ms |
| ready, 10,000 flags | 1,172 ms | 871 ms | 1,222 ms | 869 ms |
| RSS after the initial load, 100 flags (2 s after ready) | 63.0 MiB | 47.5 MiB | 58.2 MiB | 47.2 MiB |
| RSS after the initial load, 10,000 flags | 143.9 MiB | 132.2 MiB | 143.2 MiB | 125.6 MiB |
| RSS peak under gRPC targeting at 5000/s, 100 flags | 104.6 MiB | 79.0 MiB | 96.9 MiB | 78.0 MiB |
| RSS peak, mixed run (RPC, OFREP, 100 streams) | 140.2 MiB | 99.9 MiB | 127.4 MiB | 100.1 MiB |
| process peak (VmHWM), 100-flag server | 152 MiB | 123 MiB | 177 MiB (during OFREP bulk) | 123 MiB |
| RSS after 10 full resyncs, 100 flags | 112.8 MiB | 71.6 MiB | 93.7 MiB | 73.8 MiB |
| RSS after 10 full resyncs, 10,000 flags | 281 MiB | 250 MiB | 307 MiB | 304 MiB |
| full resync, 100 flags: the bulk request that prepares every changed flag (steady: about 0.6 ms) | 2.7 ms | 2.5 ms | 98 ms | 2.5 ms |
| full resync, 10,000 flags: the same request (steady: about 320 ms) | 492 ms | 485 ms | 8,007 ms | 486 ms |
| full resync, 10,000 flags: from the write to OFREP bulk serving every flag, p50 (includes the file poll, 0 to 1 s) | 1,667 ms | 1,638 ms | 11,868 ms | 1,621 ms |
| incremental resync (one targeting flag), 100 flags: the request that prepares it | 0.91 ms | 0.76 ms | 2.83 ms | 0.77 ms |
| incremental resync, 10,000 flags: the same request | 312 ms | 322 ms | 321 ms | 335 ms |
| gRPC targeting, 5000/s: p99, server CPU | 0.381 ms, 0.707 cores | 0.389 ms, 0.707 | 0.389 ms, 0.703 | 0.385 ms, 0.716 |
| OFREP bulk (100 flags), 1000/s: p99, server CPU | 0.722 ms, 0.444 cores | 0.902 ms, 0.482 | 0.926 ms, 0.474 | 0.907 ms, 0.481 |
| OFREP bulk, 10,000/s: p50, server CPU, dropped | 0.246 ms, 2.58 cores, 264 | 0.439 ms, 3.07, 107 | 0.330 ms, 2.91, 526 | 0.396 ms, 3.00, 4 |

Every rate was met below 10,000/s, and no request failed in any scenario.

- **Memory.** v0.4.0 in `permissive` holds about 15 MiB less after the initial load with 100 flags (63.0 → 47.5 MiB), and the process peak of the 100-flag server drops from 152 to 123 MiB.
  Its RSS peak (`server_rss_max_kb`) is 23 to 44 MiB (24 to 39%) lower in every scenario of the 100-flag server and 16 to 20 MiB (18 to 22%) lower in those of the 10-flag server (`fetch-10`, `streams-10`); with 10,000 flags it is 8 to 9% lower under `FetchAllFlags` and unchanged (-0.4%) under 20 sync streams. `off` is within 5% of `permissive` in every row.
  `strict` compiles flagd-evaluator's validator module at start-up and keeps it: about 11 MiB more than `permissive` when idle and 18 to 28 MiB more under load, still below v0.3.0.
  With 10,000 flags the store dominates; the differences there (126 to 144 MiB idle, 250 to 307 MiB after resyncs) are within what one pass can tell apart.
- **Start-up.** `permissive` and `off` are ready about 240 ms (24%) sooner; `strict` takes 120 ms longer than v0.3.0, the validator module's compilation.
- **Resync.** `permissive` and `off` prepare changed flags as fast as v0.3.0. `strict` validates each flag on a validator instance spawned for it, because the evaluator prepares one flag at a time: a full resync of 100 flags costs 98 ms instead of 2.5 ms in the first request that reads them, and of 10,000 flags 8 s instead of 0.5 s. An incremental resync of one flag costs 2 ms more.
- **Evaluation.** gRPC, Connect, OFREP single and `FetchAllFlags` are within a few percent in every mode. OFREP bulk, which evaluates every flag of the set, used 7 to 19% more server CPU, with a p99 20 to 29% higher, in all three modes; at 10,000/s (the overload point) the median rose from 0.25 to 0.33–0.44 ms.
- **`permissive` and `off`** are equal within noise in every row, as expected: flagd-evaluator validates in the background only after `UpdateState`, which the relay does not call.

The time from the server's log line for a change to the change being served (`detected_to_served_*`) is negative in some rows: matched to the write by time, the log line does not reliably mark when the server saw these changes, so that metric is not used here; `write_to_served_*` includes the wait for the file poll.

## The #436 workarounds on v0.4.0

A start-up check (a script outside the repository), run once before the pass: the same machine and pinning, 100 flags, 3 starts per build, RSS 5 s and 60 s after ready. Builds from this change: as committed (`WithPoolMin(1)` and `debug.FreeOSMemory()` after creating the evaluator), without the `FreeOSMemory` call, and without `WithPoolMin(1)` (flagd-evaluator's default minimum, 2).

| build | RSS 5 s / 60 s, no cache | ready, no cache | RSS 5 s / 60 s, `compilationCacheDir` | ready, cache |
|---|---|---|---|---|
| as committed | 47.0–47.1 MiB | 688–692 ms | 45.5–45.7 MiB | 36.4–36.7 ms |
| without `FreeOSMemory` | 47.1–47.2 MiB | 689–696 ms | 46.2–46.4 MiB | 36.2–36.9 ms |
| pool minimum 2 | 47.7–48.1 MiB | 692–693 ms | 46.4–46.8 MiB | 36.0–36.5 ms |

The 5 s and 60 s readings agree in every start: nothing is left for a later collection.
flagd-evaluator `go/v0.4.0` returns the garbage of a compilation to the OS itself, so without the cache the relay's call changes nothing; when the module comes from the compilation cache flagd-evaluator does not release, and the call still saves about 0.7 MiB.
The pool minimum of 1 saves about 0.8 MiB in both cases.
Both stay; neither moves the time to ready.

## Second pass of OFREP bulk (disturbed, not used)

A second pass of `ofrep-bulk` only (`ROUNDS=2`, v0.3.0, `permissive`, `off`) ran right after the main pass, to check the bulk difference.
It is **not quiet**: `relay-done.txt` had already been written, so other work may have used the machine; its load average was 1.42 at the start (0.37 in the main pass) and 2.56 at the end.
It points the same way as the main pass (server CPU +7 to 13%, p99 +20 to 29%, p50 at 10,000/s 0.26 → 0.42–0.44 ms), but no conclusion is drawn from it.

## Full tables, main pass

Median across rounds, range min..max in brackets.
Δ is each build against flagd-wasm030; "worse"/"better" only when the ranges of two rounds or more do not overlap, "overlap" otherwise.

### size

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| binary_bytes | 37388593 | 38075144 | +1.8% |  | 38075144 | +1.8% |  | 38075144 | +1.8% |  |

### startup/eval-100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| idle_rss_kb | 64560 | 48612 | -24.7% |  | 59580 | -7.7% |  | 48360 | -25.1% |  |
| ready_ms | 988 | 747 | -24.4% |  | 1108 | +12.2% |  | 749 | -24.2% |  |

### rpc-bool@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.240 | 0.243 | +1.2% |  | 0.225 | -6.3% |  | 0.212 | -11.5% |  |
| rpc_p95 | 0.397 | 0.388 | -2.2% |  | 0.396 | -0.3% |  | 0.388 | -2.2% |  |
| rpc_p99 | 0.432 | 0.433 | +0.1% |  | 0.434 | +0.3% |  | 0.429 | -0.8% |  |
| rpc_rps | 1000 | 1000 | +0.0% |  | 1000 | -0.0% |  | 1000 | +0.0% |  |
| server_cpu_cores | 0.302 | 0.306 | +1.2% |  | 0.297 | -1.6% |  | 0.291 | -3.8% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 99676 | 70152 | -29.6% |  | 93352 | -6.3% |  | 70068 | -29.7% |  |

### rpc-bool@2500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.199 | 0.200 | +0.4% |  | 0.202 | +1.2% |  | 0.201 | +1.0% |  |
| rpc_p95 | 0.341 | 0.341 | +0.1% |  | 0.342 | +0.3% |  | 0.341 | +0.2% |  |
| rpc_p99 | 0.388 | 0.391 | +0.8% |  | 0.392 | +0.9% |  | 0.396 | +2.1% |  |
| rpc_rps | 2500 | 2500 | +0.0% |  | 2500 | +0.0% |  | 2500 | +0.0% |  |
| server_cpu_cores | 0.484 | 0.490 | +1.1% |  | 0.490 | +1.1% |  | 0.489 | +1.0% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 101376 | 73624 | -27.4% |  | 95360 | -5.9% |  | 73296 | -27.7% |  |

### rpc-bool@5000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.791 | – | – |  | – | – |  | – | – |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.146 | 0.145 | -0.5% |  | 0.148 | +1.0% |  | 0.160 | +9.3% |  |
| rpc_p95 | 0.318 | 0.327 | +2.6% |  | 0.327 | +2.6% |  | 0.330 | +3.5% |  |
| rpc_p99 | 0.370 | 0.384 | +3.9% |  | 0.387 | +4.6% |  | 0.382 | +3.4% |  |
| rpc_rps | 5000 | 5000 | -0.0% |  | 5000 | +0.0% |  | 5000 | -0.0% |  |
| server_cpu_cores | 0.647 | 0.653 | +0.9% |  | 0.647 | -0.1% |  | 0.660 | +2.0% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 100732 | 74276 | -26.3% |  | 95164 | -5.5% |  | 73964 | -26.6% |  |

### rpc-bool@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.101 | 0.101 | -0.3% |  | 0.101 | -0.2% |  | 0.101 | +0.3% |  |
| rpc_p95 | 0.144 | 0.145 | +0.8% |  | 0.146 | +0.9% |  | 0.146 | +1.5% |  |
| rpc_p99 | 0.218 | 0.225 | +3.2% |  | 0.225 | +3.5% |  | 0.224 | +3.1% |  |
| rpc_rps | 10000 | 10000 | -0.0% |  | 10000 | -0.0% |  | 10000 | -0.0% |  |
| server_cpu_cores | 1.08 | 1.08 | +0.4% |  | 1.07 | -0.3% |  | 1.07 | -0.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 101056 | 74600 | -26.2% |  | 95084 | -5.9% |  | 75664 | -25.1% |  |

### rpc-targeting@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.246 | 0.258 | +4.8% |  | 0.265 | +7.6% |  | 0.248 | +0.9% |  |
| rpc_p95 | 0.412 | 0.410 | -0.5% |  | 0.416 | +0.9% |  | 0.415 | +0.7% |  |
| rpc_p99 | 0.458 | 0.458 | +0.1% |  | 0.462 | +1.0% |  | 0.460 | +0.5% |  |
| rpc_rps | 1000 | 1000 | +0.0% |  | 1000 | +0.0% |  | 1000 | -0.0% |  |
| server_cpu_cores | 0.308 | 0.316 | +2.6% |  | 0.318 | +3.4% |  | 0.312 | +1.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 106668 | 74568 | -30.1% |  | 99528 | -6.7% |  | 77312 | -27.5% |  |

### rpc-targeting@2500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.210 | 0.212 | +0.9% |  | 0.210 | +0.2% |  | 0.213 | +1.4% |  |
| rpc_p95 | 0.358 | 0.359 | +0.1% |  | 0.359 | +0.2% |  | 0.367 | +2.4% |  |
| rpc_p99 | 0.411 | 0.417 | +1.5% |  | 0.417 | +1.6% |  | 0.460 | +12.0% |  |
| rpc_rps | 2500 | 2500 | -0.0% |  | 2500 | +0.0% |  | 2500 | +0.0% |  |
| server_cpu_cores | 0.507 | 0.514 | +1.5% |  | 0.511 | +0.8% |  | 0.512 | +1.0% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 107344 | 80796 | -24.7% |  | 97884 | -8.8% |  | 78312 | -27.0% |  |

### rpc-targeting@5000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.930 | – | – |  | – | – |  | 0.927 | -0.3% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.135 | 0.136 | +0.4% |  | 0.138 | +1.8% |  | 0.136 | +0.3% |  |
| rpc_p95 | 0.320 | 0.324 | +1.1% |  | 0.324 | +1.2% |  | 0.325 | +1.5% |  |
| rpc_p99 | 0.381 | 0.389 | +2.1% |  | 0.389 | +2.1% |  | 0.385 | +0.9% |  |
| rpc_rps | 5000 | 5000 | -0.0% |  | 5000 | +0.0% |  | 5000 | +0.0% |  |
| server_cpu_cores | 0.707 | 0.707 | -0.1% |  | 0.703 | -0.6% |  | 0.716 | +1.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 107092 | 80868 | -24.5% |  | 99236 | -7.3% |  | 79864 | -25.4% |  |

### rpc-targeting@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | – | 1.63 | – |  | – | – |  | 1.62 | – |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.112 | 0.113 | +0.2% |  | 0.112 | -0.1% |  | 0.112 | -0.5% |  |
| rpc_p95 | 0.161 | 0.162 | +0.7% |  | 0.161 | -0.1% |  | 0.161 | -0.1% |  |
| rpc_p99 | 0.239 | 0.243 | +1.4% |  | 0.249 | +4.1% |  | 0.242 | +1.3% |  |
| rpc_rps | 10000 | 10000 | -0.0% |  | 10000 | -0.0% |  | 10000 | -0.0% |  |
| server_cpu_cores | 1.13 | 1.13 | +0.1% |  | 1.13 | -0.0% |  | 1.14 | +0.5% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 108936 | 82432 | -24.3% |  | 100288 | -7.9% |  | 80248 | -26.3% |  |

### connect-bool@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| connect_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| connect_p50 | 0.163 | 0.166 | +2.3% |  | 0.160 | -1.5% |  | 0.164 | +0.9% |  |
| connect_p95 | 0.231 | 0.249 | +7.6% |  | 0.232 | +0.5% |  | 0.236 | +2.3% |  |
| connect_p99 | 0.284 | 0.304 | +7.0% |  | 0.281 | -1.0% |  | 0.292 | +2.7% |  |
| connect_rps | 1000 | 1000 | -0.0% |  | 1000 | -0.0% |  | 1000 | +0.0% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| server_cpu_cores | 0.159 | 0.163 | +2.5% |  | 0.158 | -0.9% |  | 0.163 | +2.2% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 97936 | 69288 | -29.3% |  | 86724 | -11.4% |  | 66908 | -31.7% |  |

### connect-bool@2500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| connect_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| connect_p50 | 0.157 | 0.159 | +1.0% |  | 0.158 | +0.9% |  | 0.159 | +1.4% |  |
| connect_p95 | 0.239 | 0.246 | +2.7% |  | 0.244 | +2.0% |  | 0.246 | +3.0% |  |
| connect_p99 | 0.279 | 0.284 | +1.8% |  | 0.285 | +2.3% |  | 0.291 | +4.4% |  |
| connect_rps | 2500 | 2500 | -0.0% |  | 2500 | -0.0% |  | 2500 | +0.0% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.324 | – | – |  | – | – |  | – | – |  |
| server_cpu_cores | 0.314 | 0.318 | +1.4% |  | 0.317 | +1.3% |  | 0.321 | +2.4% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 97936 | 69288 | -29.3% |  | 86724 | -11.4% |  | 67080 | -31.5% |  |

### connect-bool@5000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| connect_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| connect_p50 | 0.149 | 0.148 | -0.8% |  | 0.149 | +0.2% |  | 0.151 | +1.7% |  |
| connect_p95 | 0.245 | 0.245 | +0.2% |  | 0.245 | +0.1% |  | 0.249 | +2.0% |  |
| connect_p99 | 0.294 | 0.298 | +1.3% |  | 0.295 | +0.2% |  | 0.306 | +4.0% |  |
| connect_rps | 5000 | 5000 | +0.0% |  | 5000 | +0.0% |  | 5000 | +0.0% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.543 | 0.542 | -0.2% |  | 0.535 | -1.4% |  | 0.540 | -0.6% |  |
| server_cpu_cores | 0.403 | 0.409 | +1.5% |  | 0.412 | +2.2% |  | 0.413 | +2.5% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 97936 | 69384 | -29.2% |  | 86724 | -11.4% |  | 67312 | -31.3% |  |

### ofrep-single@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.180 | 0.173 | -3.6% |  | 0.174 | -3.4% |  | 0.180 | +0.4% |  |
| ofrep_p95 | 0.255 | 0.266 | +4.2% |  | 0.263 | +3.2% |  | 0.258 | +1.2% |  |
| ofrep_p99 | 0.308 | 0.319 | +3.5% |  | 0.315 | +2.4% |  | 0.304 | -1.3% |  |
| ofrep_rps | 1000 | 1000 | +0.0% |  | 1000 | +0.0% |  | 1000 | +0.0% |  |
| server_cpu_cores | 0.176 | 0.175 | -0.6% |  | 0.175 | -0.9% |  | 0.178 | +1.1% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 88480 | 65136 | -26.4% |  | 84956 | -4.0% |  | 65296 | -26.2% |  |

### ofrep-single@2500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.317 | 0.316 | -0.3% |  | 0.316 | -0.3% |  | 0.316 | -0.3% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.168 | 0.170 | +1.0% |  | 0.167 | -0.4% |  | 0.169 | +0.5% |  |
| ofrep_p95 | 0.263 | 0.269 | +2.1% |  | 0.266 | +1.1% |  | 0.269 | +2.1% |  |
| ofrep_p99 | 0.303 | 0.311 | +2.6% |  | 0.306 | +1.0% |  | 0.310 | +2.3% |  |
| ofrep_rps | 2500 | 2500 | +0.0% |  | 2500 | +0.0% |  | 2500 | +0.0% |  |
| server_cpu_cores | 0.339 | 0.348 | +2.5% |  | 0.344 | +1.3% |  | 0.344 | +1.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 91816 | 66660 | -27.4% |  | 86736 | -5.5% |  | 67192 | -26.8% |  |

### ofrep-single@5000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.525 | 0.525 | -0.0% |  | 0.523 | -0.4% |  | 0.524 | -0.2% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.161 | 0.160 | -0.8% |  | 0.159 | -1.3% |  | 0.162 | +0.8% |  |
| ofrep_p95 | 0.262 | 0.263 | +0.5% |  | 0.262 | -0.0% |  | 0.268 | +2.1% |  |
| ofrep_p99 | 0.310 | 0.315 | +1.7% |  | 0.311 | +0.5% |  | 0.321 | +3.6% |  |
| ofrep_rps | 5000 | 5001 | +0.0% |  | 5000 | +0.0% |  | 5000 | -0.0% |  |
| server_cpu_cores | 0.443 | 0.448 | +1.1% |  | 0.443 | +0.1% |  | 0.448 | +1.2% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 92608 | 66660 | -28.0% |  | 85800 | -7.4% |  | 68936 | -25.6% |  |

### ofrep-single@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| loadgen_cpu_cores | 0.874 | 0.874 | +0.0% |  | 0.869 | -0.6% |  | 0.877 | +0.3% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.147 | 0.148 | +0.8% |  | 0.150 | +1.8% |  | 0.148 | +0.8% |  |
| ofrep_p95 | 0.270 | 0.274 | +1.3% |  | 0.273 | +1.0% |  | 0.275 | +1.7% |  |
| ofrep_p99 | 0.325 | 0.337 | +3.8% |  | 0.328 | +0.8% |  | 0.334 | +2.8% |  |
| ofrep_rps | 10001 | 10001 | +0.0% |  | 10001 | +0.0% |  | 10001 | +0.0% |  |
| server_cpu_cores | 0.531 | 0.544 | +2.4% |  | 0.541 | +1.8% |  | 0.540 | +1.6% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 130700 | -15.9% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 92688 | 67028 | -27.7% |  | 86416 | -6.8% |  | 69564 | -24.9% |  |

### ofrep-bulk@200

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 3469 | n/a |  | 0 | 0% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.482 | 0.498 | +3.3% |  | 0.502 | +4.2% |  | 0.488 | +1.3% |  |
| ofrep_p95 | 0.614 | 0.651 | +6.1% |  | 0.661 | +7.7% |  | 0.640 | +4.3% |  |
| ofrep_p99 | 0.710 | 0.980 | +38.1% |  | 0.915 | +29.0% |  | 0.942 | +32.7% |  |
| ofrep_rps | 200 | 200 | +0.0% |  | 107 | -46.7% |  | 200 | +0.0% |  |
| server_cpu_cores | 0.107 | 0.119 | +11.2% |  | 1.08 | +901.8% |  | 0.117 | +9.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 107252 | 65804 | -38.6% |  | 169800 | +58.3% |  | 68888 | -35.8% |  |

### ofrep-bulk@500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.461 | 0.471 | +2.1% |  | 0.474 | +2.8% |  | 0.469 | +1.8% |  |
| ofrep_p95 | 0.575 | 0.601 | +4.4% |  | 0.610 | +6.0% |  | 0.599 | +4.1% |  |
| ofrep_p99 | 0.665 | 0.888 | +33.5% |  | 0.947 | +42.3% |  | 0.942 | +41.7% |  |
| ofrep_rps | 500 | 500 | +0.0% |  | 500 | +0.0% |  | 500 | +0.0% |  |
| server_cpu_cores | 0.257 | 0.283 | +10.1% |  | 0.279 | +8.3% |  | 0.280 | +8.7% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 106172 | 65976 | -37.9% |  | 91632 | -13.7% |  | 68704 | -35.3% |  |

### ofrep-bulk@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.408 | 0.410 | +0.6% |  | 0.408 | -0.1% |  | 0.411 | +0.9% |  |
| ofrep_p95 | 0.567 | 0.593 | +4.5% |  | 0.592 | +4.4% |  | 0.589 | +3.9% |  |
| ofrep_p99 | 0.722 | 0.902 | +25.0% |  | 0.926 | +28.3% |  | 0.907 | +25.7% |  |
| ofrep_rps | 1000 | 1000 | +0.0% |  | 1000 | +0.0% |  | 1000 | +0.0% |  |
| server_cpu_cores | 0.444 | 0.482 | +8.5% |  | 0.474 | +6.7% |  | 0.481 | +8.3% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 106628 | 66320 | -37.8% |  | 91656 | -14.0% |  | 68992 | -35.3% |  |

### ofrep-bulk@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 264 | 107 | -59.5% |  | 526 | +99.2% |  | 4 | -98.5% |  |
| loadgen_cpu_cores | 1.16 | 1.18 | +1.5% |  | 1.17 | +0.6% |  | 1.17 | +1.1% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.246 | 0.439 | +78.4% |  | 0.330 | +33.9% |  | 0.396 | +60.9% |  |
| ofrep_p95 | 1.03 | 1.20 | +16.4% |  | 1.31 | +27.5% |  | 1.13 | +10.2% |  |
| ofrep_p99 | 2.63 | 2.54 | -3.8% |  | 2.50 | -5.3% |  | 2.20 | -16.5% |  |
| ofrep_rps | 9987 | 9995 | +0.1% |  | 9991 | +0.0% |  | 10000 | +0.1% |  |
| server_cpu_cores | 2.58 | 3.07 | +18.9% |  | 2.91 | +12.7% |  | 3.00 | +16.2% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 122976 | 77748 | -36.8% |  | 100292 | -18.4% |  | 76640 | -37.7% |  |

### streams-100@100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| all_streams_max_ms | 998 | 1003 | +0.5% |  | 995 | -0.3% |  | 853 | -14.5% |  |
| all_streams_p50_ms | 373 | 617 | +65.4% |  | 247 | -33.8% |  | 536 | +43.7% |  |
| changes_not_on_every_stream | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| detected_to_all_streams_max_ms | 10 | 12 | +20.0% |  | 13 | +30.0% |  | 12 | +20.0% |  |
| detected_to_all_streams_p50_ms | 9 | 11 | +22.2% |  | 10 | +11.1% |  | 9 | +0.0% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| first_payload_max_ms | 7 | 10 | +42.9% |  | 12 | +71.4% |  | 14 | +100.0% |  |
| first_payload_p50_ms | 4 | 6 | +50.0% |  | 9 | +125.0% |  | 4 | +0.0% |  |
| poll_wait_max_ms | 989 | 992 | +0.3% |  | 985 | -0.4% |  | 841 | -15.0% |  |
| poll_wait_p50_ms | 363 | 606 | +66.9% |  | 236 | -35.0% |  | 527 | +45.2% |  |
| propagation_max_ms | 998 | 1003 | +0.5% |  | 995 | -0.3% |  | 853 | -14.5% |  |
| propagation_p50_ms | 368 | 613 | +66.6% |  | 279 | -24.2% |  | 600 | +63.0% |  |
| propagation_p95_ms | 995 | 1000 | +0.5% |  | 993 | -0.2% |  | 849 | -14.7% |  |
| server_cpu_cores | 0.010 | 0.011 | +10.0% |  | 0.013 | +30.0% |  | 0.013 | +30.0% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 123960 | 89536 | -27.8% |  | 115528 | -6.8% |  | 90408 | -27.1% |  |
| stream_errors | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| updates_received | 700 | 700 | +0.0% |  | 800 | +14.3% |  | 800 | +14.3% |  |

### mixed@rpc2000+ofrep2000+streams100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| all_streams_max_ms | 995 | 1007 | +1.2% |  | 909 | -8.6% |  | 1010 | +1.5% |  |
| all_streams_p50_ms | 296 | 522 | +76.4% |  | 698 | +135.8% |  | 552 | +86.5% |  |
| changes_not_on_every_stream | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| detected_to_all_streams_max_ms | 15 | 13 | -13.3% |  | 13 | -13.3% |  | 38 | +153.3% |  |
| detected_to_all_streams_p50_ms | 11 | 11 | +0.0% |  | 11 | +0.0% |  | 10 | -9.1% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| first_payload_max_ms | 10 | 6 | -40.0% |  | 8 | -20.0% |  | 7 | -30.0% |  |
| first_payload_p50_ms | 5 | 3 | -40.0% |  | 4 | -20.0% |  | 4 | -20.0% |  |
| loadgen_cpu_cores | 0.694 | 0.684 | -1.4% |  | 0.685 | -1.3% |  | 0.691 | -0.5% |  |
| ofrep_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| ofrep_p50 | 0.170 | 0.179 | +5.4% |  | 0.182 | +7.5% |  | 0.171 | +1.0% |  |
| ofrep_p95 | 0.309 | 0.319 | +3.4% |  | 0.311 | +0.6% |  | 0.316 | +2.4% |  |
| ofrep_p99 | 0.424 | 0.410 | -3.3% |  | 0.403 | -5.0% |  | 0.417 | -1.8% |  |
| ofrep_rps | 2000 | 2000 | +0.0% |  | 2000 | +0.0% |  | 2000 | -0.0% |  |
| poll_wait_max_ms | 983 | 995 | +1.2% |  | 896 | -8.9% |  | 1000 | +1.7% |  |
| poll_wait_p50_ms | 284 | 512 | +80.3% |  | 685 | +141.2% |  | 539 | +89.8% |  |
| propagation_max_ms | 995 | 1007 | +1.2% |  | 909 | -8.6% |  | 1010 | +1.5% |  |
| propagation_p50_ms | 295 | 550 | +86.6% |  | 746 | +152.9% |  | 557 | +88.8% |  |
| propagation_p95_ms | 989 | 1004 | +1.5% |  | 905 | -8.5% |  | 1007 | +1.8% |  |
| rpc_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| rpc_p50 | 0.221 | 0.234 | +5.8% |  | 0.233 | +5.4% |  | 0.246 | +11.5% |  |
| rpc_p95 | 0.361 | 0.372 | +3.0% |  | 0.363 | +0.5% |  | 0.373 | +3.2% |  |
| rpc_p99 | 0.585 | 0.524 | -10.5% |  | 0.514 | -12.1% |  | 0.519 | -11.3% |  |
| rpc_rps | 2000 | 2000 | -0.0% |  | 2000 | +0.0% |  | 2000 | -0.0% |  |
| server_cpu_cores | 0.548 | 0.567 | +3.5% |  | 0.570 | +3.9% |  | 0.574 | +4.7% |  |
| server_hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| server_rss_max_kb | 143596 | 102280 | -28.8% |  | 130428 | -9.2% |  | 102476 | -28.6% |  |
| stream_errors | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| updates_received | 800 | 800 | +0.0% |  | 800 | +0.0% |  | 800 | +0.0% |  |

### resync-full-100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| changed_request_max_ms | 3.07 | 3.12 | +1.5% |  | 106 | +3360.7% |  | 3.38 | +10.1% |  |
| changed_request_p50_ms | 2.66 | 2.45 | -8.1% |  | 98.01 | +3579.1% |  | 2.46 | -7.7% |  |
| detected_to_served_max_ms | 815 | 885 | +8.6% |  | 944 | +15.8% |  | 754 | -7.5% |  |
| detected_to_served_p50_ms | -250 | -43 | -82.8% |  | -77 | -69.2% |  | 1 | -100.4% |  |
| hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| poll_wait_max_ms | 879 | 913 | +3.9% |  | 932 | +6.0% |  | 960 | +9.2% |  |
| poll_wait_p50_ms | 408 | 522 | +27.9% |  | 262 | -35.8% |  | 274 | -32.8% |  |
| rss_after_kb | 115548 | 73312 | -36.6% |  | 95992 | -16.9% |  | 75572 | -34.6% |  |
| rss_before_kb | 116088 | 73068 | -37.1% |  | 96296 | -17.0% |  | 74356 | -35.9% |  |
| steady_request_max_ms | 0.790 | 0.759 | -3.9% |  | 1.07 | +35.6% |  | 0.798 | +1.0% |  |
| steady_request_p50_ms | 0.667 | 0.643 | -3.6% |  | 0.859 | +28.8% |  | 0.594 | -10.9% |  |
| write_to_served_max_ms | 885 | 918 | +3.7% |  | 1032 | +16.6% |  | 966 | +9.2% |  |
| write_to_served_p50_ms | 413 | 527 | +27.6% |  | 366 | -11.4% |  | 279 | -32.4% |  |

### resync-incremental-100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| changed_request_max_ms | 1.28 | 1.02 | -20.7% |  | 3.99 | +211.2% |  | 1.40 | +9.2% |  |
| changed_request_p50_ms | 0.910 | 0.763 | -16.2% |  | 2.83 | +210.5% |  | 0.773 | -15.1% |  |
| detected_to_served_max_ms | 504 | 323 | -35.9% |  | 841 | +66.9% |  | 755 | +49.8% |  |
| detected_to_served_p50_ms | 4 | -45 | -1225.0% |  | 6 | +50.0% |  | -114 | -2950.0% |  |
| hwm_kb | 155320 | 125712 | -19.1% |  | 181024 | +16.5% |  | 126348 | -18.7% |  |
| poll_wait_max_ms | 991 | 773 | -22.0% |  | 944 | -4.7% |  | 882 | -11.0% |  |
| poll_wait_p50_ms | 676 | 421 | -37.7% |  | 392 | -42.0% |  | 400 | -40.8% |  |
| rss_after_kb | 114352 | 70884 | -38.0% |  | 101936 | -10.9% |  | 75672 | -33.8% |  |
| rss_before_kb | 115548 | 72144 | -37.6% |  | 92304 | -20.1% |  | 74512 | -35.5% |  |
| steady_request_max_ms | 0.743 | 0.672 | -9.6% |  | 0.681 | -8.3% |  | 0.721 | -3.0% |  |
| steady_request_p50_ms | 0.637 | 0.570 | -10.5% |  | 0.563 | -11.6% |  | 0.619 | -2.8% |  |
| write_to_served_max_ms | 995 | 776 | -22.0% |  | 953 | -4.2% |  | 886 | -11.0% |  |
| write_to_served_p50_ms | 680 | 424 | -37.6% |  | 397 | -41.6% |  | 404 | -40.6% |  |

### startup/sync-10

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| idle_rss_kb | 61284 | 47156 | -23.1% |  | 58560 | -4.4% |  | 46592 | -24.0% |  |
| ready_ms | 992 | 698 | -29.6% |  | 1057 | +6.5% |  | 698 | -29.6% |  |

### fetch-10@500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 0.344 | 0.356 | +3.5% |  | 0.349 | +1.5% |  | 0.341 | -0.9% |  |
| fetch_p95 | 0.495 | 0.507 | +2.3% |  | 0.498 | +0.6% |  | 0.494 | -0.3% |  |
| fetch_p99 | 0.542 | 0.565 | +4.3% |  | 0.549 | +1.4% |  | 0.541 | -0.1% |  |
| fetch_rps | 500 | 500 | +0.0% |  | 500 | -0.0% |  | 500 | +0.0% |  |
| server_cpu_cores | 0.218 | 0.224 | +2.8% |  | 0.222 | +2.1% |  | 0.218 | -0.0% |  |
| server_hwm_kb | 151544 | 126668 | -16.4% |  | 138188 | -8.8% |  | 124236 | -18.0% |  |
| server_rss_max_kb | 90132 | 70048 | -22.3% |  | 83820 | -7.0% |  | 69776 | -22.6% |  |

### fetch-10@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 0.268 | 0.276 | +3.1% |  | 0.275 | +2.4% |  | 0.290 | +8.1% |  |
| fetch_p95 | 0.457 | 0.459 | +0.5% |  | 0.451 | -1.4% |  | 0.463 | +1.3% |  |
| fetch_p99 | 0.506 | 0.506 | +0.1% |  | 0.503 | -0.5% |  | 0.511 | +1.0% |  |
| fetch_rps | 1000 | 1000 | -0.0% |  | 1000 | -0.0% |  | 1000 | -0.0% |  |
| server_cpu_cores | 0.336 | 0.340 | +1.2% |  | 0.339 | +0.9% |  | 0.346 | +3.1% |  |
| server_hwm_kb | 151544 | 126668 | -16.4% |  | 138188 | -8.8% |  | 124236 | -18.0% |  |
| server_rss_max_kb | 88556 | 71944 | -18.8% |  | 86632 | -2.2% |  | 71024 | -19.8% |  |

### fetch-10@2000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 0.275 | 0.249 | -9.4% |  | 0.254 | -7.5% |  | 0.264 | -3.9% |  |
| fetch_p95 | 0.417 | 0.412 | -1.2% |  | 0.412 | -1.2% |  | 0.412 | -1.2% |  |
| fetch_p99 | 0.482 | 0.481 | -0.3% |  | 0.484 | +0.4% |  | 0.482 | +0.0% |  |
| fetch_rps | 2000 | 2000 | +0.0% |  | 2000 | +0.0% |  | 2000 | +0.0% |  |
| server_cpu_cores | 0.522 | 0.505 | -3.4% |  | 0.506 | -3.1% |  | 0.517 | -1.0% |  |
| server_hwm_kb | 151544 | 126668 | -16.4% |  | 138188 | -8.8% |  | 124236 | -18.0% |  |
| server_rss_max_kb | 90568 | 73972 | -18.3% |  | 87484 | -3.4% |  | 74740 | -17.5% |  |

### fetch-10@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 0.138 | 0.138 | +0.6% |  | 0.138 | +0.2% |  | 0.138 | +0.2% |  |
| fetch_p95 | 0.196 | 0.200 | +1.7% |  | 0.199 | +1.2% |  | 0.199 | +1.5% |  |
| fetch_p99 | 0.291 | 0.314 | +8.1% |  | 0.310 | +6.8% |  | 0.312 | +7.5% |  |
| fetch_rps | 10000 | 10000 | -0.0% |  | 10000 | +0.0% |  | 10000 | -0.0% |  |
| loadgen_cpu_cores | 1.48 | 1.48 | +0.1% |  | 1.48 | +0.0% |  | – | – |  |
| server_cpu_cores | 1.30 | 1.31 | +0.8% |  | 1.31 | +0.6% |  | 1.31 | +0.8% |  |
| server_hwm_kb | 151544 | 126668 | -16.4% |  | 138188 | -8.8% |  | 124236 | -18.0% |  |
| server_rss_max_kb | 93916 | 76296 | -18.8% |  | 92056 | -2.0% |  | 76432 | -18.6% |  |

### streams-10@100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| all_streams_max_ms | 937 | 809 | -13.7% |  | 976 | +4.2% |  | 961 | +2.6% |  |
| all_streams_p50_ms | 262 | 212 | -19.1% |  | 371 | +41.6% |  | 349 | +33.2% |  |
| changes_not_on_every_stream | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| detected_to_all_streams_max_ms | 4 | 4 | +0.0% |  | 4 | +0.0% |  | 5 | +25.0% |  |
| detected_to_all_streams_p50_ms | 2 | 2 | +0.0% |  | 2 | +0.0% |  | 2 | +0.0% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| first_payload_max_ms | 6 | 3 | -50.0% |  | 3 | -50.0% |  | 5 | -16.7% |  |
| first_payload_p50_ms | 4 | 1 | -75.0% |  | 1 | -75.0% |  | 3 | -25.0% |  |
| poll_wait_max_ms | 934 | 807 | -13.6% |  | 974 | +4.3% |  | 959 | +2.7% |  |
| poll_wait_p50_ms | 259 | 209 | -19.3% |  | 369 | +42.5% |  | 344 | +32.8% |  |
| propagation_max_ms | 937 | 809 | -13.7% |  | 976 | +4.2% |  | 961 | +2.6% |  |
| propagation_p50_ms | 407 | 287 | -29.5% |  | 514 | +26.3% |  | 448 | +10.2% |  |
| propagation_p95_ms | 936 | 809 | -13.6% |  | 975 | +4.2% |  | 961 | +2.7% |  |
| server_cpu_cores | 0.003 | 0.003 | +0.0% |  | 0.003 | +0.0% |  | 0.003 | -0.0% |  |
| server_hwm_kb | 151544 | 126668 | -16.4% |  | 138188 | -8.8% |  | 124236 | -18.0% |  |
| server_rss_max_kb | 94800 | 77740 | -18.0% |  | 93148 | -1.7% |  | 74364 | -21.6% |  |
| stream_errors | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| updates_received | 800 | 800 | +0.0% |  | 800 | +0.0% |  | 800 | +0.0% |  |

### startup/sync-10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| idle_rss_kb | 147392 | 135376 | -8.2% |  | 146644 | -0.5% |  | 128624 | -12.7% |  |
| ready_ms | 1172 | 871 | -25.6% |  | 1222 | +4.3% |  | 869 | -25.8% |  |

### fetch-10000@5

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 19.72 | 19.66 | -0.3% |  | 19.57 | -0.7% |  | 19.98 | +1.3% |  |
| fetch_p95 | 22.98 | 22.75 | -1.0% |  | 22.71 | -1.1% |  | 22.95 | -0.1% |  |
| fetch_p99 | 24.09 | 29.36 | +21.9% |  | 23.14 | -4.0% |  | 23.31 | -3.2% |  |
| fetch_rps | 5.05 | 5.05 | +0.0% |  | 5.05 | +0.0% |  | 5 | -1.0% |  |
| loadgen_cpu_cores | 0.119 | – | – |  | – | – |  | – | – |  |
| server_cpu_cores | 0.123 | 0.123 | +0.4% |  | 0.122 | -0.4% |  | 0.123 | -0.0% |  |
| server_hwm_kb | 217024 | 199312 | -8.2% |  | 212940 | -1.9% |  | 193856 | -10.7% |  |
| server_rss_max_kb | 217532 | 199792 | -8.2% |  | 213236 | -2.0% |  | 194256 | -10.7% |  |

### fetch-10000@10

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 19.80 | 19.99 | +1.0% |  | 19.87 | +0.4% |  | 20.06 | +1.3% |  |
| fetch_p95 | 23.67 | 23.17 | -2.1% |  | 22.97 | -3.0% |  | 23.02 | -2.7% |  |
| fetch_p99 | 27.44 | 27.68 | +0.9% |  | 25.34 | -7.7% |  | 26.34 | -4.0% |  |
| fetch_rps | 10.05 | 10.05 | +0.0% |  | 10 | -0.5% |  | 10.05 | +0.0% |  |
| loadgen_cpu_cores | – | 0.228 | – |  | – | – |  | – | – |  |
| server_cpu_cores | 0.239 | 0.247 | +3.3% |  | 0.244 | +2.1% |  | 0.248 | +3.8% |  |
| server_hwm_kb | 219236 | 199672 | -8.9% |  | 215724 | -1.6% |  | 197300 | -10.0% |  |
| server_rss_max_kb | 219688 | 200136 | -8.9% |  | 216096 | -1.6% |  | 196596 | -10.5% |  |

### fetch-10000@20

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_error_rate | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| fetch_p50 | 19.81 | 19.81 | +0.0% |  | 19.58 | -1.1% |  | 19.85 | +0.2% |  |
| fetch_p95 | 22.92 | 22.87 | -0.2% |  | 22.83 | -0.4% |  | 23.01 | +0.4% |  |
| fetch_p99 | 23.92 | 24.10 | +0.8% |  | 24.06 | +0.6% |  | 24.12 | +0.8% |  |
| fetch_rps | 20 | 20.05 | +0.3% |  | 20.05 | +0.3% |  | 20.05 | +0.3% |  |
| loadgen_cpu_cores | – | – | – |  | – | – |  | 0.457 | – |  |
| server_cpu_cores | 0.478 | 0.490 | +2.4% |  | 0.484 | +1.1% |  | 0.490 | +2.5% |  |
| server_hwm_kb | 224800 | 202748 | -9.8% |  | 216188 | -3.8% |  | 200524 | -10.8% |  |
| server_rss_max_kb | 223540 | 202948 | -9.2% |  | 216456 | -3.2% |  | 199940 | -10.6% |  |

### streams-10000@20

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| all_streams_max_ms | 1377 | 1389 | +0.9% |  | 1064 | -22.7% |  | 979 | -28.9% |  |
| all_streams_p50_ms | 796 | 1018 | +27.9% |  | 755 | -5.2% |  | 570 | -28.4% |  |
| changes_not_on_every_stream | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| detected_to_all_streams_max_ms | 396 | 415 | +4.8% |  | 406 | +2.5% |  | 424 | +7.1% |  |
| detected_to_all_streams_p50_ms | 385 | 390 | +1.3% |  | 397 | +3.1% |  | 387 | +0.5% |  |
| dropped_iterations | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| first_payload_max_ms | 167 | 158 | -5.4% |  | 160 | -4.2% |  | 163 | -2.4% |  |
| first_payload_p50_ms | 126 | 132 | +4.8% |  | 134 | +6.4% |  | 140 | +11.2% |  |
| poll_wait_max_ms | 999 | 994 | -0.5% |  | 663 | -33.6% |  | 613 | -38.6% |  |
| poll_wait_p50_ms | 411 | 619 | +50.6% |  | 368 | -10.5% |  | 181 | -56.0% |  |
| propagation_max_ms | 1377 | 1389 | +0.9% |  | 1064 | -22.7% |  | 979 | -28.9% |  |
| propagation_p50_ms | 868 | 1046 | +20.4% |  | 724 | -16.6% |  | 542 | -37.5% |  |
| propagation_p95_ms | 1362 | 1375 | +1.0% |  | 1030 | -24.4% |  | 944 | -30.7% |  |
| server_cpu_cores | 0.388 | 0.393 | +1.4% |  | 0.340 | -12.4% |  | 0.393 | +1.3% |  |
| server_hwm_kb | 530700 | 529808 | -0.2% |  | 551724 | +4.0% |  | 546416 | +3.0% |  |
| server_rss_max_kb | 530996 | 529020 | -0.4% |  | 551956 | +3.9% |  | 545864 | +2.8% |  |
| stream_errors | 0 | 0 | 0% |  | 0 | 0% |  | 0 | 0% |  |
| updates_received | 160 | 160 | +0.0% |  | 140 | -12.5% |  | 160 | +0.0% |  |

### resync-full-10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| changed_request_max_ms | 507 | 505 | -0.2% |  | 8221 | +1523.1% |  | 497 | -2.0% |  |
| changed_request_p50_ms | 492 | 485 | -1.4% |  | 8007 | +1527.1% |  | 486 | -1.3% |  |
| detected_to_served_max_ms | 1573 | 1554 | -1.2% |  | 16544 | +951.7% |  | 1581 | +0.5% |  |
| detected_to_served_p50_ms | 1136 | 924 | -18.7% |  | 11103 | +877.4% |  | 1010 | -11.1% |  |
| hwm_kb | 530700 | 529808 | -0.2% |  | 551724 | +4.0% |  | 546416 | +3.0% |  |
| poll_wait_max_ms | 960 | 950 | -1.0% |  | 993 | +3.4% |  | 938 | -2.3% |  |
| poll_wait_p50_ms | 552 | 489 | -11.4% |  | 670 | +21.4% |  | 567 | +2.7% |  |
| rss_after_kb | 287732 | 255676 | -11.1% |  | 314740 | +9.4% |  | 311596 | +8.3% |  |
| rss_before_kb | 288236 | 271328 | -5.9% |  | 362272 | +25.7% |  | 277588 | -3.7% |  |
| steady_request_max_ms | 328 | 338 | +3.0% |  | 331 | +1.1% |  | 343 | +4.6% |  |
| steady_request_p50_ms | 317 | 327 | +3.3% |  | 321 | +1.5% |  | 332 | +4.7% |  |
| write_to_served_max_ms | 1960 | 2043 | +4.2% |  | 16903 | +762.4% |  | 1941 | -1.0% |  |
| write_to_served_p50_ms | 1667 | 1638 | -1.7% |  | 11868 | +611.9% |  | 1621 | -2.8% |  |

### resync-incremental-10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-strict | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|---|---|---|
| changed_request_max_ms | 325 | 337 | +3.8% |  | 346 | +6.6% |  | 393 | +21.1% |  |
| changed_request_p50_ms | 312 | 322 | +3.1% |  | 321 | +2.8% |  | 335 | +7.2% |  |
| detected_to_served_max_ms | 1450 | 1599 | +10.3% |  | 1548 | +6.8% |  | 1435 | -1.0% |  |
| detected_to_served_p50_ms | 726 | 684 | -5.8% |  | 775 | +6.7% |  | 872 | +20.1% |  |
| hwm_kb | 530700 | 529808 | -0.2% |  | 551724 | +4.0% |  | 546416 | +3.0% |  |
| poll_wait_max_ms | 962 | 892 | -7.3% |  | 951 | -1.1% |  | 919 | -4.5% |  |
| poll_wait_p50_ms | 546 | 524 | -4.0% |  | 290 | -46.9% |  | 630 | +15.4% |  |
| rss_after_kb | 326256 | 296440 | -9.1% |  | 325728 | -0.2% |  | 272604 | -16.4% |  |
| rss_before_kb | 278712 | 285564 | +2.5% |  | 326652 | +17.2% |  | 286356 | +2.7% |  |
| steady_request_max_ms | 326 | 335 | +2.6% |  | 336 | +2.9% |  | 341 | +4.7% |  |
| steady_request_p50_ms | 320 | 326 | +2.0% |  | 325 | +1.6% |  | 333 | +4.0% |  |
| write_to_served_max_ms | 1705 | 1763 | +3.4% |  | 1757 | +3.0% |  | 1818 | +6.6% |  |
| write_to_served_p50_ms | 1335 | 1447 | +8.4% |  | 1052 | -21.2% |  | 1427 | +6.9% |  |

## Full tables, second pass of OFREP bulk (disturbed)

Median across rounds, range min..max in brackets.
Δ is each build against flagd-wasm030; "worse"/"better" only when the ranges of two rounds or more do not overlap, "overlap" otherwise.

### Second pass: size

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| binary_bytes | 37388593 | 38075144 | +1.8% |  | 38075144 | +1.8% |  |

### Second pass: startup/eval-100

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| idle_rss_kb | 63816 [63240..64392] | 49066 [49060..49072] | -23.1% | better | 48800 [48796..48804] | -23.5% | better |
| ready_ms | 1060 [1023..1098] | 776 [772..779] | -26.8% | better | 776 [768..784] | -26.8% | better |

### Second pass: ofrep-bulk@200

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_error_rate | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_p50 | 0.495 [0.491..0.499] | 0.505 [0.502..0.508] | +1.9% | **worse** | 0.503 [0.503..0.503] | +1.5% | **worse** |
| ofrep_p95 | 0.632 [0.626..0.639] | 0.672 [0.670..0.674] | +6.3% | **worse** | 0.671 [0.671..0.671] | +6.1% | **worse** |
| ofrep_p99 | 0.798 [0.772..0.824] | 1.03 [1.03..1.04] | +29.2% | **worse** | 0.975 [0.965..0.985] | +22.2% | **worse** |
| ofrep_rps | 200 [200..200] | 200 [200..200] | +0.0% |  | 200 [200..200] | +0.0% |  |
| server_cpu_cores | 0.112 [0.111..0.113] | 0.125 [0.124..0.126] | +11.6% | **worse** | 0.124 [0.124..0.124] | +10.5% | **worse** |
| server_hwm_kb | 151320 [150520..152120] | 125356 [123532..127180] | -17.2% | better | 124172 [122956..125388] | -17.9% | better |
| server_rss_max_kb | 87096 [86720..87472] | 59784 [59712..59856] | -31.4% | better | 59484 [59452..59516] | -31.7% | better |

### Second pass: ofrep-bulk@500

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_error_rate | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_p50 | 0.470 [0.469..0.471] | 0.474 [0.474..0.474] | +0.9% | **worse** | 0.475 [0.474..0.475] | +1.0% | **worse** |
| ofrep_p95 | 0.590 [0.589..0.591] | 0.613 [0.612..0.613] | +3.8% | **worse** | 0.615 [0.610..0.620] | +4.3% | **worse** |
| ofrep_p99 | 0.772 [0.753..0.792] | 0.932 [0.917..0.947] | +20.8% | **worse** | 0.931 [0.919..0.944] | +20.6% | **worse** |
| ofrep_rps | 500 [500..500] | 500 [500..500] | +0.0% |  | 500 [500..500] | +0.0% |  |
| server_cpu_cores | 0.266 [0.266..0.266] | 0.286 [0.285..0.287] | +7.6% | **worse** | 0.290 [0.287..0.293] | +9.0% | **worse** |
| server_hwm_kb | 151320 [150520..152120] | 125356 [123532..127180] | -17.2% | better | 124172 [122956..125388] | -17.9% | better |
| server_rss_max_kb | 84630 [79296..89964] | 62450 [62416..62484] | -26.2% | better | 60860 [59732..61988] | -28.1% | better |

### Second pass: ofrep-bulk@1000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| dropped_iterations | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_error_rate | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_p50 | 0.424 [0.421..0.426] | 0.414 [0.412..0.416] | -2.3% | better | 0.423 [0.423..0.424] | -0.2% | overlap |
| ofrep_p95 | 0.574 [0.571..0.576] | 0.595 [0.595..0.596] | +3.8% | **worse** | 0.600 [0.599..0.602] | +4.6% | **worse** |
| ofrep_p99 | 0.741 [0.736..0.745] | 0.898 [0.883..0.913] | +21.2% | **worse** | 0.892 [0.880..0.904] | +20.4% | **worse** |
| ofrep_rps | 1000 [1000..1000] | 1000 [1000..1000] | -0.0% |  | 1000 [1000..1000] | -0.0% |  |
| server_cpu_cores | 0.459 [0.457..0.462] | 0.490 [0.488..0.492] | +6.7% | **worse** | 0.493 [0.491..0.494] | +7.2% | **worse** |
| server_hwm_kb | 151320 [150520..152120] | 125356 [123532..127180] | -17.2% | better | 124172 [122956..125388] | -17.9% | better |
| server_rss_max_kb | 87620 [84316..90924] | 62584 [62556..62612] | -28.6% | better | 62512 [62240..62784] | -28.7% | better |

### Second pass: ofrep-bulk@10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| dropped_iterations | 1187 [697..1677] | 1410 [1131..1688] | +18.7% | overlap | 1309 [1233..1385] | +10.3% | overlap |
| loadgen_cpu_cores | 1.19 [1.17..1.21] | 1.23 [1.22..1.23] | +2.8% |  | 1.22 [1.22..1.22] | +2.2% |  |
| ofrep_error_rate | 0 [0..0] | 0 [0..0] | 0% | overlap | 0 [0..0] | 0% | overlap |
| ofrep_p50 | 0.260 [0.253..0.268] | 0.438 [0.410..0.467] | +68.3% | **worse** | 0.424 [0.423..0.425] | +62.8% | **worse** |
| ofrep_p95 | 1.21 [1.04..1.38] | 1.31 [1.21..1.41] | +8.0% | overlap | 1.31 [1.28..1.35] | +8.5% | overlap |
| ofrep_p99 | 6.81 [1.72..11.91] | 4.75 [3.10..6.40] | -30.3% | overlap | 5.11 [4.42..5.80] | -25.0% | overlap |
| ofrep_rps | 9972 [9944..10000] | 9970 [9958..9981] | -0.0% |  | 9972 [9971..9974] | +0.0% |  |
| server_cpu_cores | 2.71 [2.66..2.75] | 3.05 [3.01..3.10] | +12.8% | **worse** | 3.02 [3.02..3.03] | +11.5% | **worse** |
| server_hwm_kb | 151320 [150520..152120] | 125356 [123532..127180] | -17.2% | better | 124172 [122956..125388] | -17.9% | better |
| server_rss_max_kb | 114722 [103384..126060] | 96040 [94588..97492] | -16.3% | better | 90406 [88784..92028] | -21.2% | better |

### Second pass: startup/sync-10

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| idle_rss_kb | 62032 [61976..62088] | 47510 [47464..47556] | -23.4% | better | 47450 [47344..47556] | -23.5% | better |
| ready_ms | 1159 [1154..1164] | 818 [818..819] | -29.4% | better | 913 [826..1000] | -21.3% | better |

### Second pass: startup/sync-10000

| metric | flagd-wasm030 | flagd-wasm040-permissive | Δ | | flagd-wasm040-off | Δ | |
|---|---|---|---|---|---|---|---|
| idle_rss_kb | 144188 [142104..146272] | 127104 [125524..128684] | -11.8% | better | 129788 [129716..129860] | -10.0% | better |
| ready_ms | 1304 [1303..1305] | 965 [964..966] | -26.0% | better | 966 [965..967] | -25.9% | better |
