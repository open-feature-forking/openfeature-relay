package secret

import (
	"errors"
	"net/url"
	"strings"
)

// RedactURI is a source URI as a log line, an error or a label may show it: without userinfo, query and fragment,
// which carry passwords, tokens, signatures and presigned parameters. The result is the same for every credential
// of one source, so a label built from it does not fork a series per token.
func RedactURI(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return redactText(raw)
	}
	u.User = nil
	if strings.Contains(u.Opaque, "@") {
		// "user:password@host:port" parses as the scheme "user" and the opaque "password@host:port"
		return redactText(raw)
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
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

// redactText redacts a source that url.Parse rejects, such as a gRPC target "host:port" or a URI with an escape that
// does not parse: the text from the first "?" or "#" on goes, and so does everything up to the last "@" of the
// authority, which is the userinfo.
func redactText(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	prefix := ""
	if i := strings.Index(raw, "://"); i >= 0 {
		prefix, raw = raw[:i+3], raw[i+3:]
	}
	authority, path, hasPath := strings.Cut(raw, "/")
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	if hasPath {
		return prefix + authority + "/" + path
	}
	return prefix + authority
}
