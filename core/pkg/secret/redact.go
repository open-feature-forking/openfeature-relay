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
	if u.Host == "" && strings.Contains(u.Opaque+u.Path, "@") {
		// "user:password@host:port" parses as the scheme "user" and the opaque "password@host:port", and
		// "dns:///user:password@host:443" has the userinfo in its path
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

// redactText redacts a source whose URI form cannot be trusted: one that url.Parse rejects (a gRPC target "host:port",
// an unencoded reserved character in a password) or reads as something else than a host. It keeps the scheme and
// drops everything up to the last "@" of the whole text, then everything from the first "?" or "#". That drops too
// much when a path or a query holds an "@"; when in doubt it drops more, because a password may hold "/", "?" and "#".
func redactText(raw string) string {
	prefix := ""
	if i := strings.Index(raw, "://"); i >= 0 {
		prefix, raw = raw[:i+3], raw[i+3:]
	}
	if i := strings.LastIndex(raw, "@"); i >= 0 {
		raw = raw[i+1:]
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return prefix + raw
}
