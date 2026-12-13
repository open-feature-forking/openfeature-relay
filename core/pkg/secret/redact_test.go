package secret

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedactURIDropsEveryCredentialShape(t *testing.T) {
	for name, tt := range map[string]struct{ raw, want string }{
		"userinfo":                 {"https://user:pa55@host.example/flags.json", "https://host.example/flags.json"},
		"query token":              {"https://host.example/flags.json?token=tok3n", "https://host.example/flags.json"},
		"SAS":                      {"https://acct.blob.core.windows.net/c/f.json?sv=2022&sig=s1g", "https://acct.blob.core.windows.net/c/f.json"},
		"presigned":                {"https://b.s3.amazonaws.com/f.json?X-Amz-Signature=s1g&X-Amz-Credential=k", "https://b.s3.amazonaws.com/f.json"},
		"empty query":              {"https://host.example/f?", "https://host.example/f"},
		"fragment":                 {"https://host.example/f#tok3n", "https://host.example/f"},
		"all of them":              {"grpc://u:p@host:8015/path?a=b#c", "grpc://host:8015/path"},
		"file":                     {"file:/etc/flags.json", "file:/etc/flags.json"},
		"resource":                 {"ns/name", "ns/name"},
		"slash in the password":    {"https://user:pa/ss@host/f.json?token=tok3n", "https://host/f.json"},
		"hash in the password":     {"https://user:pa#ss@host/f.json", "https://host/f.json"},
		"question in the password": {"https://user:pa?ss@host/f.json", "https://host/f.json"},
		"dns authority form":       {"dns:///user:pw@host:443", "dns://host:443"},
		"opaque host:port":         {"user:password@host:8013", "host:8013"},
		"empty":                    {"", ""},
		"unparsable":               {"http://user:p@ss%zz@host/f?token=tok3n", "http://host/f"},
		"host:port":                {"127.0.0.1:8015", "127.0.0.1:8015"},
		"host:port at":             {"user:pw@127.0.0.1:8015?x=y", "127.0.0.1:8015"},
		"no scheme":                {"host.example/f?token=tok3n", "host.example/f"},
		"opaque query":             {"mailto:x@y?token=tok3n", "y"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tt.want, RedactURI(tt.raw))
		})
	}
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

// TestRedactURIHidesAnyPassword puts passwords that a parser misreads (a port, a path, a query, a fragment, a second
// host) into every URI shape of a source and requires that no part of the password or the token survives.
func TestRedactURIHidesAnyPassword(t *testing.T) {
	passwords := []string{
		"12/MKPW", "8015/MKPW", "1/2/MKPW", "MKPW", "MKPW/x", "a?MKPW", "a#MKPW", "a@MKPW", "a@b@MKPW", "p%zzMKPW", "MKPW%40x",
		"::MKPW", "[MKPW", "MKPW]", "//MKPW", "MKPW ", " MKPW", "ä-MKPW", "%MKPW", "80:MKPW", "MKPW:8015", "1.2.3.4/MKPW",
	}
	templates := []string{
		"https://user:%s@host.example/f.json", "https://user:%s@host.example:8443/f.json?token=MKTK",
		"http://u:%s@127.0.0.1:8015", "grpcs://user:%s@host:8015", "grpc://user:%s@host:8015/path?x=MKTK#MKTK",
		"dns:///user:%s@host:443", "user:%s@host:8013", "https://%s@host.example/f.json", "azblob://user:%s@c/o?sig=MKTK",
		"HTTPS://User:%s@Host.example/F.json", "envoy://user:%s@host:9211/svc",
	}
	for _, template := range templates {
		for _, password := range passwords {
			if template == "https://%s@host.example/f.json" && strings.Contains(password, "/") {
				// a userinfo without ":" that holds "/" reads as a plain host and a path with an "@": see RedactURI
				continue
			}
			raw := strings.Replace(template, "%s", password, 1)
			shown := RedactURI(raw)
			for _, marker := range []string{"MKPW", "MKTK"} {
				require.NotContains(t, shown, marker, "%q shows %q", raw, shown)
			}
			require.NotContains(t, shown, "@", "%q shows %q", raw, shown)
			require.NotContains(t, shown, "?", raw)
		}
	}
}

