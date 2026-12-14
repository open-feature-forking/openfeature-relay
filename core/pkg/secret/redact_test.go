package secret

import (
	"context"
	"errors"
	"net/http"
	"regexp"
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
		"https://host.example/a%20b", "https://bücher.example/f.json", "grpc://[fe80::1%25eth0]:8013", "https://[::1]:8443/f.json",
		"file:///x", "FILE:/x", "File:rel/path", "file:/x@y",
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
		"https://host/@scope/pkg:1.json",
		"https://cafe\u0301.example/f.json", // a host in decomposed Unicode form
		"file:C:/flags.json", "file:C:\\flags\\f.json", "FILE:d:/x/y.json",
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
		// a password with "?" or "#": its "@" is after the first "?" or "#", so nothing is shown
		"https://user:pa#ss@host/f.json": "https://redacted",
		"https://user:pa?ss@host/f.json": "https://redacted",
		// query and fragment; an "@" in them may end a password with "?" or "#", so nothing of the address is shown
		"https://host/f.json?user=me@corp.com":               "https://host/f.json",
		"https://host/@scope/f.json?token=a@b":               "https://host/@scope/f.json",
		"https://host/f.json?email=a@b#c@d":                  "https://host/f.json",
		"https://host/?user=me@corp.com":                     "https://host/",
		"https://host?user=me@corp.com":                      "https://redacted",
		"https://host/f.json?user=me@corp.com:8080":          "https://redacted",
		"https://host/f.json?next=http://x&user=me@corp.com": "https://redacted",
		"file:C:/f.json?user=me@corp.com":                    "file:redacted",
		"file:C:/MKPW@host/f":                                "file:redacted",
		"file:C:/x:MKPW":                                     "file:redacted",
		"https://MKPW/x@host:8443/f":                         "https://host:8443/f",
		"https://host/@scope:8443/f":                         "https://scope:8443/f",
		// a userinfo that closes a bracket and holds a slash is no IPv6 address unless it is a valid one
		"https://[::1:]/MKPW@host/f":                                                    "https://host/f",
		"https://[::1:]/MKPW@host/f?x=a@b":                                              "https://redacted",
		"https://[zz::1]/MKPW@host/f":                                                   "https://host/f",
		"https://[::1]:8443/@scope/f.json?x=a@b":                                        "https://redacted",
		"https://host/f.json#MKTK":                                                      "https://host/f.json",
		"https://host/f.json?next=https://user:MKPW@other/x":                            "https://redacted",
		"https://acct.blob.core.windows.net/c/f.json?sv=2022-11-02&sig=MKTK%3D&se=2030": "https://acct.blob.core.windows.net/c/f.json",
		"https://b.s3.amazonaws.com/f.json?X-Amz-Credential=MKTK&X-Amz-Signature=MKTK":  "https://b.s3.amazonaws.com/f.json",
		"azblob://container/obj.json?domain=x&sig=MKTK":                                 "azblob://container/obj.json",
		"s3://bucket?region=x":                                                          "s3://bucket",
		"host.example/f?token=MKTK":                                                     "host.example/f",
		"https://user:MKPW@host/f?user=a@MKTK":                                          "https://redacted",
		"https://user:MKPW@host/f#a@MKTK":                                               "https://redacted",
		// an "@" only in the query or the fragment, with userinfo-like text before it: it may end a password with "?" or "#"
		"https://host:8443/f.json?user=me@corp.com&token=MKTK": "https://redacted",
		"grpcs://host:8015?user=me@corp.com&token=MKTK":        "grpcs://redacted",
		"host:8013?x=a@MKTK":         "redacted",
		"https://host:8443/f#x@MKTK": "https://redacted",
		// what the rule costs
		"https://host:8443/@scope/f.json":  "https://scope/f.json",
		"https://host/@scope/pkg:1@2.json": "https://2.json",
		"./flags@v1.json":                  "v1.json",
		"../x/flags@v1.json":               "v1.json",
		"C:\\flags\\f@v1.json":             "v1.json",
		"https://host.example/a b/c":       "https://host.example/a",
		"https://host/a\nuser:MKPW@evil":   "https://evil",
		"file:user:MKPW@host/x":            "file:redacted",
		"FILE:MKPW@host":                   "file:redacted",
		"file:a:b":                         "file:redacted",
		"https://MKTK:pa#ss@host/f":        "https://redacted",
		"https://MKTK:pa?ss@host/f":        "https://redacted",
		"https://host./x":                  "https://host",
		"https://":                         "https://redacted",
		"":                                 "",
	} {
		require.Equal(t, want, RedactURI(raw), raw)
		require.NotContains(t, RedactURI(raw), "MKPW", raw)
		require.NotContains(t, RedactURI(raw), "MKTK", raw)
	}

	long := "https://u:MKPW@host.example/" + strings.Repeat("a", 70000) + "?t=MKTK"
	require.Equal(t, "https://host.example/"+strings.Repeat("a", 70000), RedactURI(long))
}

