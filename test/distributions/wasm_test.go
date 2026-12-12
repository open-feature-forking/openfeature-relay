package distributions

import (
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const relayModule = "github.com/open-feature-forking/openfeature-relay/"

// FR-064, UC-024: the experimental WASM distributions link the WASM evaluator in place of the JsonLogic one.
func TestWASMDistributionsLinkTheWASMEvaluator(t *testing.T) {
	for _, name := range []string{"flagd-minimal-wasm", "flagd-testbed-wasm"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(root(t), "distributions", name, "manifest.yaml")
			b := build(t, path)
			require.NoError(t, b.err, b.out)
			info, err := buildinfo.ReadFile(binary(t, path))
			require.NoError(t, err)
			linked := map[string]bool{}
			for _, dep := range info.Deps {
				linked[dep.Path] = true
			}
			require.True(t, linked[relayModule+"evaluator/flagd-wasm"])
			require.True(t, linked["github.com/open-feature/flagd-evaluator/go"])
			require.False(t, linked["github.com/diegoholiveira/jsonlogic/v3"], "the JsonLogic engine is not linked")
		})
	}
}

// FR-064, UC-024 steps 2 to 8: flagd-minimal-wasm starts on a flag file and answers OFREP requests, single and bulk,
// with the variant its targeting rule picks.
func TestFlagdMinimalWASMServesOFREP(t *testing.T) {
	flags := filepath.Join(t.TempDir(), "flags.json")
	require.NoError(t, os.WriteFile(flags, []byte(`{"flags": {
	  "color": {"state": "ENABLED", "defaultVariant": "red", "variants": {"red": "red", "blue": "blue"},
	    "targeting": {"if": [{"sem_ver": [{"var": "version"}, "^", "1.2.0"]}, "blue", "red"]}},
	  "on": {"state": "ENABLED", "defaultVariant": "on", "variants": {"on": true, "off": false}}}}`), 0o600))
	ports := startDistribution(t, "flagd-minimal-wasm", allPortFlags, nil, flags)
	ofrep := fmt.Sprintf("http://127.0.0.1:%d/ofrep/v1/evaluate/flags", ports["ofrep-port"])

	post := func(url, body string) (int, map[string]any) {
		t.Helper()
		resp, err := http.Post(url, "application/json", strings.NewReader(body)) //nolint:noctx // a local request
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out), string(raw))
		return resp.StatusCode, out
	}

	status, res := post(ofrep+"/color", `{"context": {"version": "1.9.0"}}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "blue", res["value"])
	require.Equal(t, "TARGETING_MATCH", res["reason"])

	status, res = post(ofrep+"/color", `{"context": {"version": "2.0.0"}}`)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "red", res["value"])

	status, res = post(ofrep+"/missing", `{"context": {}}`)
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, "FLAG_NOT_FOUND", res["errorCode"])

	status, res = post(ofrep, `{"context": {"version": "1.2.5"}}`)
	require.Equal(t, http.StatusOK, status)
	values := map[string]any{}
	for _, f := range res["flags"].([]any) {
		entry := f.(map[string]any)
		values[entry["key"].(string)] = entry["value"]
	}
	require.Equal(t, map[string]any{"color": "blue", "on": true}, values)
}
