---
description: The experimental WASM evaluator for flagd's configuration format, its two distributions and where its answers differ
---

# The WASM evaluator (experimental)

`evaluator/flagd-wasm` is an evaluator for flagd's configuration format that evaluates each flag with [flagd-evaluator](https://github.com/open-feature/flagd-evaluator) `go/v0.2.0`: flagd's evaluation core compiled to WebAssembly and run on wazero, in pure Go, without cgo (FR-064).
It is experimental: no standard distribution lists it, and nothing is released for it.

## Two distributions

| Distribution | Manifest | Differs from |
|--------------|----------|--------------|
| flagd-minimal-wasm | `distributions/flagd-minimal-wasm/manifest.yaml` | flagd-minimal, only in the evaluator module |
| flagd-testbed-wasm | `distributions/flagd-testbed-wasm/manifest.yaml` | flagd-testbed, only in the evaluator module |

The evaluator replaces `evaluator/flagd` in a manifest: a distribution has one evaluator per configuration format, and both evaluate the format `flagd`.
The other distributions do not change and do not link flagd-evaluator.

```bash
(cd builder && go build -o ../bin/relay-builder ./cmd/relay-builder)
GOWORK=off bin/relay-builder --manifest distributions/flagd-minimal-wasm/manifest.yaml
podman build -f distributions/flagd-testbed/Dockerfile --build-arg DIST=flagd-testbed-wasm -t flagd-testbed-wasm:local .
```

## What the relay keeps

Everything before the rule engine stays as it is: flagd's configuration format (`configformat/flagd`) with its validation, the store, selectors, source priority, flag sets, merging, the bulk rules and flag sync.

For each request the relay reads the flag from the store, with the request's selector or, without one, from the highest-priority source.
The relay answers `FLAG_NOT_FOUND` and disabled flags itself, as `evaluator/flagd` does, and adds the metadata the store returns with the flag and the flag's own metadata, also to error results, which flagd-evaluator returns without metadata for the host to fill.
flagd-evaluator is handed that one flag and picks the variant, the reason and the flag's metadata.
The value is the store record's value of that variant, and the mapping to a result (`TYPE_MISMATCH`, the bulk rules' types, the error messages) is `evaluator/flagd`'s.

flagd-evaluator runs in its permissive validation mode, because validation is the configuration format's.

## Prepared flags

flagd's configuration format stores a fingerprint per flag.
The evaluator keeps each flag's prepared form (flagd-evaluator's `PrepareFlags`) under that fingerprint, prepares a flag the first time a request reaches it, and reuses the prepared form until the flag changes.
After every change of the store's flags it forgets (`Forget`) the prepared forms whose fingerprint no flagd document lists any more, unless a prepared form still in use shares the compiled entry.
One evaluator serves every source, flag set and selector of the store.

The evaluator holds a pool of WebAssembly instances and a goroutine that watches the store; the runtime closes it at shutdown.
It is not built or tested under FIPS 140-3 (`test-fips` does not run it), and no image of it is scanned or published.

## Start-up and the compilation cache

At every start the evaluator compiles flagd-evaluator's WebAssembly module to machine code with wazero's optimizing compiler, before the distribution serves anything.
That compilation is the WASM distributions' start-up time (about one to two seconds, whatever the flag count), and the garbage it leaves takes most of their idle memory until the Go runtime collects it.

The setting `compilationCacheDir` keeps the compiled module in a directory across restarts, so that only the first start compiles:

```yaml
# the configuration file of flagd start --config
evaluator-settings:
  flagd-wasm:
    compilationCacheDir: /var/cache/flagd/wasm
```

Without the setting nothing changes: the module is compiled in memory and nothing is written to disk.
A damaged or foreign entry (another wazero version, a truncated or altered file) is not run: the evaluator compiles again, as without the cache, but leaves the entry in place, so every later start compiles too. If starts stay slow with the setting, delete the directory's contents; the next start writes them again.
With it, a missing directory is created with mode 0700, the first start writes the compiled module (about 16 MB) there, and later starts load it instead of compiling.
Measured on flagd-minimal-wasm with 100 flags, 4 cores pinned, 5 starts each: ready after 1.5 to 2.3 s on the first start and 63 to 78 ms on later starts, with 62 to 64 MB resident after 5 s idle instead of about 155 MB.

