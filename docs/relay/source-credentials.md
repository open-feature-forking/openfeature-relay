---
description: How the relay shows a flag source, and what it does with the credentials in its URI and with redirects
---

# Source credentials

A source URI can hold credentials: userinfo (`https://user:password@host/flags.json`), a query token, a SAS signature or a
presigned URL. The relay keeps them out of what leaves the process or is written, and out of what another host receives.

## Two names for a source

Every source has two names, derived once when the configuration is read.

- **The key** is the URI as configured. It stays inside the fetcher, and it is what the flag store, the readiness of
  sources, the configuration change events, the startup wait of flag sync, the OFREP event stream and the selector of
  a client (`source=<uri>`) compare. A client sends the key as configured, credentials included, and nothing changes
  for it. The key is never shown.
- **The display name** is what a log line, an error (including the ones clients receive), a metric label, a trace span and
  the payload of an event sink such as the webhook show. It has no userinfo, no query and no fragment. When two
  sources have the same display name because they differ only in their credentials, each gets the suffix "(source N)", N being its
  position in the configuration. Nothing of a credential is part of a name.

## How the display name is made

The output is assembled only from pieces that matched a strict grammar; nothing is copied through unmatched, and the
URI parser decides nothing, because a password may hold `/`, `?`, `#` or `@` unencoded, or start with digits.

1. A text without `://`, `@` and `:` is a file path or a Kubernetes `namespace/name`, shown as it is up to its first `?`
   or `#`. So is a Windows drive path, and a `file:` URI without an authority (`file:/path`, `file:///path`).
2. Otherwise the text after `://` (or the whole text) is read: when it has no `@`, or the part before its first `/`
   is a plain host without a port (letters, digits, dots, hyphens, underscores, or a bracketed IPv6), an `@` belongs to
   the path or the query and the address is shown (`https://host/@scope/f.json`).
3. When there is an `@` in the part before the first `?` or `#`, the userinfo is everything up to the last one, and the
   address after it is shown.
4. When the only `@` is after the first `?` or `#`, and the address has a port, that `@` may end a password that holds
   `?` or `#`: only the host is shown.

An address is the longest prefix that matches `HOST[:PORT][/PATH]`, with a port of one to five digits and a path up to
the first `?` or `#`; a text that does not start with a host is shown as `redacted`.

## What it costs

These are the cases where showing a path and hiding a credential cannot both hold. They are pinned by tests.

- A URI with a port and an `@` before its query or fragment is shortened to what follows the last `@`:
  `https://host:8443/@scope/f.json` is shown as `https://scope/f.json`, because `user:12/pw@host` reads the same way.
- A URI with a port and an `@` only in its query is shown as its host: `https://host:8443/f.json?user=me@corp.com`
  is shown as `https://host`.
- Query and fragment of every source are dropped from its name, including the ones without credentials, and so are
  the options in the URI of a blob source (`s3://bucket?region=eu-west-1` is shown as `s3://bucket`).
- A relative path with an `@` that starts with `./` or `../`, and a Windows path with an `@`, is shortened to what
  follows it. A host that ends in a dot is shown without the dot.
- A password without a user and a colon that holds `/` (`https://pw/x@host`) cannot be told from a host with a path
  and is shown as it is. Put credentials in `headersFrom`, not in the URI.
- A source that the parser rejects is shown by the same rule, so a rejected `user:pw://x@host` is shown as `host`.

The metric label of a source without query, fragment and credentials is what it has always been.

## Redirects of an http source

An http source follows redirects. The headers of `headers` and `headersFrom`, `Authorization` and the OAuth token go to the
host of the source only. A redirect to another host, to a subdomain, or from https to http, goes without them; a
redirect on the same host keeps them. This is stricter than the default of Go's HTTP client, which sends
`Authorization` to a subdomain and after a step from https to http, and every custom header to any host. A different
port on the same host is the same host: it still receives the credentials.
