package secret

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// RedactURI is the display name of a source URI: what a log line, an error, a label, a span or a payload may show. It
// never holds userinfo, query or fragment, which carry passwords, tokens, signatures and presigned parameters, and it
// is the same for every credential of one source, so a label built from it does not fork a series per token. It does
// keep the path: a credential put in a path segment is not redacted.
//
// The output is assembled only from pieces that matched a strict grammar; nothing is copied through unmatched, and
// url.Parse decides nothing, because a password may hold "/", "?", "#" or "@" unencoded, or start with digits, and a
// parser then reads it as a port or a path. The scheme is copied after it matched the scheme grammar. The rest, S
// (the text after "://", or the whole text, without the slashes that start it), is read as follows. S' is S up to its
// first "?" or "#", and H is S' up to its first "/".
//
//  1. Without "://", without "@" and without ":" the text is a file path or a Kubernetes namespace/name: it is shown
//     as it is, up to its first "?" or "#". So is a Windows drive path. The scheme "file" (in any case) is read by
//     what follows it: "/" is a path and shown as it is; "//" and an authority is read as below; anything else is
//     shown as it is if it has no "@" and no ":" (after a drive such as "C:/", no "@" and no further ":"), and as
//     "file:redacted" otherwise.
//  2. An S without any "@" is shown as strict(S').
//  3. Let L be the last "@" of S. It is text of a path or a query, and S' is shown as strict(S'), if H is a plain host
//     without a port, S' has a path, no ":" comes between H and L, and none in the segment after L up to its first "/"
//     ("https://host/@scope/f.json", "https://host/f.json?user=me@corp.com").
//  4. Otherwise an "@" after the first "?" or "#" shows nothing of S: "redacted", because it may end a password that
//     holds "?" or "#".
//  5. Otherwise the "@" is in S', and S' is shown as strict(T), T the text after its last "@": the userinfo, user name
//     included, is everything up to it.
//
// A Unix socket target is the exception to all of this: "unix:/path" and "unix:///path", with or without a "grpc://"
// or "grpcs://" before it, has no userinfo, and a socket path is not a secret, so the name keeps the path up to its
// first "?" or "#". Without that, two socket sources would show as the same name.
//
// strict(X) is the longest prefix of X that matches HOST[:PORT][/PATH]: HOST is letters, combining marks and digits of any script,
// dots, hyphens and underscores, or a bracketed IPv6 address that parses as one, with an optional zone ("%25eth0"), PORT is one to five digits and
// PATH is any text up to a "?", a "#", a blank or a control character; "redacted" if X does not start with a HOST.
// See docs/relay/source-credentials.md for what this costs.
func RedactURI(raw string) string {
	if raw == "" {
		return ""
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "file:") {
		switch r := raw[5:]; {
		case strings.HasPrefix(r, "///"), strings.HasPrefix(r, "/") && !strings.HasPrefix(r, "//"):
			return upToQuery(raw)
		case strings.HasPrefix(r, "//"):
		case !strings.ContainsAny(r, "@:"), isDrivePath(r) && !strings.ContainsAny(r[2:], "@:"):
			return upToQuery(raw)
		default:
			return "file:redacted"
		}
	}
	if shown, ok := unixTarget(raw); ok {
		return shown
	}
	scheme, rest := "", raw
	if i := strings.Index(raw, "://"); i > 0 && isScheme(raw[:i]) {
		scheme, rest = raw[:i+3], raw[i+3:]
	} else if isPlainText(raw) {
		return upToQuery(raw)
	}
	// the slashes of an empty authority ("dns:///host:443") and of an absolute path are structure, not text
	lead := rest[:len(rest)-len(strings.TrimLeft(rest, "/"))]
	scheme += lead
	rest = rest[len(lead):]
	trimmed := upToQuery(rest)
	authority := trimmed
	if i := strings.Index(authority, "/"); i >= 0 {
		authority = authority[:i]
	}
	last := strings.LastIndex(rest, "@")
	switch {
	case last < 0:
		return scheme + strict(trimmed)
	case pathAt(rest, trimmed, authority, last):
		return scheme + strict(trimmed)
	case strings.Contains(rest[len(trimmed):], "@"):
		// an "@" after the first "?" or "#" may end a password that holds one of them
		return scheme + "redacted"
	default:
		return scheme + strict(trimmed[strings.LastIndex(trimmed, "@")+1:])
	}
}

