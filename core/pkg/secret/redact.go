package secret

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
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
//     shown as it is if it has no "@" and no ":", and as "file:redacted" otherwise.
//  2. An S without any "@" is shown as strict(S').
//  3. An S with an "@" after its first "?" or "#" shows nothing of S: "redacted". That "@" may end a password that
//     holds "?" or "#", or be an email address in a query.
//  4. Otherwise the "@" is in S'. If H is a plain host without a port and the text after H holds no ":", it is in a
//     path ("https://host/@scope/f.json") and S' is shown as strict(S'). If not, S' is shown as strict(T), T the text
//     after its last "@": the userinfo, user name included, is everything up to it.
//
// strict(X) is the longest prefix of X that matches HOST[:PORT][/PATH]: HOST is letters and digits of any script,
// dots, hyphens and underscores, or a bracketed IPv6 with an optional zone ("%25eth0"), PORT is one to five digits and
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
		case !strings.ContainsAny(r, "@:"):
			return upToQuery(raw)
		default:
			return "file:redacted"
		}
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
	switch {
	case !strings.Contains(rest, "@"):
		return scheme + strict(trimmed)
	case strings.Contains(rest[len(trimmed):], "@"):
		// an "@" after the first "?" or "#" may end a password that holds one of them, or be an email address
		return scheme + "redacted"
	case !strings.Contains(authority, "@") && hostOnly.MatchString(authority) && !strings.Contains(trimmed[len(authority):], ":"):
		return scheme + strict(trimmed) // an "@" in the path
	default:
		return scheme + strict(trimmed[strings.LastIndex(trimmed, "@")+1:])
	}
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
	if len(raw) >= 3 && (raw[0] >= 'a' && raw[0] <= 'z' || raw[0] >= 'A' && raw[0] <= 'Z') && raw[1] == ':' &&
		(raw[2] == '\\' || raw[2] == '/') {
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

const hostPattern = `(?:[\p{L}\p{N}](?:[\p{L}\p{N}._-]*[\p{L}\p{N}])?|\[[0-9A-Fa-f.]*:[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*(?:%25[A-Za-z0-9._~-]+)?\])`

var (
	strictAddress = regexp.MustCompile(`^` + hostPattern + `(?::[0-9]{1,5})?(?:/[^?#\s\x00-\x1f\x7f]*)?`)
	hostOnly      = regexp.MustCompile(`^` + hostPattern + `$`)
)

// strict is the part of x that matches the grammar of an address, which is all that is shown of it.
func strict(x string) string {
	if m := strictAddress.FindString(x); m != "" {
		return m
	}
	return "redacted"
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
