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
   or `#`. So is a Windows drive path. The scheme `file` (in any case) is read by what follows it: `/` is a path and
   shown as it is, `//` and an authority is read as below, and anything else is shown as it is when it has no `@` and
   no `:` (after a drive such as `C:/`, no `@` and no further `:`), and as `file:redacted` otherwise.
2. Otherwise the text after `://` (or the whole text) is read. Without any `@`, it is shown as an address.
3. With an `@` after the first `?` or `#` that step 4 does not read as text of a path or a query, nothing of it is
   shown: `redacted`. That `@` may end a password that holds `?` or `#`, or be an email address in a query.
4. The last `@` is either in a path or a query, or ends the userinfo. When the part before the first `/` is a
   plain host without a port (letters, combining marks and digits of any script, dots, hyphens, underscores, or a bracketed IPv6 address) and
   no `:` comes between it and the last `@` or in the first segment after that `@`, the `@` is in a path
   (`https://host/@scope/f.json`) and the address is shown; this holds for an `@` in the query too. Otherwise
   everything up to the last `@` is the userinfo, the user name included, and the address after it is shown.

An address is the longest prefix that matches `HOST[:PORT][/PATH]`: a port of one to five digits, a path up to the
first `?`, `#`, blank or control character. A text that does not start with a host is shown as `redacted`.

## What is kept

The path of a source URI is kept: a credential placed in a path segment is not redacted. Put credentials in
`headersFrom`, not in the URI.

## What it costs

These are the cases where showing a name and hiding a credential cannot both hold. Each is pinned by a test.

- Query and fragment of every source are dropped from its name, including the ones without credentials, and so are
  the options in the URI of a blob source (`s3://bucket?region=eu-west-1` is shown as `s3://bucket`).
- A source with an `@` in its query or fragment is shown without it when the text before the `@` is a plain host
  without a port and a path, and no `:` comes before the `@` (`https://host/f.json?user=me@corp.com` is shown as
  `https://host/f.json`). In every other case it is shown as `scheme://redacted`, because that `@` may end a password
  that holds `?` or `#` (`https://host:8443/f.json?user=me@corp.com`, `https://host?user=me@corp.com`).
- A URI with a port and an `@` before its query is shortened to what follows the last `@`:
  `https://host:8443/@scope/f.json` is shown as `https://scope/f.json`, because `user:12/pw@host` reads the same way. So
  is a path `@` that is followed by a segment with a `:` before its first `/` (`https://host/@scope:8443/f`), and one
  that has a `:` between the host and the `@` (`https://host/@scope/pkg:1@2.json`).
- A relative path with an `@` that starts with `./` or `../`, and a Windows path with an `@`, is shortened to what
  follows it. A host that ends in a dot is shown without the dot, and a path ends at the first blank. `file:` with
  an `@` or a second `:` is shown as `file:redacted`; a drive path after it (`file:C:/flags.json`) is shown as it is.
- A password without a user and a colon that holds `/` (`https://pw/x@host`) cannot be told from a host with a path
  and is shown as it is. So is one that goes on with `?` or `#` (`https://pw/x?y@host` is shown as `https://pw/x`,
  `https://pw/x#y@host` the same); before #385 these two were shown as `https://redacted`.
- A user name that opens a bracket and a password that closes it, when the two joined by `:` read as a valid IPv6
  address followed by `/`, cannot be told from a host with a path and are shown as they are (user `[::1`, password
  `2]/pw` gives `https://[::1:2]/pw@host/f`). A join that is no IPv6 address (user `[::1`, password `]/pw`) is not a
  host: it is shown as `https://host/f`.
- A `:` in the path before an `@` in the query keeps the query `@` as a possible end of a password:
  `https://host/pkg:1.json?user=me@corp.com` is shown as `https://redacted`.
- A source that the parser rejects is shown by the same rule, so a rejected `user:pw://x@host` is shown as `host`.

The metric label of a source without query, fragment and credentials is what it has always been.

Apart from these shapes, a plain URI is shown as it is, up to its query and fragment. A host in decomposed Unicode form
(combining marks), `https://host/@scope/pkg:1.json` and `file:C:/flags.json` are shown unchanged.

## Redirects of an http source

An http source follows redirects. The headers of `headers` and `headersFrom`, `Authorization` and the OAuth token go to the
host of the source only. A redirect to another host, to a subdomain, or from https to http, goes without them; a
redirect on the same host keeps them. This is stricter than the default of Go's HTTP client, which sends
`Authorization` to a subdomain and after a step from https to http, and every custom header to any host. A different
port on the same host is the same host: it still receives the credentials.