// FuzzRedactURIHidesThePassword builds scheme://USER:PASS@HOST[:PORT]/PATH?QUERY#FRAGMENT with a user, a password and a
// query of any bytes, the marker at any position of the user, the password, the query and the fragment, and requires
// that the marker is not in the name. A userinfo without a colon is the one shape that cannot be told from a host with
// a path (see RedactURI) and is not built, nor is a user that starts with "[": a userinfo that reads as a bracketed IPv6
// address followed by "/" cannot be told from a host with a path either.
func FuzzRedactURIHidesThePassword(f *testing.F) {
	for _, seed := range []struct {
		user, pass, query, fragment string
		at                          uint8
		port                        uint16
		withPort, withFragment      bool
	}{
		{"user", "x", "t=y", "", 0, 8443, true, false}, {"user", "12/", "a=b@", "f", 1, 0, false, true},
		{"a#", "a#", "@", "@", 2, 80, true, true}, {"u?", "a?", "b@c", "", 3, 1, true, false}, {"user", "a@b@", "", "x", 4, 0, false, true},
		{"user", "%40", "u=x@", "", 5, 7, true, false}, {"u\n", "\n", "\n@", "", 6, 0, false, false}, {"user", "[", "]@", "@", 7, 9, true, true},
		{"MK", "XZ", "", "", 8, 0, true, true},
	} {
		f.Add(seed.user, seed.pass, seed.query, seed.fragment, seed.at, seed.port, seed.withPort, seed.withFragment)
	}
	f.Fuzz(func(t *testing.T, user, pass, query, fragment string, at uint8, port uint16, withPort, withFragment bool) {
		const marker = "MKXZ"
		if strings.HasPrefix(strings.TrimLeft(user, "/"), "[") {
			t.Skip("a userinfo that reads as an IPv6 host with a path: documented")
		}
		insert := func(s string) string { // the marker at a position of s that is not inside a UTF-8 sequence
			i := int(at) % (len(s) + 1)
			for i > 0 && i < len(s) && s[i]&0xC0 == 0x80 {
				i--
			}
			return s[:i] + marker + s[i:]
		}
		// the marker goes to one of the four places the property covers
		switch at % 4 {
		case 0:
			user = insert(user)
		case 1:
			pass = insert(pass)
		case 2:
			query = insert(query)
		default:
			fragment = insert(fragment)
		}
		host := "host.example"
		if withPort {
			host += ":" + strconv.Itoa(int(port))
		}
		for _, scheme := range []string{"https", "grpcs", "dns", "s3", "x"} {
			raw := scheme + "://" + user + ":" + pass + "@" + host + "/path?" + query
			if withFragment {
				raw += "#" + fragment
			}
			require.NotContains(t, RedactURI(raw), marker, raw)
			raw = scheme + "://" + user + ":" + pass + "@" + host + "/path#" + fragment + "?" + query
			require.NotContains(t, RedactURI(raw), marker, raw)
		}
	})
}

