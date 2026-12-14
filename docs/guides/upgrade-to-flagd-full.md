# Upgrading to flagd-full

flagd-full is the flagd that the relay builder builds from `distributions/flagd-full/manifest.yaml`.
It is a drop-in replacement for the flagd you run today: you keep the start command, the configuration file, the environment variables, the ports and the image name.
This guide lists what stays the same, the few behaviours that changed, and how to roll back.

Each change says why it differs from released flagd. A **correctness fix** corrects behaviour that is a bug or reports something untrue. A **security fix** stops a leak of a secret or leaves no resource unbounded. A **deliberate deviation** is a choice: released flagd's behaviour is defensible and the relay chose differently on purpose.

## What stays the same

- **Start command, flags, configuration keys and environment variables:** the same names, defaults and order of precedence.
- **Ports, endpoints, payloads and headers:** flag evaluation (ConnectRPC v1, v2 and the legacy service), OFREP (single, bulk, `304` and event stream), flag sync and the management paths keep their addresses and shapes.
- **Sources:** `file:`, `http://`, `https://`, `grpc://`, `grpcs://`, the custom gRPC name-resolution scheme, `gs://`, `azblob://`, `s3://` and `core.openfeature.dev/`.
    When several sources define the same flag key, the source given later overrides the earlier one.
- **Metrics and spans:** the same names, attributes and buckets, and one evaluation span per evaluation request.
- **`flagd version`:** the output is byte-identical to today's.
    Use `flagd version --verbose` to see that the running binary is flagd-full and which manifest version it was built from.
- **Image and binaries:** the image stays `ghcr.io/open-feature/flagd`, with the tags `<version>` and `latest`.
    The binary archives keep today's names, `flagd_<version>_<OS>_<arch>`, and the same contents.
    The FIPS archives and `-fips` tags are no longer published (below).
- **Startup time:** flagd-full reaches readiness within 10% of today's flagd with the same sources.
- **Settings that today's flagd accepts only for compatibility**, such as the keep-alive settings of the flag sync service endpoint, are accepted and ignored.

An upgrade-test in this repository runs the flagd release it pins (today flagd v0.19.0) and flagd-full side by side with the same configuration and requests, and fails on any difference that is not listed below.

## What changed

Every item below was a decision of the project lead.
The first group can break a setup that works today.

### Could break a setup that works today

#### A failed first fetch or connect no longer exits flagd

**Deliberate deviation.** Released flagd exits on purpose so that the supervisor restarts it; the relay stays up and not ready.

When a source cannot be fetched or connected at startup, flagd now stays up, keeps retrying and reports not ready on `/readyz`.
Before, flagd exited with code 1.
If you relied on the exit to restart a container, use the readiness probe instead.

#### An unbuildable telemetry configuration stops startup

**Deliberate deviation.** Logging the error and running without telemetry is defensible and what flagd does; the relay stops on purpose, so that a typo in an exporter does not leave a flagd that nobody can observe.

When the telemetry configuration cannot be built, flagd stops at startup.
From flagd's command line that is an unknown value of `OTEL_TRACES_EXPORTER` or `OTEL_METRICS_EXPORTER`.
Before, flagd logged the error and ran without telemetry.
An unreachable collector does not stop startup, today or before, because the exporters connect lazily.
Correct the exporter variables, or remove them.

#### Invalid blob URL options or Azure variables stop startup

**Correctness fix.** Released flagd starts and never becomes ready, which hides the misconfiguration.

Invalid options in a `gs://`, `azblob://` or `s3://` URL, or invalid Azure variables, stop flagd at startup.
Before, flagd started and never became ready.

#### `awssdk=v1` on an `s3://` source stops startup

**Deliberate deviation.** The relay's native client is AWS SDK v2 only, a choice.

The `s3://` source uses AWS SDK v2 only.
Remove `awssdk=v1` from the URL.

#### `event-sinks`, `middleware` and `endpoint-settings` in the configuration file are no longer ignored

**Deliberate deviation.** Released flagd ignores these keys; the relay gives them a meaning because it has the extension points.

