package http

import (
	"net/http"
	"net/url"
	"strings"
)

// guardRedirects makes client send the credentials of the source to the host of the source only. Go removes
// Authorization, Www-Authenticate and Cookie on a redirect to another host and keeps every other header, so a header
// of headers or headersFrom (X-Api-Key and the like) would reach a host the operator never named. A request to
// another host, or one that downgrades https to http, goes without those headers and without the OAuth token; a
// redirect on the same host is followed as before.
func guardRedirects(client *http.Client, source string, headers map[string]string) {
	origin, err := url.Parse(source)
	if err != nil {
		return
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	// the OAuth transport adds the token to every request that passes it, a redirected one included
	client.Transport = &redirectGuard{origin: origin, headers: names, trusted: base, other: http.DefaultTransport}
}

type redirectGuard struct {
	origin  *url.URL
	headers []string
	// trusted sends the request of the source, with its credentials; other sends one that was redirected away.
	trusted http.RoundTripper
	other   http.RoundTripper
}

func (g *redirectGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if g.sameOrigin(req.URL) {
		return g.trusted.RoundTrip(req)
	}
	stripped := req.Clone(req.Context())
	for _, name := range g.headers {
		stripped.Header.Del(name)
	}
	stripped.Header.Del("Authorization")
	return g.other.RoundTrip(stripped)
}

// sameOrigin is the host without its port, compared case-insensitively, and no step from https to http. Go's own policy
// is laxer in two ways, which makes the guard visible against released flagd: it also sends Authorization to a
// subdomain of the host, and after a step from https to http on the same host. A different port on the same host is
// the same origin here, as it is for Go, so it still receives the secrets.
func (g *redirectGuard) sameOrigin(target *url.URL) bool {
	if !strings.EqualFold(g.origin.Hostname(), target.Hostname()) {
		return false
	}
	return g.origin.Scheme != "https" || target.Scheme == "https"
}
