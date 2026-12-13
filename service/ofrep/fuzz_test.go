package ofrep

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
)

func FuzzExtractOfrepRequest(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `{"context":{}}`, `{"context":{"targetingKey":"u1","email":"a@b.c","n":1.5,"b":true,"nested":{"x":[1,2]}}}`,
		`{"context":"not a map"}`, `{"context":null}`, `{"context":[1]}`, `[]`, `null`, `{"context":{`, `{"unknown":1}`,
		`{"context":{"targetingKey":"u1"}}{"context":{}}`,
	} {
		f.Add(s)
	}
	log := logger.NewLogger(nil, false)
	f.Fuzz(func(t *testing.T, body string) {
		decode := func() (any, error) {
			req, err := http.NewRequest(http.MethodPost, "/ofrep/v1/evaluate/flags/f", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			r, err := extractOfrepRequest(req)
			return r.Context, err
		}
		ctx1, err1 := decode()
		ctx2, err2 := decode()
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(ctx1, ctx2) {
			t.Fatalf("decoding is not deterministic for %q", body)
		}

		static := map[string]any{"static": "v", "targetingKey": "static-key"}
		headers := http.Header{"X-Tier": []string{"premium"}}
		mappings := map[string]string{"X-Tier": "tier"}
		request, _ := extractOfrepRequest(mustRequest(t, body))
		got := flagdContext(log, "id", request, static, headers, mappings)
		again := flagdContext(log, "id", request, static, headers, mappings)
		if !reflect.DeepEqual(got, again) {
			t.Fatalf("flagdContext is not deterministic for %q", body)
		}
		// the static context and the headers win over what a client sends, whatever the body holds
		if got["static"] != "v" || got["targetingKey"] != "static-key" || got["tier"] != "premium" {
			t.Fatalf("a request context overrode configured values: %v", got)
		}
		if len(static) != 2 || static["static"] != "v" || static["targetingKey"] != "static-key" {
			t.Fatalf("flagdContext changed the static context: %v", static)
		}
	})
}

func mustRequest(t *testing.T, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return req
}
