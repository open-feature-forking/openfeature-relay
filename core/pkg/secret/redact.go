package secret

import (
	"errors"
	"net/url"
	"strings"
)

// RedactURI is a source URI as a log line, an error or a label may show it: without userinfo, query and fragment,
// which carry passwords, tokens, signatures and presigned parameters. It works on the text and does not depend on
// url.Parse reading the URI the way its writer meant: a password may hold "/", "?", "#", "@" or start with digits, so
// that a parser takes it for a port or a path. It drops everything between "://" (or the start) and the last "@" of
// the text, then everything from the first "?" or "#". When a path or a query holds an "@", it drops more than the
// credentials; the name is only shown. A URI without credentials, query or fragment comes back unchanged, byte for
// byte. The result is the same for every credential of one source, so a label built from it does not fork a series
// per token.
func RedactURI(raw string) string {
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

// RedactError returns err with the URL of a *url.Error redacted. The standard library repeats the request URL in such
// an error, with its query. Any other error is returned as it is.
func RedactError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	return &url.Error{Op: urlErr.Op, URL: RedactURI(urlErr.URL), Err: urlErr.Err}
}