The keys `event-sinks`, `middleware` and `endpoint-settings` of flagd's configuration file used to be ignored, like any key flagd does not know.
They now configure the components a distribution contains besides its official ones: event sinks, middleware and the service endpoints of extensions.
An entry names its component with `type`, and the other keys are that component's settings.
An entry whose type the distribution lacks makes it stop at startup, with an error that names the type and lists what the distribution has.
flagd-full has the `webhook` event sink and the `event-collector` service endpoint, and no middleware, so a `middleware` entry always stops it, and so does an `event-sinks` entry of another type.
`endpoint-settings` also stops startup when it holds `flag-evaluation`, `flag-sync` or `ofrep`: the settings of those endpoints are the flags of `flagd start`.
The keys are matched as written, in lower case; `Event-Sinks` is still ignored, as every unknown key is.
A file that holds the keys with no entries, as `event-sinks: []`, starts as before.
If your configuration file has these keys for another purpose, remove them before you upgrade.

#### flagd-full links two more modules and the `event-collector` key is no longer ignored

**Deliberate deviation.** A consequence of event export being part of the relay's flagd-full.

flagd-full now contains the webhook event sink, `eventsink/webhook`, and the event collector, `service/event-collector`, so `go version -m` and the SBOM list two more modules.
Neither does anything until you configure it: the sink subscribes to nothing without an `event-sinks` entry, and the collector opens no port.
The `event-collector` key of the configuration file used to be ignored. Now `event-collector: {port: 8017}` opens the collector's port, and an unknown setting under it stops startup with an error that names it.
The collector takes `--cors-origin`, `--max-request-body` and `--max-request-header` as OFREP does; a setting under `event-collector` or `endpoint-settings` wins over a flag.
If your configuration file has an `event-collector` key for another purpose, remove it before you upgrade.

#### A `grpc` object on a source is read and validated

**Deliberate deviation.** New opt-in source settings that released flagd ignores.

A key named `grpc` on a source used to be ignored, like any key flagd does not know.
It now holds the opt-in settings of a `grpc` source ([syncing from an upstream flag sync endpoint](../relay/grpc-source.md)).
flagd stops at startup, naming the source, when the object holds an unknown key, a value of the wrong type or an invalid setting, or sits on a source whose provider is not `grpc`.
Keys named as the flagd providers document them, such as `keepAliveTime`, set directly on a source, stay ignored.
If a source carries a `grpc` key for another purpose, remove it before you upgrade.

#### FIPS archives and images are not published; build one with the builder

**Deliberate deviation.** The relay publishes no FIPS build and documents how to build one (C-009).

Today's flagd publishes a FIPS 140-3 variant of flagd and flagd-proxy: the archives `flagd-fips_<version>_<OS>_<arch>` and `flagd-proxy-fips_<version>_<OS>_<arch>`, and the image tags `<version>-fips` and `latest-fips`.
The relay's releases publish none of them, for flagd-full or any other distribution.
If you run the FIPS build, build flagd-full, or the distribution you need, as a FIPS binary or image with the relay builder, as [Build a FIPS distribution](../relay/fips.md) shows, and verify it there before you upgrade.
The crypto boundary and the TLS restrictions are those of today's FIPS build; CI does not verify a FIPS build.

#### `$ref`s that expand the document beyond 64 MiB are rejected

**Security fix.** Unbounded expansion of references is a way to exhaust memory with a small document.

Today's flagd expands references without bound: a chain of evaluators that each refer to the previous one twice grows the document by a factor of two per level.
The relay rejects references that expand the document beyond 64 MiB, measured as marshalled, as a broken `$evaluators`, with a reason that names the limit; the source keeps its previous flags.
Reference a shared evaluator fewer times.
A `$ref` to an evaluator that does not exist, and a cycle of references, are still accepted and left in the targeting, as in flagd; the flags that use them fail at evaluation, and the relay logs one warning that names each.

#### Configured headers, `Authorization` and the OAuth token go only to the source's own host on a redirect

**Security fix.** The configured secrets must not reach a host the operator did not configure; sending them on is a leak.

An `http` source sends its configured headers, its `Authorization` header and its OAuth token to the host of the source only.
When the upstream redirects to another host, to a subdomain of the source's host, or from https to http on the same host, the request that follows goes out without them.
A redirect to another port of the same host keeps them.
Redirects are still followed.
Before, flagd sent the configured headers and the OAuth token on every redirect, and `Authorization` to a subdomain or over http on the same host.
A source whose upstream redirects to a subdomain stops authenticating: configure the source with the URI it redirects to.