!!! warning "The directory holds code the relay executes"
    wazero runs the machine code it finds in the directory without compiling it again.
    Anyone who can write to the directory can make the relay run their code.
    The evaluator therefore refuses to start when the directory, or anything already in it (wazero's version subdirectory and its cache files), is a symbolic link, is not a directory where a directory is expected, is writable by its group or by others, or is not owned by the user the relay runs as.
    Group and other read and search bits are accepted: a 0750 directory is fine, since nothing in it may be writable by the group either.
    Do not point it at a shared or world-writable location such as `/tmp`, and do not share it between services that run as different users.
    The setting is supported on Unix systems only.

    What the check does not cover:

    - The parents of the directory. A symbolic link in a parent component (`/srv/link/cache` with `link` pointing elsewhere) is followed, and a world-writable parent is not refused. Use a path without symbolic links whose parents only trusted users can write to.
    - Changes after the check. The directory is checked once at startup; wazero opens its files by name at startup and whenever it writes a new entry. Whoever can write to a parent can swap the directory or an entry in between.
    - ACLs, sticky bits and bind mounts: only the owner and the mode bits are read.

`evaluator-settings` holds the settings of the evaluators a distribution lists, keyed by the evaluator's type; settings for an evaluator the distribution does not list stop startup.

## Differences from evaluator/flagd

The tests compare the two evaluators on the same flags:

- the evaluator contract (`evaluatortest`) and the testbed's evaluator suite (`test/evaluator-testkit`, every scenario the JsonLogic evaluator runs) pass unchanged;
- `evaluator/flagd`'s typed characterization, run against the WASM evaluator, differs in the lines `evaluator/flagd-wasm/testdata/typed_characterization.diff` lists: of the five calls with a context holding NaN, four answer `INVALID_CONTEXT` and one (the fractional flag) resolves;
- `TestWASMEvaluatorDifferences` resolves probe flags (sem_ver `^` and `~`, operators given invalid input, fractional bucketing, arithmetic, failing rules, `resolve`, `$`-prefixed metadata keys, disabled flags) through both evaluators, and `test/evaluator-testkit/testdata/flagd_wasm_differences.golden` lists every probe that differs.

Every difference the tests found:

| Case | evaluator/flagd | flagd-evaluator (WASM) | Cause |
|------|-----------------|------------------------|-------|
| Arithmetic (`+ - * / %`) on a context value that is missing | `ERROR` / `PARSE_ERROR` | the missing value counts as `0`, the rule resolves | flagd-evaluator takes `null` as `0` in arithmetic |
| Arithmetic on a non-numeric string | the string counts as `0`, the rule resolves | `ERROR` / `PARSE_ERROR` | flagd-evaluator fails a non-numeric operand |
| `==` between a number and a non-numeric string (`{"==": [11, "never"]}`) | `false`, the rule resolves | `ERROR` / `PARSE_ERROR` | flagd-evaluator's loose equality fails on the non-numeric string |
| A context value JSON cannot hold (`NaN`, `±Inf`) in a key the rule reads | `ERROR` / `GENERAL` | `ERROR` / `INVALID_CONTEXT` | flagd-evaluator serializes the context on the host and reports `INVALID_CONTEXT` |
| A context value JSON cannot hold in a key the rule does not read | `ERROR` / `GENERAL` | the rule resolves | flagd-evaluator sends only the context keys the rule reads |

Cases the probes cover where both evaluators answer the same: sem_ver `^` and `~` (including pre-releases, `0.x` and versions below the target), `sem_ver`, `starts_with` and `ends_with` given invalid input, fractional bucketing (by `targetingKey`, by an expression, without a targeting key), `resolve` with a reason and metadata, `$`-prefixed keys in the flag's and the flag set's metadata, the metadata of error results, `$flagd.timestamp`, and disabled flags (the relay answers those before flagd-evaluator).

A flag that flagd-evaluator cannot prepare resolves to `ERROR` / `PARSE_ERROR`, and the evaluator logs why; no test found such a flag among the ones flagd's configuration format accepts.
