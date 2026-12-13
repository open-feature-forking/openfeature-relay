package secret

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// RedactURI is a source URI as a log line, an error or a label may show it: without userinfo, query and fragment,
// which carry passwords, tokens, signatures and presigned parameters. The result is the same for every credential
// of one source, so a label built from it does not fork a series per token.
//
// The rule works on the text, because a password may hold "/", "?", "#" or "@" unencoded, or start with digits, and a
// parser then reads it as a port or a path:
//
//   - A path is never touched: a URI that starts with "/", "./", "../" or a drive letter, or has the scheme file.
//   - A URI with a scheme, no userinfo and a plain host (letters, digits, dots, hyphens, or a bracketed IPv6) without a
//     port holds its "@" in the path ("https://host/@scope/f.json"); it is kept.
//   - Any other URI has userinfo: everything between "://" (or the start, for "user:pw@host:port") and the last "@"
//     of the text is dropped. That is a URI with userinfo, one that url.Parse rejects, one with an implausible host,
//     one with a port ("user:12/pw@host" parses as the host "user", the port 12), and one with an empty host but
//     for file ("dns:///user:pw@host").
//   - Then everything from the first "?" or "#" is dropped.
//
// Where keeping a path and hiding a credential cannot both hold, the credential wins: "https://host:8443/@scope/f.json"
// loses "host:8443/@", a userinfo without ":" that holds "/" ("https://user/pw@host") reads as a host with a path and is
// kept, and a relative path "etc/flags@v1.json" without "./" is read as "user@host". Whatever follows the
// last "@" is shown, so a credential after the last "@" (a query token is cut with the query) is not covered by it.
func RedactURI(raw string) string {
	prefix, rest := "", raw
	scheme, hasScheme := schemeOf(raw)
	if hasScheme {
		prefix, rest = raw[:len(scheme)+3], raw[len(scheme)+3:]
	}
	switch {
	case isPath(raw, scheme, hasScheme):
	case hasScheme && atSignIsInThePath(raw):
	default:
		if i := strings.LastIndex(rest, "@"); i >= 0 {
			rest = rest[i+1:]
		}
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	return prefix + rest
}

// schemeOf is the scheme of a "scheme://" URI.
func schemeOf(raw string) (string, bool) {
	i := strings.Index(raw, "://")
	if i <= 0 || !isScheme(raw[:i]) {
		return "", false
	}
	return raw[:i], true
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

// isPath reports a file path, which holds no credential: a file URI, or a path that names itself as one.
func isPath(raw, scheme string, hasScheme bool) bool {
	if hasScheme {
		return strings.EqualFold(scheme, "file")
	}
	if len(raw) >= 5 && strings.EqualFold(raw[:5], "file:") {
		return true
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		return true
	}
	return len(raw) >= 3 && (raw[0] >= 'a' && raw[0] <= 'z' || raw[0] >= 'A' && raw[0] <= 'Z') &&
		raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/')
}

var plainHost = regexp.MustCompile(`^([A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*|\[[0-9A-Fa-f:.]+(%[A-Za-z0-9._~-]+)?\])$`)

// atSignIsInThePath reports a URI that url.Parse reads without userinfo, with a plain host and no port, so that an
// "@" in it belongs to the path, the query or the fragment.
func atSignIsInThePath(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Port() != "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	return plainHost.MatchString(u.Host)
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
