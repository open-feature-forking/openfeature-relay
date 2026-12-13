package secret

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// RedactURI is the display name of a source URI: what a log line, an error, a label, a span or a payload may show. It
// never holds userinfo, query or fragment, which carry passwords, tokens, signatures and presigned parameters, and it
// is the same for every credential of one source, so a label built from it does not fork a series per token.
//
// The output is assembled only from pieces that matched a strict grammar; nothing is copied through unmatched, and
// url.Parse decides nothing, because a password may hold "/", "?", "#" or "@" unencoded, or start with digits, and a
// parser then reads it as a port or a path. The scheme is copied after it matched the scheme grammar. The rest, S
// (the text after "://", or the whole text), is read as follows. S' is S up to its first "?" or "#", and H is S' up to
// its first "/".
//
//  1. Without "://", without "@" and without ":" the text is a file path or a Kubernetes namespace/name: it is shown
//     as it is, up to its first "?" or "#". So is a Windows drive path, and a URI "file:" without an authority
//     ("file:/path", "file:///path"); a "file://" with an authority is read as below.
//  2. S' without "@", or an H that is a plain host without a port (and so an "@" in the path or the query, as in
//     "https://host/@scope/f.json"), is shown as strict(S').
//  3. An S' with an "@" is shown as strict(T), T the text after its last "@": the userinfo is everything up to it.
//  4. An S with an "@" only after its first "?" or "#", and an H with a port, is shown as the host of S' alone: that
//     "@" may end a password that holds "?" or "#".
//
// strict(X) is the longest prefix of X that matches HOST[:PORT][/PATH], HOST being letters, digits, dots, hyphens and
// underscores, or a bracketed IPv6, PORT one to five digits and PATH any text up to a "?" or "#"; "redacted" if X does
// not start with a HOST. See docs/relay/source-credentials.md for what this costs.
func RedactURI(raw string) string {
	if raw == "" {
		return ""
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "file:") && !strings.HasPrefix(raw[5:], "//") {
		return upToQuery(raw)
	}
	scheme, rest := "", raw
	if i := strings.Index(raw, "://"); i > 0 && isScheme(raw[:i]) {
		scheme, rest = raw[:i+3], raw[i+3:]
		if strings.EqualFold(raw[:i], "file") && strings.HasPrefix(rest, "/") {
			return scheme + upToQuery(rest)
		}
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
	case !strings.Contains(trimmed, "@") && !strings.Contains(rest, "@"):
		return scheme + strict(trimmed)
	case !strings.Contains(authority, "@") && hostOnly.MatchString(authority):
		return scheme + strict(trimmed)
	case strings.Contains(trimmed, "@"):
		return scheme + strict(trimmed[strings.LastIndex(trimmed, "@")+1:])
	default:
		return scheme + strictHost(trimmed)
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

const hostPattern = `(?:[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?|\[[0-9A-Fa-f:.]+\])`

var (
	strictAddress = regexp.MustCompile(`^` + hostPattern + `(?::[0-9]{1,5})?(?:/[^?#]*)?`)
	strictHostRe  = regexp.MustCompile(`^` + hostPattern)
	hostOnly      = regexp.MustCompile(`^` + hostPattern + `$`)
)

// strict is the part of x that matches the grammar of an address, which is all that is shown of it.
func strict(x string) string {
	if m := strictAddress.FindString(x); m != "" {
		return m
	}
	return "redacted"
}

func strictHost(x string) string {
	if m := strictHostRe.FindString(x); m != "" {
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
