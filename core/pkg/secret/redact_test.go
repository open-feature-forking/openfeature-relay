package secret

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRedactURIShapes pins the display name of every shape that the three verifications of the pull request reported,
// and the ones of the rule. MKPW is a password, MKTK a token: neither may be in a name, except in the one documented
// shape below, which is kept.
func TestRedactURIShapes(t *testing.T) {
	plain := []string{
		"https://host.example/flags.json",
		"HTTPS://Host.Example/Flags.JSON",
		"http://127.0.0.1:8015",
		"host:8013",
		"file:/etc/flags.json",
		"file:///etc/flags.json",
		"ns/name",
		"dns:///host:443",
		"https://host.example/a b/c",
		"https://host.example/a%20b",
		"grpc://host:8015/",
		"s3://bucket/key.json",
		"envoy://host:9211/svc",
		"core.openfeature.dev/ns/crd",
		"/etc/flags.json",
		"C:\\flags\\f.json",
		"C:/flags/f.json",
		"my_host:8015",
		"https://my_host/f.json",
		"[::1]:8443",
		"https://host/@scope/f.json",
		"https://host.example/pkg@1.2/flags.json",
		"https://[::1]/@scope/f.json",
		"https://host-1.example/a@b/c",
		"file:///etc/flags@v1.json",
		"file:/etc/flags@v1.json",
		"FILE:///etc/flags@v1.json",
		"/etc/flags@v1.json",
		"etc/flags@v1.json",
		"file://host/p@q",
		"https://MKPW/x@host/f.json",
	}
	for _, raw := range plain {
		require.Equal(t, raw, RedactURI(raw), "a source without credentials is shown as it is")
	}

	for raw, want := range map[string]string{
		// userinfo
		"https://user:pa55@host.example/flags.json": "https://host.example/flags.json",
		"https://MKPW@host.example/f.json":          "https://host.example/f.json",
		"https://:MKPW@host/f.json":                 "https://host/f.json",
		"//user:MKPW@host/f.json":                   "//host/f.json",
		"https://user:MKPW@[::1]:8443/f.json":       "https://[::1]:8443/f.json",
		"https://user:MKPW%2540x@host/f.json":       "https://host/f.json",
		"https://user:MKPW%40x@host/f.json":         "https://host/f.json",
		"https://user:MKPW @host/f.json":            "https://host/f.json",
		"https://user:MKPW\n@host/f.json":           "https://host/f.json",
		"https://user:pa@ss@host/f":                 "https://host/f",
		"http://user:p@ss%zz@host/f?token=MKTK":     "http://host/f",
		"dns:///user:pw@host:443":                   "dns:///host:443",
		"user:pw@host:8013":                         "host:8013",
		"user:MKPW@host:8013":                       "host:8013",
		"user:MKPW://x@host":                        "host",
		"user:MKPW@host/f?token=MKTK":               "host/f",
		"mailto:x@y?token=MKTK":                     "y",
		"file://user:pw@host/x":                     "file://host/x",
		// a password that a parser reads as a port or a path
		"https://user:12/MKPW@host/f.json":          "https://host/f.json",
		"grpcs://user:8015/MKPW@host:8015":          "grpcs://host:8015",
		"https://user:pa/ss@host/f.json?token=MKTK": "https://host/f.json",
		// a password with "?" or "#": what follows is dropped with the query, and so is the rest of the authority
		"https://user:pa#ss@host/f.json": "https://user",
		"https://user:pa?ss@host/f.json": "https://user",
		// query and fragment
		"https://host/f.json?user=me@corp.com":                                          "https://host/f.json",
		"https://host/@scope/f.json?token=a@b":                                          "https://host/@scope/f.json",
		"https://host/f.json?email=a@b#c@d":                                             "https://host/f.json",
		"https://host/f.json#MKTK":                                                      "https://host/f.json",
		"https://host/f.json?next=https://user:MKPW@other/x":                            "https://host/f.json",
		"https://acct.blob.core.windows.net/c/f.json?sv=2022-11-02&sig=MKTK%3D&se=2030": "https://acct.blob.core.windows.net/c/f.json",
		"https://b.s3.amazonaws.com/f.json?X-Amz-Credential=MKTK&X-Amz-Signature=MKTK":  "https://b.s3.amazonaws.com/f.json",
		"azblob://container/obj.json?domain=x&sig=MKTK":                                 "azblob://container/obj.json",
		"s3://bucket?region=x":                                                          "s3://bucket",
		"host.example/f?token=MKTK":                                                     "host.example/f",
		"https://user:MKPW@host/f?user=a@MKTK":                                          "https://host/f",
		"https://user:MKPW@host/f#a@MKTK":                                               "https://host/f",
		// an "@" only in the query or the fragment, and a port: it may end a password with "?" or "#", so only the host stays
		"https://host:8443/f.json?user=me@corp.com&token=MKTK": "https://host",
		"grpcs://host:8015?user=me@corp.com&token=MKTK":        "grpcs://host",
		"host:8013?x=a@MKTK":         "host",
		"https://host:8443/f#x@MKTK": "https://host",
		// what the rule costs
		"https://host:8443/@scope/f.json": "https://scope/f.json",
		"./flags@v1.json":                 "v1.json",
		"../x/flags@v1.json":              "v1.json",
		"C:\\flags\\f@v1.json":            "v1.json",
		"https://host./x":                 "https://host",
		"https://":                        "https://redacted",
		"":                                "",
	} {
		require.Equal(t, want, RedactURI(raw), raw)
		require.NotContains(t, RedactURI(raw), "MKPW", raw)
		require.NotContains(t, RedactURI(raw), "MKTK", raw)
	}

	long := "https://u:MKPW@host.example/" + strings.Repeat("a", 70000) + "?t=MKTK"
	require.Equal(t, "https://host.example/"+strings.Repeat("a", 70000), RedactURI(long))
}

