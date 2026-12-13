---
description: sync configuration overview for flagd and flagd providers
---

# Sync configuration

See [syncs](../concepts/syncs.md) for a conceptual overview.

## URI patterns

Any URI passed to flagd via the `--uri` (`-f`) flag must follow one of the 6 following patterns with prefixes to ensure that
it is passed to the correct implementation:

| Implied Sync Provider                 | Prefix                             | Example                               |
| ------------------------------------- | ---------------------------------- | ------------------------------------- |
| `kubernetes`                          | `core.openfeature.dev`             | `core.openfeature.dev/default/my-crd` |
| `file`                                | `file:`                            | `file:etc/flagd/my-flags.json`        |
| `http`                                | `http(s)://`                       | `https://my-flags.com/flags`          |
| `grpc`                                | `grpc(s)://`                       | `grpc://my-flags-server`              |
| &nbsp;[grpc](#custom-grpc-target-uri) | `[ envoy \| dns \| uds\| xds ]://` | `envoy://localhost:9211/test.service` |
| `gcs`                                 | `gs://`                            | `gs://my-bucket/my-flags.json`        |
| `azblob`                              | `azblob://`                        | `azblob://my-container/my-flags.json` |
| `s3`                                  | `s3://`                            | `s3://my-bucket/my-flags.json`        |

### Data Serialization

The `file`, `http`, `gcs`, `azblob` and `s3` sync providers expect the data to be formatted as JSON or YAML.
The file extension is used to determine the serialization format.
If the file extension hasn't been defined, the [media type](https://en.wikipedia.org/wiki/Media_type) will be used instead.

A `gcs`, `azblob` or `s3` object that is empty, or holds only whitespace or a byte order mark, is not a configuration: flagd logs a warning, delivers nothing and keeps the flags the source has, and the source stays ready.
An `http` body of zero bytes is skipped the same way, with a debug message.
With no flags yet, flagd is not ready until a configuration arrives.
A YAML object that holds only `---` or a comment is delivered, and flagd's configuration format rejects it with an error and keeps the flags.
A document of `{}` or `null` is rejected by flagd's configuration format in the same way; only `{"flags":{}}` removes the flags of a source.

### Custom gRPC Target URI

Apart from default `dns` resolution, Flagd also support different resolution method e.g. `xds`.
Currently, we are supporting all [core resolver](https://grpc.io/docs/guides/custom-name-resolution/) and one custom resolver for `envoy` proxy resolution.
For more details, please refer the [RFC](https://github.com/open-feature/flagd/blob/main/docs/reference/specifications/proposal/rfc-grpc-custom-name-resolver.md) document.

```shell
./bin/flagd start -x --uri envoy://localhost:9211/test.service
```

## Source Configuration

While a URI may be passed to flagd via the `--uri` (`-f`) flag, some implementations may require further configurations.
In these cases the `--sources` flag should be used.

The flagd accepts a string argument, which should be a JSON representation of an array of `SourceConfig` objects.

Alternatively, these configurations can be passed to flagd via config file, specified using the `--config` flag.

| Field              | Type               | Note                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| ------------------ | ------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| uri                | required `string`  | Flag configuration source of the sync                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| provider           | required `string`  | Provider type - `file`, `fsnotify`, `fileinfo`, `kubernetes`, `http`, `grpc`, `gcs`, `azblob` or `s3`                                                                                                                                                                                                                                                                                                                                                                                     |
| authHeader         | optional `string`  | Used for http sync; set this to include the complete `Authorization` header value for any authentication scheme (e.g., "Bearer token_here", "Basic base64_credentials", etc.).                                                                                                                                                                                                                                                                                                            |
| authHeaderPath     | optional `string`  | Used for http sync; path to a file containing the complete `Authorization` header value, e.g. a mounted Kubernetes Secret. The file is read on every request, so a rotated secret is used without a restart. When set, `authHeader` is ignored.                                                                                                                                                                                                                                           |
| interval           | optional `uint32`  | Used for http, gcs, azblob and s3 syncs; requests will be made at this interval. Defaults to 5 seconds. Maximum is 86400 (1 day).                                                                                                                                                                                                                                                                                                                                                         |
| intervalSeed       | optional `string`  | Used for http, gcs, azblob and s3 syncs; deterministic seed for poll schedule offset. Different seeds cause instances to poll at different wall-clock offsets within the interval, avoiding thundering herd. Instances with the same seed poll at the same offset. If unset, offset defaults to 0. In multi-instance deployments, setting this to a unique value per instance (e.g., the Kubernetes pod name via `fieldRef: metadata.name`) is recommended to avoid synchronized polling. |
| staleAfter         | optional `uint32`  | Used for fetching sources (`file`, `http`, `gcs`, `azblob`, `s3`) and `grpc` sources: the number of seconds without contact with the source after which flagd is not ready. A fetch that finds nothing changed counts as contact, and so does an open stream. Absent or `0`, the source never goes stale. See [staleness](#staleness). |
| tls                | optional `boolean` | Enable/Disable secure TLS connectivity. Currently used only by gRPC sync. Default (ex: if unset) is false, which will use an insecure connection                                                                                                                                                                                                                                                                                                                                          |
| providerID         | optional `string`  | Value binds to grpc connection's providerID field. gRPC server implementations may use this to identify connecting flagd instance                                                                                                                                                                                                                                                                                                                                                         |
| selector           | optional `string`  | Selector expression to filter flag configurations. Supports `source=<name>` and `flagSetId=<id>` syntax. See [selector syntax](selector-syntax.md) for details.                                                                                                                                                                                                                                                                                                                           |
| certPath           | optional `string`  | Used for grpcs sync when TLS certificate is needed. If not provided, system certificates will be used for TLS connection                                                                                                                                                                                                                                                                                                                                                                  |
| maxMsgSize         | optional `int`     | Used for gRPC sync to set max receive message size (in bytes) e.g. 5242880 for 5MB. If not provided, the default is [4MB](https://pkg.go.dev/google.golang.org#grpc#MaxCallRecvMsgSize)                                                                                                                                                                                                                                                                                                   |
| maxBytes           | optional `int`     | Opt-in size limit in bytes on a fetched flag configuration, and on the data of one event of an `sse` trigger. Absent or `0` sets no limit, as in released flagd. A positive value is the limit: a payload above it (counted after decompression) fails the fetch like an unreachable source, and the error names the source, the limit and the size seen. On the first fetch the source is not ready until a fetch succeeds; once the source is ready it keeps its last flags and stays ready, and tries again at the next fetch. A negative value stops startup. Any positive value is taken literally: `1` rejects every flag configuration. Applies to `http`, `gcs`, `azblob` and `s3` sources. **Recommended: `67108864` (64 MiB)**, the bound of the `$ref` expansion; the largest fixtures of the test harness and the benchmarks are about 150 KiB. The `file` source ignores it on purpose (a local file is no upstream). An extension that implements `sync.Fetcher` itself is not bounded unless it reads through `sync.ReadAllLimited`; the blob sources of `blobfetch` are. `grpc` sources are bounded by `maxMsgSize` (4 MB by default) and the Kubernetes source by the API server, not by `maxBytes`. |
| incrementalUpdates | optional `boolean` | **Experimental.** Used for gRPC sync. When true, each update only replaces flags matching the flagSetIds in the payload, allowing flags from other flagSetIds to accumulate. When false (default), each update replaces all flags for the source. See [caveats](#incremental-updates-experimental) below.                                                                                                                                                                                 |
| headers            | optional `map[string]string` | Custom key-value pairs sent as HTTP headers or gRPC metadata with outbound sync requests.                                                                                                                                                                                                                                                                                                                                                                                       |
| triggers           | optional `array`   | Used for fetching sync providers (`file`, `http`, `gcs`, `azblob`, `s3` and fetchers of extensions). The fetch triggers that make flagd fetch the source again: a list of `{"type": "<trigger type>", ...settings}` objects, for example `{"type": "poller"}`. Without it, a source gets the default triggers of its provider: the `poller` for `http`, `gcs`, `azblob`, `s3` and extension fetchers, and the file watch for `file`. See [fetch triggers](#fetch-triggers). |

The `uri` field values **do not** follow the [URI patterns](#uri-patterns). The provider type is instead derived
from the `provider` field. Only exception is the remote provider where `http(s)://` is expected by default. Incorrect
URIs will result in a flagd start-up failure with errors from the respective sync provider implementation.

The `file` provider type uses either an `fsnotify` notification (on systems that
support it), or a timer-based poller that relies on `os.Stat` and `fs.FileInfo`.
The moniker: `file` defaults to using `fsnotify` when flagd detects it is
running in kubernetes and `fileinfo` in all other cases, but you may explicitly
select either polling back-end by setting the provider value to either
`fsnotify` or `fileinfo`.

Given below are example sync providers, startup command and equivalent config file definition:

Sync providers:

- `file` - config/samples/example_flags.json
- `fsnotify` - config/samples/example_flags.json
- `fileinfo` - config/samples/example_flags.json
- [`http`](#http-configuration) - <http://my-flag-source.com/flags.json>
- `https` - <https://my-secure-flag-source.com/flags.json>
- `kubernetes` - default/my-flag-config
- `grpc`(insecure) - grpc-source:8080
- `grpcs`(secure) - my-flag-source:8080
- `grpc`(envoy) - envoy://localhost:9211/test.service
- `gcs` - gs://my-bucket/my-flags.json
- `azblob` - azblob://my-container/my-flags.json
- `s3` - s3://my-bucket/my-flags.json

Startup command:

```sh
./bin/flagd start
--sources='[{"uri":"config/samples/example_flags.json","provider":"file"},
            {"uri":"config/samples/example_flags.json","provider":"fsnotify"},
            {"uri":"config/samples/example_flags.json","provider":"fileinfo"},
            {"uri":"http://my-flag-source/flags.json","provider":"http","authHeader":"Bearer bearer-dji34ld2l"},
            {"uri":"https://secure-remote/bearer-auth/flags.json","provider":"http","authHeader":"Bearer bearer-dji34ld2l"},
            {"uri":"https://secure-remote/basic-auth/flags.json","provider":"http","authHeader":"Basic dXNlcjpwYXNz"},
            {"uri":"default/my-flag-config","provider":"kubernetes"},
            {"uri":"grpc-source:8080","provider":"grpc"},
            {"uri":"my-flag-source:8080","provider":"grpc", "maxMsgSize": 5242880},
            {"uri":"envoy://localhost:9211/test.service", "provider":"grpc"},
            {"uri":"my-flag-source:8080","provider":"grpc", "certPath": "/certs/ca.cert", "tls": true, "providerID": "flagd-weatherapp-sidecar", "selector": "flagSetId=weatherapp"},
            {"uri":"gs://my-bucket/my-flag.json","provider":"gcs"},
            {"uri":"azblob://my-container/my-flag.json","provider":"azblob"},
            {"uri":"s3://my-bucket/my-flag.json","provider":"s3"}]'
```

Configuration file,

```yaml
sources:
  - uri: config/samples/example_flags.json
    provider: file
  - uri: config/samples/example_flags.json
    provider: fsnotify
  - uri: config/samples/example_flags.json
    provider: fileinfo
  - uri: http://my-flag-source/flags.json
    provider: http
    authHeader: "Bearer bearer-dji34ld2l"
  - uri: default/my-flag-config
    provider: kubernetes
  - uri: my-flag-source:8080
    provider: grpc
  - uri: my-flag-source:8080
    provider: grpc
    maxMsgSize: 5242880
  - uri: envoy://localhost:9211/test.service
    provider: grpc
  - uri: my-flag-source:8080
    provider: grpc
    certPath: /certs/ca.cert
    tls: true
    providerID: flagd-weatherapp-sidecar
    selector: "flagSetId=weatherapp"
  - uri: gs://my-bucket/my-flag.json
    provider: gcs
  - uri: azblob://my-container/my-flags.json
    provider: azblob
  - uri: s3://my-bucket/my-flags.json
    provider: s3
```

### Fetch triggers

A fetching sync provider fetches its source once at start-up and then each time one of its fetch triggers signals.
Signals that arrive while a fetch runs lead to one more fetch after it. The distribution provides the available trigger
types; flagd provides:

| Type       | Signals                                                                                        |
| ---------- | ---------------------------------------------------------------------------------------------- |
| `poller`   | on the `interval` (and `intervalSeed`) of the source; the wait grows while fetches fail         |
| `fsnotify` | when the file changes (the `file` provider inside Kubernetes)                                   |
| `fileinfo` | when the status of the file changes (the `file` provider outside Kubernetes)                    |

The `fileinfo` trigger compares what `os.Stat` reports: the modification time, the size, the mode and which file the
path points to. It does not see a rewrite in place that keeps the size, the modification time and the file (the
inode): the change time that would show it also moves on a `chmod`, which would then reload the file. A tool that
rewrites a file like that, for example one that restores the modification time afterwards, needs the file replaced
(a rename over the path), its size changed or its modification time moved forward; with `fsnotify` the write is seen.

```yaml
sources:
  - uri: https://my-flags.com/flags
    provider: http
    triggers:
      - type: poller
```

An unknown trigger type stops flagd at start-up and lists the available types. The `grpc` and `kubernetes` providers
stream their source and take no triggers.

### Staleness

By default, flagd stays ready with the last flag configuration it accepted while a source is unreachable. A source with
`staleAfter` changes that: once flagd is ready, it is not ready while the last contact with the source is older than
`staleAfter` seconds, and it is ready again after the next contact. For a fetching source the contact is a successful
fetch, whether or not the source had changed; for a `grpc` source it is the time an open stream was last in contact,
which is now while the stream is open. The `kubernetes` provider and sync providers of extensions that do not report
their last contact cannot set `staleAfter`: flagd stops at start-up and names the source.

Choose a `staleAfter` of several times the `interval` of the source, so that a single failed poll does not take flagd
out of service.

```yaml
sources:
  - uri: https://my-flags.com/flags
    provider: http
    interval: 10
    staleAfter: 120
```

### HTTP Configuration

The HTTP sync polls the source every `interval` (default 5s). Polling is cheap when nothing has changed: flagd sends `If-None-Match` with the last `ETag`, and a `304 Not Modified` means a body need not be parsed.
See [HTTP sync](../concepts/syncs.md#http-sync) for the client behavior and [gRPC Sync Service](./grpc-sync-service.md#caching) for the validators flagd emits when it serves flags.

The HTTP Configuration also supports OAuth that allows to securely fetch feature flag configurations from an HTTP endpoint
that requires OAuth-based authentication.

### Custom Headers

Custom headers can be set per-source in the JSON configuration using the `headers` field.
Headers are sent as HTTP request headers for HTTP sync and as gRPC metadata for gRPC sync.

This is useful when the sync backend sits behind infrastructure that inspects request headers. For example, an API gateway, ingress proxy, or service mesh that performs routing, tenant isolation, or access control based on headers it expects to see on every request.

For HTTP sync:

```json
[{"uri":"http://my-flags.com/flags","provider":"http","headers":{"X-Custom":"value","X-Tenant-ID":"tenant1"}}]
```

For gRPC sync:

```json
[{"uri":"my-flags.com:8080","provider":"grpc","selector": "flagSetId=flags", "headers":{"X-Custom":"value","X-Tenant-ID":"tenant1"}}]
```

#### CLI-based OAuth Configuration

To enable OAuth, you need to update your Flagd configuration by setting the `oauth` object. This object contains parameters to configure the `clientID`, `clientSecret`, and the `tokenURL` for the OAuth Server.

```sh
./bin/flagd start
--sources='[{ 
  "uri": "http://localhost:8180/flags", 
  "provider": "http", 
  "interval": 1,
  "timeoutS": 10,
  "oauth": { 
    "clientID": "test", 
    "clientSecret": "test", 
    "tokenURL": "http://localhost:8180/sso/oauth2/token" 
  }}]'
```

#### File-based OAuth Configuration

Secrets can also be managed from the file system. This can be handy when, for example, deploying Flagd in Kubernetes. If the `folder` attribute is set, any `clientID` and `clientSecret` values provided directly within the `oauth` object are ignored.
In this case, the client id and secret will be read from the files `client-id` and `client-secret`, respectively.
To support rotating the secrets without restarting flagd, the additional parameter `ReloadDelayS` can be used to force the reload of the secrets from the filesystem every `ReloadDelayS` seconds.

```sh
./bin/flagd start
--sources='[{ 
  "uri": "http://localhost:8180/flags", 
  "provider": "http", 
  "interval": 1,
  "timeoutS": 10,
  "oauth": { 
    "folder": "/etc/secrets", 
    "ReloadDelayS": 60, 
    "tokenURL": "http://localhost:8180/sso/oauth2/token" 
  }}]'
```

## Selector Configuration

Selectors allow you to filter flag configurations from sync sources. Add the `selector` field to source configurations:

```yaml
sources:
  - uri: grpc://flag-server:8080
    provider: grpc
    selector: "flagSetId=payment-service"  # Flag set selection
  - uri: grpc://flag-server:8080
    provider: grpc
    selector: "source=legacy-flags"        # Source selection (legacy)
```

### Selector Precedence

1. **Request Headers**: `Flagd-Selector` header (highest priority)
2. **Request Body**: `selector` field in request
3. **Configuration**: `selector` field in source configuration (lowest priority)

For complete selector syntax, patterns, and examples, see the [Selectors concepts](../concepts/selectors.md) and [Selector Syntax Reference](selector-syntax.md).

## Incremental Updates (Experimental)

By default, each sync update from a source is treated as a **full snapshot**: all existing flags for that source are removed and replaced with the flags in the update.

When `incrementalUpdates` is set to `true` on a gRPC source, updates are instead scoped by `flagSetId`. Only flags belonging to the flagSetId(s) present in the update payload are replaced; flags from other flagSetIds are preserved. This is useful when a single gRPC sync backend streams per-flagSetId (e.g., per-project) updates rather than full snapshots.

```yaml
sources:
  - uri: grpc://my-multi-project-backend:8080
    provider: grpc
    incrementalUpdates: true
```

### Caveats

- **Orphaned flags**: if a flagSetId is renamed, removed, or stops being sent by the upstream, its flags will persist in the store until flagd is restarted. There is no automatic garbage collection. To manually clean up a specific flagSetId, the upstream must send an empty update with that flagSetId (i.e., `{"metadata": {"flagSetId": "old-id"}, "flags": []}`).
- **This option is per-source, not per-message**: once enabled, all updates from that source use flagSetId-scoped deletion.
- **This feature is experimental** and may change or be removed in a future release.
