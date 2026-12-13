---
description: monitoring and telemetry for flagd HTTP, gRPC sync, and flagd providers
---

# Monitoring

## Readiness & Liveness probes

### HTTP

Flagd exposes HTTP liveness and readiness probes.
These probes can be used for K8s deployments.
With default start-up configurations, these probes are exposed on the management port (default: 8014) at the following URLs,

- Liveness: <http://localhost:8014/healthz>
- Readiness: <http://localhost:8014/readyz>

### gRPC

Flagd exposes the [standard gRPC health check](https://github.com/grpc/grpc/blob/master/doc/health-checking.md) on the management port (default: 8014).
Only the empty service name `""` is known; any other name answers `NOT_FOUND` on `Check` and `SERVICE_UNKNOWN` on `Watch`.
The status of `""` is the readiness of `/readyz`: `NOT_SERVING` until every source has delivered and while flagd shuts down, `SERVING` in between.
`Watch` polls the readiness every 100 ms and sends the status again when it changes; a flap shorter than that is not sent.
When flagd stops, every open `Watch` gets a final `NOT_SERVING` and its stream ends.
Any other name keeps its `Watch` stream open after `SERVICE_UNKNOWN`.
With a slow source, a `grpc` readiness probe keeps the pod unready and does not restart it.
A Kubernetes `grpc` readiness probe therefore agrees with the `httpGet` probe on `/readyz`; use `/healthz` for liveness.
Released flagd answers `SERVING` in every phase, because its health server is never updated.

### Definition of Liveness

The liveness probe becomes active and HTTP 200 status is served as soon as Flagd service is up and running.

### Definition of Readiness

The readiness probe becomes active similar to the liveness probe as soon as Flagd service is up and running.
However,
the probe emits HTTP 412 until all sync providers are ready.
This status changes to HTTP 200 when all sync providers at
least have one successful data sync.
The status does not change from there on.

## OpenTelemetry

flagd provides telemetry data out of the box. This telemetry data is compatible with OpenTelemetry.

By default, the Prometheus exporter is used for metrics which can be accessed via the `/metrics` endpoint. For example,
with default startup flags, metrics are exposed at `http://localhost:8014/metrics`.

Given below is the current implementation overview of flagd telemetry internals,

![flagd telemetry](../images/flagd-telemetry.png)

## Metrics

> Please note that metric names may vary based on the consuming monitoring tool naming requirements.
> For example, the transformation of OTLP metrics to Prometheus is described [here](https://github.com/open-telemetry/opentelemetry-specification/blob/main/specification/compatibility/prometheus_and_openmetrics.md#otlp-metric-points-to-prometheus).

### HTTP Metrics

These metrics apply to both the [flag evaluation](./specifications/protos.md) and [OFREP](./flagd-ofrep.md) endpoints. flagd uses the [OpenTelemetry Semantic Conventions for HTTP](https://opentelemetry.io/docs/specs/semconv/http/http-metrics/):

- `http.server.request.duration` - Measures the duration of inbound HTTP requests (seconds). Histogram buckets: 5ms, 10ms, 25ms, 50ms, 75ms, 100ms, 250ms, 500ms, 750ms, 1s, 2.5s, 5s, 7.5s, 10s.
- `http.server.request.body.size` - Measures the size of HTTP request messages (bytes)
- `http.server.response.body.size` - Measures the size of HTTP response messages (bytes)

For the full list of attributes on these metrics, see the [OpenTelemetry HTTP Server Metrics](https://opentelemetry.io/docs/specs/semconv/http/http-metrics/#http-server) semantic conventions.

### Flag Evaluation Metrics

These metrics are recorded on every [flag evaluation](./specifications/protos.md), regardless of transport (HTTP, gRPC, connect). Attribute names are inspired by the [OpenTelemetry Semantic Conventions for Feature Flags](https://opentelemetry.io/docs/specs/semconv/feature-flags/feature-flags-events/):

- `feature_flag.flagd.impression` - Measures the number of evaluations for a given flag
- `feature_flag.flagd.result.reason` - Measures the number of evaluations for a given reason

**Attributes:**

- `feature_flag.key` - The flag key being evaluated
- `feature_flag.result.variant` - The variant returned by the evaluation
- `feature_flag.provider.name` - The feature flag provider name (always `flagd`)
- `feature_flag.reason` - The evaluation reason (e.g. `STATIC`, `TARGETING_MATCH`, `ERROR`)
- `feature_flag.set.id` - The flag set identifier, when a non-empty string identifier is available in the evaluation metadata. For bulk requests spanning multiple flag sets, each result is attributed to its own flag set. The attribute is omitted when the identifier is unknown or the result is `FLAG_NOT_FOUND`, because that error's metadata can originate from a caller-supplied selector.

### gRPC Sync Metrics

flagd instruments the [gRPC sync service](./grpc-sync-service.md) with standard RPC metrics and custom sync-specific metrics.

#### Standard RPC metrics

flagd uses the [OpenTelemetry Semantic Conventions for RPC](https://pkg.go.dev/go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc):

- `rpc.server.duration` - Measures the duration of inbound RPC calls (ms)
- `rpc.server.request.size` - Measures the size of RPC request messages (bytes)
- `rpc.server.response.size` - Measures the size of RPC response messages (bytes)
- `rpc.server.requests_per_rpc` - Measures the number of requests received per RPC
- `rpc.server.responses_per_rpc` - Measures the number of responses sent per RPC

**Attributes:**

- `rpc.system` - The RPC system (always `grpc`)
- `rpc.service` - The fully-qualified RPC service name (e.g. `flagd.sync.v1.FlagSyncService`)
- `rpc.method` - The RPC method name (e.g. `SyncFlags`, `FetchAllFlags`)
- `rpc.grpc.status_code` - The gRPC status code (e.g. `OK`, `CANCELLED`, `DEADLINE_EXCEEDED`)

#### Custom sync metrics

flagd can act as both a sync **server** (accepting SDK streams) and a sync **client** (pulling flag configs from an upstream source). Metrics are split along that axis.

##### Server-side (SDK clients streaming into flagd)

- `feature_flag.flagd.sync.server.active_streams` - Number of currently active gRPC sync streaming connections open against this flagd.
- `feature_flag.flagd.sync.server.stream.duration` - Duration of gRPC sync streaming connections (seconds). Histogram buckets: 30s, 1min, 2min, 5min, 8min, 10min, 20min, 30min, 1h, 3h.

**Attributes:**

- `selector` - The selector expression used by the sync stream, when specified in the request
- `provider_id` - The provider ID of the connecting client, when specified in the request
- `reason` - Stream exit reason: `normal_close`, `deadline_exceeded`, `client_disconnect`, or `error` (on `stream.duration` only)

##### Client-side (flagd streaming out from an upstream source)

Recorded on every sync provider (`grpc`, `http`, `file`, `kubernetes`, `blob`) except where noted.

- `feature_flag.flagd.sync.client.flag_config.received` - Total number of flag-configuration payloads received from a sync source and handed off downstream. Does not imply the evaluator successfully applied the payload to its store.
- `feature_flag.flagd.sync.client.flag_config.last_received_timestamp` - Unix timestamp (seconds) of the most recent flag-configuration payload received. Query staleness as `time() - <value>`.
- `feature_flag.flagd.sync.client.stream.active` (gRPC only) - 1 while a SyncFlags stream is open, 0 when disconnected.
- `feature_flag.flagd.sync.client.stream.reconnects` (gRPC only) - Total number of successful sync stream reconnections after an initial failure. Steady growth indicates upstream flapping.

**Attributes (dual set, emitted on every data point):**

Legacy keys (kept for back-compat during the transition):

- `flagd.sync.provider` - sync source type (`grpc`, `http`, `file`, `kubernetes`, `blob`)
- `flagd.sync.uri` - the source URI. Sanitized before emission: userinfo, query string, and fragment are stripped so `?token=…`, S3/GCS signed-URL params, and `user:pass@` do not land in metric attribute values. Logs, errors, spans and event payloads show the same name; see [Source credentials](../relay/source-credentials.md).
- `flagd.sync.selector` - the selector, when non-empty

OTel-aligned keys (recommended for new dashboards):

- `feature_flag.flagd.sync.type` - same as `flagd.sync.provider`
- `feature_flag.flagd.sync.uri` - same as `flagd.sync.uri` (also sanitized)
- `feature_flag.flagd.sync.selector` - same as `flagd.sync.selector`

### Panics of components

A panic in a component ends only what it can be shown not to share with the rest. The runtime contains a panic where the state it could leave behind is isolated, counts it, and logs it; everywhere else the process exits.

- `feature_flag.flagd.panics_recovered` - Panics the runtime contained. Attribute `component`:
    - `event_sink`: `Deliver` runs in the pipeline's goroutine with no lock of the runtime or of the pipeline held, and the pipeline's state is changed only after it returns. The batch is counted in `feature_flag.flagd.event_sink.dropped` with reason `panic` and is not retried; the next batch goes to the same sink.
    - `fetch_trigger`: a trigger runs in a goroutine of its own with no lock held and talks to the provider only through the non-blocking signal. A panic of the trigger, or of its outcome observer, counts as a failed run: it runs again after the retry backoff. A trigger that panics every time leaves the source serving its last flags and ready; only `staleAfter` marks that source stale.
    - `fetcher`: `Fetch` runs under the provider's fetch lock, which a panic releases, and the provider changes none of its state before `Fetch` returns. The fetch counts as failed, as one that returned an error.
    - `http_handler`: a handler of the flag evaluation, flag sync, OFREP, event collector or management port HTTP server, and the management port of `flagd-proxy`. The request fails with 500 (a plain text body, `internal server error`; before, the connection was dropped) and no panic text, or, when its response has started, ends as an aborted request or stream. State shared between requests is the handler's own to keep consistent, and a goroutine a handler starts itself is not covered.

A component that keeps panicking is logged in full (with the stack) once, then one line a minute with the count; the counter counts every panic. The count line is written by the next panic after the minute, not by a timer, so panics that are not followed by another one are in the counter but not in a line. Each server and each provider has its own limiter.

The log line of a contained panic holds the type of the panic value, its message and the stack. URIs in the message are reduced to scheme,
host and path, and the `ErrorLog` of those HTTP servers goes through the relay's logger with the same reduction. A secret that is not in a
URI cannot be found, so a component must not put one in a panic. This holds for the lines the relay writes; it does not hold for what Go
prints when the process dies of a panic nobody recovered (below), and not for the gRPC server of `flagd-proxy`.

Not contained:

- **A panic in a configuration format's `Accept` ends the process with exit code 2** after one log line that names the format and the source
  (without userinfo and query), the type and redacted message of the panic, and the stack. The runtime recovers only to write that line, and
  then calls `os.Exit`. The format may have committed to the store before it panicked, which leaves the flags, the readiness and the change
  events disagreeing, or it may hold a lock of its own that every later delivery then waits for while the runtime reports ready; the runtime
  cannot tell. The exit skips the shutdown hooks (the telemetry flush and the close of the event sinks, so events they still hold are lost)
  and the drain of the endpoints: the delivery goroutine that panicked is one of the members a shutdown waits for, the runtime's lock is
  held, and the hooks and endpoints would act on unknown state. Whatever supervises flagd starts it again.
- A panic in flagd's own code, in a goroutine a component starts for itself, and a fatal runtime error such as an out-of-memory: Go ends the process and prints the raw panic value.
- A panic in a handler of a gRPC server: grpc-go does not recover it, so a panic in a unary or a streaming handler ends the process (checked against `flagd-proxy`'s server, which is the only `grpc.Server` that serves flag data; the endpoints of the relay are connect handlers on `net/http`). The control API of the testbed is not wrapped either; it is a test tool, not an endpoint of a distribution.

## Traces

flagd creates the following spans as part of a trace:

- `flagEvaluationService(resolveX)` - SpanKind server
    - `jsonEvaluator(resolveX)` - SpanKind internal
- `jsonEvaluator(setState)` - SpanKind internal

## Export to OTEL collector

flagd can be configured to connect to [OTEL collector](https://opentelemetry.io/docs/collector/). This requires startup
flag `metrics-exporter` to be `otel` and a valid `otel-collector-uri`. For example,

`flagd start --uri file:/flags.json --metrics-exporter otel --otel-collector-uri http://localhost:4317`

### Custom resource attributes

To attach custom resource attributes (e.g., environment name, deployment region) to flagd's exported telemetry, set the `OTEL_RESOURCE_ATTRIBUTES` environment variable before starting flagd:

```sh
export OTEL_RESOURCE_ATTRIBUTES="deployment.environment=staging,service.version=1.2.3"
export OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4317
flagd start --uri file:/flags.json --metrics-exporter otel
```

These attributes follow the [OpenTelemetry resource semantic conventions](https://opentelemetry.io/docs/specs/semconv/resource/) and are attached to all exported metrics and traces.

> **Tip:** If you're setting resource attributes for environment identification, you may also want to configure [static context values (`-X`)](../reference/flag-definitions.md#static-context--x-flag) so these same dimensions are available for flag targeting.

To expose resource attributes as metric labels in Prometheus, enable `resource_to_telemetry_conversion` in your OpenTelemetry Collector exporter config:

```yaml
exporters:
  prometheus:
    endpoint: "0.0.0.0:8889"
    resource_to_telemetry_conversion:
      enabled: true
```

### Configure local collector setup

To configure a local collector setup along with Jaeger and Prometheus, you can use following sample docker-compose
file and configuration files.

Note - content is adopted from
official [OTEL collector example](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/examples/demo)

#### docker-compose.yaml

```yaml
services:
  jaeger:
    image: cr.jaegertracing.io/jaegertracing/jaeger:2.8.0
    restart: always
    ports:
      - "16686:16686"
      - "14268"
      - "14250"
  # Collector
  otel-collector:
    image: otel/opentelemetry-collector:0.129.1
    restart: always
    command: [ "--config=/etc/otel-collector-config.yaml" ]
    volumes:
      - ./otel-collector-config.yaml:/etc/otel-collector-config.yaml
    ports:
      - "1888:1888"   # pprof extension
      - "8888:8888"   # Prometheus metrics exposed by the collector
      - "8889:8889"   # Prometheus exporter metrics
      - "13133:13133" # health_check extension
      - "4317:4317"   # OTLP gRPC receiver
      - "55679:55679" # zpages extension
    depends_on:
      - jaeger
  prometheus:
    container_name: prometheus
    image: prom/prometheus:v2.53.5
    restart: always
    volumes:
      - ./prometheus.yaml:/etc/prometheus/prometheus.yml
    ports:
      - "9090:9090"
```

#### otel-collector-config.yaml

```yaml
receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 0.0.0.0:4317
exporters:
  prometheus:
    endpoint: "0.0.0.0:8889"
  otlp/jaeger:
    endpoint: jaeger:4317
    tls:
      insecure: true
processors:
  batch:
service:
  pipelines:
    traces:
      receivers: [ otlp ]
      processors: [ batch ]
      exporters: [ otlp/jaeger ]
    metrics:
      receivers: [ otlp ]
      processors: [ batch ]
      exporters: [ prometheus ]
```

#### prometheus.yaml

```yaml
scrape_configs:
  - job_name: 'otel-collector'
    scrape_interval: 10s
    static_configs:
      - targets: [ 'otel-collector:8889' ]
```

Once, configuration files are ready, use `docker compose up` to start the local setup. With successful startup, you can
access metrics through [Prometheus](http://localhost:9090/graph) & traces through [Jaeger](http://localhost:16686/).

## Metadata

[Flag metadata](https://openfeature.dev/specification/types/#flag-metadata) comprises auxiliary data pertaining to feature flags; it's highly valuable in telemetry signals.
Flag metadata might consist of attributes indicating the version of the flag, an identifier for the flag set, ownership information about the flag, or other documentary information.
flagd supports flag metadata in all its [gRPC protocols](../reference/specifications//protos.md), in [OFREP](../reference/flagd-ofrep.md), and in its [flag definitions](./flag-definitions.md#metadata).
These attributes are returned with flag evaluations, and can be added to telemetry signals as outlined in the [OpenFeature specification](https://openfeature.dev/specification/appendix-d).