#### The gRPC health check follows `/readyz`

**Correctness fix.** Released flagd reports `SERVING` when it is not ready, which is untrue.

The standard gRPC health service on the management port answered `SERVING` at all times.
It now answers `NOT_SERVING` for the service `""` while `/readyz` answers 412: before every source has delivered and while flagd shuts down.
The service names it knows are unchanged, and so are the answers for unknown names.
A Kubernetes `grpc` readiness probe now keeps the pod out of rotation until flagd is ready.
With a slow source the pod stays unready, and is not restarted, because a failing readiness probe does not restart a pod.
If you use that probe as a liveness probe, switch it to `/healthz`, or flagd is restarted while a source is slow.

#### The systemd unit runs flagd as an unprivileged, sandboxed user

**Security fix.** Released flagd's unit runs as root with no sandbox; a flag daemon needs none of it.

`systemd/flagd.service` now sets `DynamicUser=yes`, `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp=yes` and `ReadOnlyPaths=/etc/flagd`.
flagd runs as a user that systemd creates for the service, reads the flag configuration in `/etc/flagd` and writes nowhere.
`make install` installs the unit and the configuration with mode 0644 so that this user can read them.
A flag file that only root can read, a source outside `/etc/flagd` that the user cannot read (a path under `/home` is hidden), or a port below 1024 stops working.
Make the file readable, move it under `/etc/flagd`, or override the unit with `systemctl edit flagd`.
A unit you installed earlier is not changed until you install the new one and then run `systemctl daemon-reload && systemctl restart flagd`: until then flagd keeps running as root.

### Visible to clients, unlikely to break them

#### Flag sync's `Last-Modified` moves only on a configuration change

**Correctness fix.** Released flagd moves the header on every reload, which says the configuration changed when it did not.

The `Last-Modified` of the flag sync service endpoint changes when the flag configuration changes, and not on every reload.

#### Idle evaluation and OFREP connections stay open for up to 5 minutes

**Correctness fix.** Released flagd closes idle connections after 5 s by accident of Go's defaults, and the flag sync endpoint already fixed that (#1998).

flagd closes an idle connection of the evaluation endpoint (HTTP/2 over TLS) and of OFREP (HTTP/1.1 keep-alive) after 5 seconds, so clients that wait between requests reconnect.
Now such a connection stays open for up to 5 minutes, as on the flag sync endpoint.
Plaintext HTTP/2 on the evaluation endpoint already behaved this way.
The read timeouts, which protect against slow clients, are unchanged.
A load balancer or proxy that counts on the server closing idle connections should have its own idle timeout.

#### A `file` source reloads a file that was replaced or rewritten without a newer modification time

**Correctness fix.** Released flagd's polling file watcher reports a change only when the modification time grows or the mode changes, so a rewrite that kept the time was never seen.

When flagd polls a file with `os.Stat` (the `fileinfo` watcher, which the `file` source uses by default everywhere outside Kubernetes, and whenever `fileinfo` is selected), it now also reloads the file when its size changes or when the path points to another file, such as after a rename over it.
A copy that keeps the modification time (`cp -p`, `rsync -t`) is therefore picked up, where flagd kept serving the old flags.
An in-place rewrite of the same size that also keeps the modification time is still not seen.

#### A configuration format that a source brings of its own, and that does not return, stalls only that source

**Correctness fix.** Before, every source shared one delivery loop, so one stuck delivery held back all of them.

Each source now delivers on its own goroutine, in order.
A configuration format that a source brings of its own and that blocks stalls only that source: the other sources, their readiness and their changes go on.
Sources that use flagd's configuration format, as every source of flagd-full does, still share one delivery at a time, so a flagd-full operator sees no difference.
The deliveries of one source stay in order.

#### Under `--debug`, per-request evaluation errors are logged at DEBUG without the request ID

**Deliberate deviation.** Released flagd logs a failed evaluation of a request at ERROR with the request ID; the relay logs it at DEBUG on purpose, because a client's bad request is not an error of flagd, and the typed adapter does not carry the request ID.