// FuzzRedactURIKeepsAPlainName builds a URI without credentials, a host (with combining marks), an optional drive
// path or "@scope" segment, and a query or fragment with an email address, and requires the name to be the URI up to
// its query.
func FuzzRedactURIKeepsAPlainName(f *testing.F) {
	f.Add("cafe\u0301", "pkg:1.json", "user=me@corp.com", true, false)
	f.Add("host", "a", "x=a@b#c@d", false, true)
	f.Fuzz(func(t *testing.T, host, seg, query string, scope, drive bool) {
		for _, r := range host + seg {
			if r == '?' || r == '#' || r == '/' || r == '@' || r == '\\' || r <= ' ' || r == 0x7f || r == 0xfffd {
				t.Skip()
			}
		}
		if strings.Contains(query, ":") || strings.ContainsAny(query, "?#") || seg == "" {
			t.Skip()
		}
		if !regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N}._-]*[\p{L}\p{M}\p{N}]$`).MatchString(host) {
			t.Skip()
		}
		path := "/" + seg
		if scope {
			path = "/@scope" + path
		}
		want := "https://" + host + path
		if strings.Contains(seg, ":") { // a ":" before the "@" is where a password would be
			require.Equal(t, "https://redacted", RedactURI(want+"?"+query+"@x.example"), "email in a query")
		} else {
			require.Equal(t, want, RedactURI(want+"?"+query+"@x.example"), "email in a query")
		}
		require.Equal(t, want, RedactURI(want))
		if drive && !strings.Contains(seg, ":") {
			require.Equal(t, "file:C:/"+seg, RedactURI("file:C:/"+seg))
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

// TestRedactURIKeepsThePathOfAUnixTarget: a Unix socket path is not a secret and a unix target has no userinfo, so
// the name keeps the path and two socket sources stay apart; query and fragment still go.
func TestRedactURIKeepsThePathOfAUnixTarget(t *testing.T) {
	for raw, want := range map[string]string{
		"grpc://unix:///tmp/s.sock":          "grpc://unix:///tmp/s.sock",
		"grpcs://unix:///tmp/s.sock":         "grpcs://unix:///tmp/s.sock",
		"unix:///tmp/s.sock":                 "unix:///tmp/s.sock",
		"unix:/tmp/s.sock":                   "unix:/tmp/s.sock",
		"GRPC://unix:/tmp/s.sock":            "GRPC://unix:/tmp/s.sock",
		"unix:///tmp/s.sock?token=MKTK#frag": "unix:///tmp/s.sock",
		"grpc://unix:/tmp/a@b/s.sock":        "grpc://unix:/tmp/a@b/s.sock",
	} {
		require.Equal(t, want, RedactURI(raw), raw)
	}
	// every other URI keeps losing userinfo, query and fragment
	for _, raw := range []string{
		// unix:// takes no authority: what the reader of the target would take for a host is userinfo or a host here
		"unix://user:MKPW@/x", "grpc://unix://user:MKPW@/x", "unix://user:MKPW@host/x", "grpcs://unix://u:MKPW@h:1/x?t=MKTK",
		"UNIX://user:MKPW@/x", "unix:///x y:MKPW@z", "unix:///x\tMKPW", "unix:///x\nfake log MKPW", "unix:////x:MKPW@y",
		"grpc://user:MKPW@host:8015/x?t=MKTK#MKTK", "grpc://unix:MKPW@host:8015/x", "https://unix:MKPW@host/f.json", "grpc://MKPW@unix:/tmp/s.sock"} {
		require.NotContains(t, RedactURI(raw), "MKPW", raw)
		require.NotContains(t, RedactURI(raw), "MKTK", raw)
	}

	require.Equal(t, "unix:///x", RedactURI("unix:///x y:pw@z"), "the path ends at a blank")
	require.Equal(t, "unix:///x", RedactURI("unix:///x\nfake log"), "the path ends at a control character")
	require.Equal(t, "unix://redacted", RedactURI("unix://user:pw@/x"), "unix:// takes an authority, which is read as before")
	require.Equal(t, "grpc://redacted", RedactURI("grpc://unix://user:pw@/x"))

	a, b := "grpc://unix:///run/a.sock", "grpc://unix:///run/b.sock"
	RegisterSources([]string{a, b})
	require.Equal(t, "grpc://unix:///run/a.sock", SourceName(a))
	require.Equal(t, "grpc://unix:///run/b.sock", SourceName(b))
}