// FuzzRedactURIHidesThePassword builds scheme://USER:PASS@HOST[:PORT]/PATH?QUERY with a password and a query of any
// bytes that hold a marker, and requires that the marker is not in the name.
func FuzzRedactURIHidesThePassword(f *testing.F) {
	for _, seed := range []struct{ pass, query string }{
		{"x", "t=y"}, {"12/", "a=b@"}, {"a#", "@"}, {"a?", "b@c"}, {"a@b@", ""}, {"%40", "u=x@"}, {"\n", "\n@"}, {"[", "]@"},
	} {
		f.Add(seed.pass, seed.query, true, uint16(8443))
		f.Add(seed.pass, seed.query, false, uint16(0))
	}
	f.Fuzz(func(t *testing.T, pass, query string, port bool, portNumber uint16) {
		const marker = "MKXZ"
		pass, query = pass+marker, "q="+marker+query
		host := "host.example"
		if port {
			host += ":" + strconv.Itoa(int(portNumber))
		}
		for _, scheme := range []string{"https", "grpcs", "dns", "s3", "x"} {
			raw := scheme + "://user:" + pass + "@" + host + "/path?" + query
			require.NotContains(t, RedactURI(raw), marker, raw)
			raw = scheme + "://user:" + pass + "@" + host + "/path#" + query
			require.NotContains(t, RedactURI(raw), marker, raw)
		}
	})
}

func TestRedactURIGivesOneLabelForEveryToken(t *testing.T) {
	require.Equal(t, RedactURI("https://h/f?token=a"), RedactURI("https://h/f?token=b&sig=c"))
}

func TestRedactErrorRewritesTheURLOfTheTransportError(t *testing.T) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"http://user:pa55@127.0.0.1:1/f.json?token=tok3n", http.NoBody)
	require.NoError(t, err)
	_, err = http.DefaultClient.Do(req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "tok3n", "the premise: the standard library repeats the query")

	redacted := RedactError(err)
	require.False(t, strings.Contains(redacted.Error(), "tok3n") || strings.Contains(redacted.Error(), "pa55"), redacted.Error())
	require.Contains(t, redacted.Error(), "127.0.0.1:1/f.json")
	require.ErrorContains(t, redacted, "connection refused")

	plain := errors.New("plain")
	require.Equal(t, plain, RedactError(plain))
	require.NoError(t, RedactError(nil))
}

func TestSourceNamesAreStableAndTellSourcesApart(t *testing.T) {
	a := "https://host.example/f.json?sig=SECRET-ONE"
	b := "https://host.example/f.json?sig=SECRET-TWO"
	c := "https://other.example/f.json"
	RegisterSources([]string{a, b, c})

	require.Equal(t, "https://host.example/f.json (source 1)", SourceName(a))
	require.Equal(t, "https://host.example/f.json (source 2)", SourceName(b))
	require.Equal(t, "https://other.example/f.json", SourceName(c), "a source whose name is unique has none added")
	require.Equal(t, "https://unregistered.example/f", SourceName("https://unregistered.example/f?t=1"))
	RegisterSources([]string{a, b, c})
	require.Equal(t, "https://host.example/f.json (source 1)", SourceName(a), "registering again changes nothing")
}