// unixTarget returns the name of a gRPC Unix socket target and true: "unix:" and an absolute path, "unix:/abs" or
// "unix:///abs", after an optional "grpc://" or "grpcs://". That is gRPC's own grammar: "unix://" takes no authority,
// so "unix://user:pw@host/x" is not a target of this kind. The path is kept up to the first "?", "#", blank or control
// character, as the path of an address is (strict).
func unixTarget(raw string) (string, bool) {
	lower := strings.ToLower(raw)
	prefix := 0
	for _, p := range []string{"grpcs://", "grpc://"} {
		if strings.HasPrefix(lower, p) {
			prefix = len(p)
			break
		}
	}
	rest := lower[prefix:]
	if !strings.HasPrefix(rest, "unix:") {
		return "", false
	}
	path := rest[len("unix:"):]
	switch {
	case strings.HasPrefix(path, "///"):
		path = path[3:]
	case strings.HasPrefix(path, "/"):
		path = path[1:]
	default:
		return "", false
	}
	if strings.HasPrefix(path, "/") {
		return "", false
	}
	end := len(raw)
	if i := strings.IndexFunc(raw, func(r rune) bool { return r == '?' || r == '#' || unicode.IsSpace(r) || unicode.IsControl(r) }); i >= 0 {
		end = i
	}
	return raw[:end], true
}

// pathAt reports whether the last "@" of rest is text of a path or of a query, not the end of a userinfo: the text
// before the first "/" is a plain host without a port, there is a path, no ":" comes before the "@" (a password
// would be after one) and none in the first segment after it (a host with a port would be).
func pathAt(rest, trimmed, authority string, last int) bool {
	if len(trimmed) == len(authority) || !isHostOnly(authority) || strings.Contains(rest[len(authority):last], ":") {
		return false
	}
	tail := upToQuery(rest[last+1:])
	if i := strings.Index(tail, "/"); i >= 0 {
		tail = tail[:i]
	}
	return !strings.Contains(tail, ":")
}

// isDrivePath reports whether s starts with a Windows drive and a separator.
func isDrivePath(s string) bool {
	return len(s) >= 3 && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z') && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func upToQuery(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}

// isPlainText reports what has no scheme and no sign of credentials or of an address: a path or a namespace/name.
func isPlainText(raw string) bool {
	if strings.Contains(raw, "@") {
		return false
	}
	if isDrivePath(raw) {
		return true
	}
	return !strings.Contains(raw, ":")
}

func isScheme(s string) bool {
	for i, r := range s {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		other := r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'
		if !letter && (i == 0 || !other) {
			return false
		}
	}
	return s != ""
}

const hostPattern = `(?:[\p{L}\p{N}](?:[\p{L}\p{M}\p{N}._-]*[\p{L}\p{M}\p{N}])?|\[[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*(?:%25[A-Za-z0-9._~-]+)?\])`

var (
	strictAddress = regexp.MustCompile(`^` + hostPattern + `(?::[0-9]{1,5})?(?:/[^?#\s\x00-\x1f\x7f]*)?`)
	hostOnly      = regexp.MustCompile(`^` + hostPattern + `$`)
)

// strict is the part of x that matches the grammar of an address, which is all that is shown of it.
func strict(x string) string {
	if m := strictAddress.FindString(x); m != "" && validBracket(m) {
		return m
	}
	return "redacted"
}

// isHostOnly reports whether x is a host and nothing else.
func isHostOnly(x string) bool { return hostOnly.MatchString(x) && validBracket(x) }

// validBracket reports whether a bracketed host at the start of x is an IPv6 address, which a userinfo that opens a
// bracket and closes it after a password is not (user "[::1", password "]/x" reads "[::1:]/x").
func validBracket(x string) bool {
	if !strings.HasPrefix(x, "[") {
		return true
	}
	end := strings.Index(x, "]")
	if end < 0 {
		return false
	}
	_, err := netip.ParseAddr(strings.Replace(x[1:end], "%25", "%", 1))
	return err == nil
}

// RedactError returns err with the URL of a *url.Error redacted. The standard library repeats the request URL in such
// an error, with its query. Any other error is returned as it is.
func RedactError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: RedactURI(urlErr.URL), Err: urlErr.Err}
}