// TestRedactURIKeepsAURIWithoutCredentialsAsItIs: the text of a plain source is what main shows, byte for byte.
func TestRedactURIKeepsAURIWithoutCredentialsAsItIs(t *testing.T) {
	for _, plain := range []string{
		"https://host.example/flags.json", "HTTPS://Host.Example/Flags.JSON", "http://127.0.0.1:8015", "host:8013",
		"file:/etc/flags.json", "file:///etc/flags.json", "ns/name", "dns:///host:443", "https://host.example/a b/c",
		"https://host.example/a%20b", "grpc://host:8015/", "s3://bucket/key.json", "envoy://host:9211/svc", "  ",
	} {
		require.Equal(t, plain, RedactURI(plain))
	}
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

// TestRedactURIKeepsAtSignsOfAPath: userinfo sits in the authority. A URI with a scheme, no userinfo and a plain host
// (letters, digits, dots, hyphens, a bracketed IPv6) holds its "@" in the path, which is not a credential.
func TestRedactURIKeepsAtSignsOfAPath(t *testing.T) {
	for _, plain := range []string{
		"https://host/@scope/f.json", "https://host.example/pkg@1.2/flags.json", "https://[::1]/@scope/f.json",
		"https://host-1.example/a@b/c", "file:///etc/flags@v1.json", "file:/etc/flags@v1.json", "FILE:///etc/flags@v1.json",
		"/etc/flags@v1.json", "./flags@v1.json", "../x/flags@v1.json", `C:\flags\f@v1.json`, "C:/flags/f@v1.json",
	} {
		require.Equal(t, plain, RedactURI(plain))
	}
	// the query goes whatever it holds
	require.Equal(t, "https://host/@scope/f.json", RedactURI("https://host/@scope/f.json?token=a@b"))
	require.Equal(t, "https://host/f.json", RedactURI("https://host/f.json?email=a@b#c@d"))
}

// TestRedactURIConflictShapesAreRedacted lists the shapes where keeping a path and hiding a credential cannot both
// hold; they are redacted. With a scheme and a port in the authority, an "@" in the path is taken for the end of a
// password that holds a "/", because "user:12/pw@host" parses as the host "user" with the port 12.
func TestRedactURIConflictShapesAreRedacted(t *testing.T) {
	for raw, want := range map[string]string{
		"https://user:12/MKPW@host/f.json":       "https://host/f.json",
		"grpcs://user:8015/MKPW@host:8015":       "grpcs://host:8015",
		"https://host:8443/@scope/f.json":        "https://scope/f.json", // a legitimate path, redacted with it
		"dns:///user:MKPW@host:443":              "dns://host:443",
		"x:///path@v":                            "x://v", // an empty host, but for file:
		"user:MKPW://x@host":                     "host",  // a rejected URI: no scheme, so everything up to the last @ goes
		"user:MKPW@host:8013":                    "host:8013",
		"etc/flags@v1.json":                      "v1.json", // a relative path without ./ is taken for user@host
		"https://user:pa/ss@host/f.json":         "https://host/f.json",
		"https://user:pa#ss@host/f.json":         "https://host/f.json",
		"https://user:pa?ss@host/f.json":         "https://host/f.json",
		"http://user:p@ss%zz@host/f?token=tok3n": "http://host/f",
	} {
		require.Equal(t, want, RedactURI(raw), raw)
	}
}

// TestRedactURIHidesTheMarkerOfEveryReportedShape holds the shapes that the two verifications of the pull request
// reported, each with a marker in the credential.
func TestRedactURIHidesTheMarkerOfEveryReportedShape(t *testing.T) {
	long := "https://u:MKPW@host.example/" + strings.Repeat("a", 70000) + "?t=MKTK"
	for name, raw := range map[string]string{
		"port-like password":      "https://user:12/MKPW@host/f.json",
		"grpc port-like password": "grpcs://user:8015/MKPW@host:8015",
		"ipv6":                    "https://user:MKPW@[::1]:8443/f.json",
		"double encoded at":       "https://user:MKPW%2540x@host/f.json",
		"percent encoded at":      "https://user:MKPW%40x@host/f.json",
		"empty user":              "https://:MKPW@host/f.json",
		"no password":             "https://MKPW@host/f.json",
		"scheme relative":         "//user:MKPW@host/f.json",
		"whitespace":              "https://user:MKPW @host/f.json",
		"newline":                 "https://user:MKPW\n@host/f.json",
		"fragment token":          "https://host/f.json#MKTK",
		"azure sas":               "https://acct.blob.core.windows.net/c/f.json?sv=2022-11-02&sig=MKTK%3D&se=2030",
		"s3 presigned":            "https://b.s3.amazonaws.com/f.json?X-Amz-Credential=MKTK&X-Amz-Signature=MKTK",
		"azblob query":            "azblob://container/obj.json?domain=x&sig=MKTK",
		"schemeless rejected":     "user:MKPW://x@host",
		"schemeless target":       "user:MKPW@host:8013",
		"dns authority":           "dns:///user:MKPW@host:443",
		"70 KB":                   long,
		"query holds at":          "https://host/f.json?next=https://user:MKPW@other/x",
	} {
		shown := RedactURI(raw)
		require.NotContains(t, shown, "MKPW", name)
		require.NotContains(t, shown, "MKTK", name)
		require.NotContains(t, shown, "\n", name)
	}
	for name, raw := range map[string]string{
		"windows":    `C:\flags\f.json`,
		"kubernetes": "ns/crd-name",
		"file":       "file:/etc/flags.json",
		"empty":      "",
	} {
		require.Equal(t, raw, RedactURI(raw), name)
	}
}
