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