Without `--debug` such a request writes no line, today and before.
The response to the client does not change, and a bulk response still reports every failed flag.
An alert on those ERROR lines no longer fires; count the failed evaluations with the evaluation metrics instead.

#### Under `--debug`, the schema warning is logged once per changed document of a source

**Deliberate deviation.** Released flagd logs "flag definition does not conform to the schema; validation errors: …" on every delivery of a document that violates the schema.
That includes the same document delivered again, by a recycled gRPC stream or a poll.
Under `--debug` the relay logs it when a source delivers a document that differs from the one it delivered last.
A source that delivers the same document again logs no new warning, and the warning comes back when the document changes.
The reason: the warning is one entry of hundreds of kilobytes for a large flag set, and under `--debug` every evaluation waits on the log output while it is written.
On a throttled log sink, such as journald under podman, a stream recycled every few seconds held evaluations for seconds (#431).

Without `--debug`, nothing changes: every delivery logs the warning, as in released flagd.
The flags are accepted as before; only the repeated warning is gone.
A check that expects the warning after every recycle or poll under `--debug` now sees it once per change of the document.
To see the warning again, restart flagd or change the document.

#### A panicking HTTP handler answers 500 instead of dropping the connection

**Deliberate deviation.** Dropping the connection is `net/http`'s default and defensible; the relay answers 500 on purpose.

When a handler of a service endpoint or the management port panics, the client gets `500` with the text `internal server error`, and the panic text stays in the log, redacted and rate limited.
Before, flagd dropped the connection and the client saw EOF.

#### Panics of event sinks, fetch triggers and fetchers are contained

**Deliberate deviation.** Exiting on a panic is defensible and what flagd does; the relay contains them on purpose, at extension points flagd does not have.

A panic in an event sink, a fetch trigger or a fetcher no longer ends flagd.
It is counted in `feature_flag.flagd.panics_recovered{component}` and logged in full with its stack once, then one line a minute with the count: the sink drops its batch, the trigger runs again with a back-off, and the fetch counts as failed.
Before, a panic in such a goroutine ended the process.
A supervisor that relied on that exit to restart flagd should watch the log line or `feature_flag.flagd.panics_recovered{component}` instead: a trigger that keeps panicking leaves its source ready on its last flags until `staleAfter`, so readiness does not show it.
A panic in a configuration format still ends flagd at once, with exit code 2.

#### Source names in logs and errors carry no userinfo, query or fragment

**Security fix.** Credentials in a log line, a span, an event or a client-visible error are a leak.

A source is shown by its URI without userinfo, query and fragment: in log lines, startup errors, the `feature_flag.source` span attribute, the `source` of the configuration change event and so of the webhook body, and the flag sync "documents match" error (`InvalidArgument`, HTTP 400).
Two sources that differ only in those parts are told apart by a suffix `(source N)`, with N the position in the configuration.
Before, flagd showed the URI as configured.
The query of a blob source (`s3://bucket?region=x`) is no longer repeated in its startup errors.
The selector key does not change: a client sends `source=<uri>` as configured, credentials included.
Credentials belong in `headersFrom`, not in the URI; [Source credentials](../relay/source-credentials.md) lists the shapes whose shown name differs from the URI.

#### OFREP `flagConfigEtag` values change

**Deliberate deviation.** The values are opaque, and the relay computes them for several configuration formats.

The values are opaque, so clients that only send them back are not affected.
A change in a vendor flag format now sends a refetch event on the OFREP event stream.

#### Flag sync reads the `Flagd-Configuration-Format` header

**Deliberate deviation.** New header for vendor formats that released flagd ignores.

A flag sync request can name a configuration format in the `Flagd-Configuration-Format` header, on `SyncFlags`, `FetchAllFlags` and the `/v1/flags` route.
A request without the header, or with `flagd`, is answered as before.
Before, flagd ignored the header.
Now a value that names a configuration format the distribution lacks is answered `InvalidArgument` (HTTP 400), and the message lists the formats the distribution has.
flagd-full has flagd's own format only, so no client of flagd-full gets another format's documents.
If a client sends this header with another value, remove it.

#### Shutdown: event streams get `provider_shutdown`

**Correctness fix.** Released flagd has the `provider_shutdown` notification but calls it only after the streams are closed, so no client receives it.

On `SIGTERM`, event streams receive `provider_shutdown` and end at once, and flag sync streams end cleanly in under 2 seconds.
Shutdown can take up to about 11 seconds in total, because telemetry is flushed: see [A shutdown that does not finish ends with an error](#a-shutdown-that-does-not-finish-ends-with-an-error).
If you set a termination grace period, keep it above 11 seconds.

#### The operator source delivers `spec.flagSpec` as written

**Deliberate deviation.** The relay delivers the resource as written instead of rewriting it, a choice of the Kubernetes source.

A Kubernetes source (`core.openfeature.dev/`) delivers the `spec.flagSpec` of the resource as written, without rewriting it.

#### `flagd components` lists the components instead of failing

**Deliberate deviation.** A new command that released flagd lacks.

`flagd components` is a new command that lists the components compiled into the binary, as text or with `--output json`.
It is hidden from `flagd --help`.
A script that relied on the command failing as an unknown command now sees exit status 0.

#### Released binaries are built reproducibly

**Deliberate deviation.** A build that two people can repeat and compare is worth more to a release than the host's paths in a stack trace; released flagd stamps the run, the relay stamps the commit.

Released binaries, archives and images are built with `-trimpath -buildvcs=false`.
A stack trace names the module path (`github.com/open-feature/flagd/core/pkg/...`) in place of the path on the build host.
`go version -m` shows `-trimpath=true` and no longer lists the `-ldflags` setting or the `vcs.*` settings, which scanners and SBOM tools may read from a binary.
`flagd version` prints the day of the release commit as its build date, in the same format, where it printed the day of the release run.
Nothing else changes: the version and the commit are still stamped, and a build outside the release keeps today's flags.

### Fixes for failure cases

#### A file read or decode error keeps the current flags

**Correctness fix.** Released flagd replaces the flags with an empty configuration, which serves wrong defaults.

When a `file:` source cannot be read or decoded, flagd keeps serving the flags it has.
Before, it replaced them with an empty configuration.

#### A closed file watch reconnects

**Deliberate deviation.** Released flagd exits on purpose so that the supervisor restarts it; the relay reconnects instead.

When the watch on a `file:` source closes, flagd reconnects.
Before, flagd exited.

#### Unchanged file content is not delivered again

**Correctness fix.** Released flagd delivers and counts content that did not change.

A `file:` source delivers a configuration only when its content changed.
The file metrics count an empty file's `{}` and skip unchanged content.

#### An empty blob object is skipped with a warning

**Deliberate deviation.** Released flagd keeps the flags and logs an error; the relay treats an empty object as no change, as an empty `http` body is.

An empty `gs://`, `azblob://` or `s3://` object, or one that holds only whitespace or a byte order mark, delivers nothing and keeps the flags, as an empty `http` body does.
Released flagd delivered the empty text, which the evaluator rejected with an error, and kept the flags.
Now flagd logs a warning once for the object and records no received-configuration metric and no `flagSync` error span for it.

#### Every fetch has a default deadline

**Correctness fix.** Released flagd can wait for a fetch for ever.

Every fetch of a `file:`, `http://`, `https://` or blob source has a deadline of the larger of the polling interval and 30 seconds.

#### Polling backs off after two failures

**Deliberate deviation.** Released flagd polls at the same interval however often the source fails; the relay slows down on purpose, so that a source that is down is not hit at full rate.

The first failed fetch stays on the schedule. After two failed fetches in a row, the wait doubles with each failure, up to the larger of the interval and 60 seconds, plus up to half of that as random jitter. The first success returns polling to the configured schedule.

#### `incrementalUpdates`, which is experimental and opt-in

**Deliberate deviation.** An experimental opt-in option that the relay extends to more sources.

The experimental `incrementalUpdates` option is honoured for `http`, `file` and blob sources.
It stays off unless you set it.

#### Telemetry is flushed on shutdown

**Correctness fix.** Released flagd loses what the exporters still hold.

Spans and metrics that are still buffered are exported before flagd exits.

#### A failed start stops at once

**Correctness fix.** Released flagd holds the exit for up to 5 s and logs a misleading timeout.

When an endpoint cannot open its port, or another step of the startup fails, flagd exits with that error at once.
Before, the flag sync service held the exit for up to 5 seconds and logged `timeout while waiting for all sync sources to complete their initial sync` first.
The exit code and the error are the same.

#### A SyncFlags stream sends no empty configuration at its end

**Correctness fix.** Released flagd sends `{"flags":{}}` at the end of a stream, which says the flags are gone.

When a SyncFlags stream ends, by its server-side deadline or because the client ends it, flag sync no longer sends an empty flag configuration (`{"flags":{}}`) first.
A client still connected at the deadline could receive it and drop its flags until the next stream delivered them again.
The `reason` of `feature_flag_flagd_sync_server_stream_duration_seconds` is now always `normal_close` for a stream the client ends, where it was sometimes `client_disconnect`.
When the store cannot read the flags, the stream ends with `DataLoss` instead of sending empty configurations in a loop.

#### Nested `$ref`s (an evaluator that refers to another) always resolve

**Correctness fix.** Released flagd resolves them only when its map order allows it.

Today's flagd replaces each `$ref` once, in the random order of the `$evaluators` map, so an evaluator that refers to another evaluator resolved only in some runs and otherwise failed at evaluation with a parse error.
The relay resolves references in dependency order: a nested `$ref` always resolves, and the same configuration always gives the same flags and the same document version, so repeated identical deliveries cause no change events.
An evaluator whose name contains a character that JSON escapes (`<`, `>`, `&` or a quotation mark) did not resolve in flagd and now does.
A configuration that worked only by luck now works every time; one that never used nested references behaves as before.

#### A shutdown that does not finish ends with an error

**Correctness fix.** Released flagd hangs until the container is killed.

Once flagd stops, each service endpoint has 5 seconds to end its streams and requests, even when a client has stopped reading its event stream.
A service endpoint, sync provider or the management port that has not returned within 6 seconds is logged by name (`shutdown: not stopped within 6s: service endpoint "…"`) and left behind; the event bus closes and the shutdown hooks still run, within 5 more seconds.
flagd then exits with a non-zero code. Before, such a shutdown hung until the container was killed, with nothing flushed.

## Known breaks

- **`go install github.com/open-feature/flagd/flagd@<version>` fails.**
    The `flagd/go.mod` carries local `replace` directives for the component modules, which has been so since the evaluator became its own module.
    Use the binary archives or the image, which are the supported install paths.
    Restoring `go install` needs published component modules (UC-012).

- **flagd-proxy words the error for a missing source file differently.**
    It syncs through this repository's file sync provider, so a request for a file that does not exist fails with the provider's text.
    The status code is the same; only the message differs.

## Differences from the last flagd release

flagd-full is built from this repository, which carries upstream flagd changes that no release has yet.
The upgrade test pins the release and lists what it shows of them.

- **The OFREP evaluation span carries the `feature_flag` attributes.**
    The span of an OFREP evaluation request has `feature_flag.key`, `feature_flag.provider.name` and `feature_flag.result.variant`, which flagd v0.19.0 does not set.
    Upstream change #2106; the span is otherwise the same.

## Rolling back

An upgrade changes your configuration only where an item above asks for it (an `awssdk=v1` option, an exporter variable that flagd could not build), so a rollback needs no change beyond undoing those.
Start the previous flagd release with the same command, configuration file and environment variables.
The upgrade test rolls back to the pinned release (flagd v0.19.0) on the same flag source and the same ports, and a client that keeps asking is answered by the release, by flagd-full and by the release again, and sees a flag change made while flagd-full ran once, without going back.
It checks flag evaluation over a file source; it does not roll back sources that hold state elsewhere, event streams across the switch, or a configuration that uses a feature newer than the release.

The flagd that this repository carries has upstream features that flagd v0.19.0 lacks, and no scenario of the upgrade test uses them.
A flag configuration that uses one of them does not roll back to v0.19.0 unchanged:

- the `$resolve` targeting operator (#2127);
- a `null` resolve variant and free-form reasons (#2140);
- the HTTP sync authorization header file (#2128).

Remove them from the configuration before you roll back to a release that predates them.

If the behaviour you saw is not listed above, report it to the maintainers as a compatibility defect.

## For embedders

If you import the `components` package of the `flagd` module rather than run the binary:

- `components.Official()` is now `components.Components()`.
- The hand-written `Inventory` file is gone: `components.go` is generated by the builder and declares `Inventory()`.
