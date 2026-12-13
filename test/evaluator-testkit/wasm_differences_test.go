package evaluatortestkit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator/typed"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	flagdeval "github.com/open-feature-forking/openfeature-relay/evaluator/flagd"
	flagdwasm "github.com/open-feature-forking/openfeature-relay/evaluator/flagd-wasm"
	"github.com/stretchr/testify/require"
)

var updateDifferences = flag.Bool("update-differences", false,
	"rewrite testdata/flagd_wasm_differences.golden from the current behaviour")

const differencesFile = "testdata/flagd_wasm_differences.golden"

// probeFlags exercise the rules where the WASM evaluator's engine documents its own semantics: sem_ver's ^ and ~,
// operators given invalid input, fractional bucketing, arithmetic on missing or non-numeric values, rules that fail,
// the resolve operator, $-prefixed metadata keys and disabled flags.
const probeFlags = `{
  "metadata": {"flagSetId": "probes", "$setInternal": "s"},
  "flags": {
    "semver-caret": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"sem_ver": [{"var": "version"}, "^", "1.2.3"]}, "on", "off"]}},
    "semver-caret-zero": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"sem_ver": [{"var": "version"}, "^", "0.2.3"]}, "on", "off"]}},
    "semver-tilde": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"sem_ver": [{"var": "version"}, "~", "1.2.3"]}, "on", "off"]}},
    "semver-ge": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"sem_ver": [{"var": "version"}, ">=", "1.2.3"]}, "on", "off"]}},
    "semver-whole-rule": {"state": "ENABLED", "defaultVariant": "off", "variants": {"true": "yes", "false": "no", "off": "off"},
      "targeting": {"sem_ver": [{"var": "version"}, ">=", "1.2.3"]}},
    "starts-with-number": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"starts_with": [{"var": "n"}, "1"]}, "on", "off"]}},
    "ends-with-whole-rule": {"state": "ENABLED", "defaultVariant": "off", "variants": {"true": "yes", "false": "no", "off": "off"},
      "targeting": {"ends_with": [{"var": "n"}, "1"]}},
    "fractional": {"state": "ENABLED", "defaultVariant": "a", "variants": {"a": "a", "b": "b", "c": "c"},
      "targeting": {"fractional": [["a", 34], ["b", 33], ["c", 33]]}},
    "fractional-by-email": {"state": "ENABLED", "defaultVariant": "a", "variants": {"a": "a", "b": "b"},
      "targeting": {"fractional": [{"var": "email"}, ["a", 50], ["b", 50]]}},
    "arithmetic": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{">": [{"+": [{"var": "n"}, 1]}, 0]}, "on", "off"]}},
    "unknown-variant": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"==": [{"var": "version"}, "1.2.3"]}, "nope", "off"]}},
    "unknown-operator": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{"no_such_operator": [1]}, "on", "off"]}},
    "resolve": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"resolve": ["on", "CUSTOM_REASON", [["rule", "r"]]]}},
    "metadata-keys": {"state": "ENABLED", "defaultVariant": "on", "variants": {"on": "on"},
      "metadata": {"owner": "team", "$internal": "x"},
      "targeting": {"if": [{"==": [{"var": "n"}, "never"]}, "on", "on"]}},
    "disabled": {"state": "DISABLED", "defaultVariant": "on", "variants": {"on": "on"}, "metadata": {"owner": "team"}},
    "timestamp": {"state": "ENABLED", "defaultVariant": "off", "variants": {"on": "on", "off": "off"},
      "targeting": {"if": [{">": [{"var": "$flagd.timestamp"}, 0]}, "on", "off"]}}
  }
}`

var probeContexts = []typedContext{
	{"empty", map[string]any{}},
	{"v1.0.0", map[string]any{"version": "1.0.0", "targetingKey": "user-1"}},
	{"v1.2.3", map[string]any{"version": "1.2.3", "targetingKey": "user-2"}},
	{"v1.2.9", map[string]any{"version": "1.2.9", "targetingKey": "user-3"}},
	{"v1.5.0", map[string]any{"version": "1.5.0", "targetingKey": "user-4"}},
	{"v2.0.0", map[string]any{"version": "2.0.0", "targetingKey": "user-5"}},
	{"v0.2.9", map[string]any{"version": "0.2.9", "targetingKey": "user-6"}},
	{"v0.3.0", map[string]any{"version": "0.3.0", "targetingKey": "user-7"}},
	{"v1.2.4-beta", map[string]any{"version": "1.2.4-beta", "targetingKey": "user-8"}},
	{"invalid-version", map[string]any{"version": "not-a-version", "targetingKey": "user-9"}},
	{"n-number", map[string]any{"n": 11, "email": "a@b.c", "targetingKey": "user-10"}},
	{"n-string", map[string]any{"n": "abc", "email": "x@y.z", "targetingKey": "user-11"}},
	{"n-numeric-string", map[string]any{"n": "11", "targetingKey": "user-12"}},
}

type typedContext struct {
	name    string
	context map[string]any
}

func probeEvaluator(t *testing.T, factory evaluator.Factory) evaluator.IResolver {
	t.Helper()
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"probes"})
	require.NoError(t, err)
	_, err = flagdformat.NewFormat(st, log).Accept(context.Background(), configformat.Input{Source: "probes", Data: probeFlags})
	require.NoError(t, err)
	ev, err := factory.Create(evaluator.Settings{Store: st, Logger: log})
	require.NoError(t, err)
	if closer, ok := ev.(interface{ Close() error }); ok {
		t.Cleanup(func() { _ = closer.Close() })
	}
	return typed.New(ev)
}

func render(v evaluator.AnyValue) string {
	keys := make([]string, 0, len(v.Metadata))
	for k := range v.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	md := make([]string, 0, len(keys))
	for _, k := range keys {
		b, _ := json.Marshal(v.Metadata[k])
		md = append(md, k+"="+string(b))
	}
	return fmt.Sprintf("value=%#v variant=%q reason=%s err=%v metadata={%s}", v.Value, v.Variant, v.Reason, v.Error,
		strings.Join(md, ","))
}

// The probes resolve through evaluator/flagd and the WASM evaluator; the golden records every probe whose answers
// differ, with both answers. docs/relay/flagd-wasm.md gives the cause of each.
func TestWASMEvaluatorDifferences(t *testing.T) {
	flagdEv := probeEvaluator(t, flagdeval.Factory{})
	wasmEv := probeEvaluator(t, flagdwasm.Factory{})

	var config struct {
		Flags map[string]json.RawMessage `json:"flags"`
	}
	require.NoError(t, json.Unmarshal([]byte(probeFlags), &config))
	keys := make([]string, 0, len(config.Flags))
	for key := range config.Flags {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var out strings.Builder
	same := 0
	for _, key := range keys {
		for _, c := range probeContexts {
			want := render(flagdEv.ResolveAsAnyValue(context.Background(), "probe", key, c.context))
			got := render(wasmEv.ResolveAsAnyValue(context.Background(), "probe", key, c.context))
			if want == got {
				same++
				continue
			}
			fmt.Fprintf(&out, "%s ctx=%s\n- flagd: %s\n+ wasm:  %s\n", key, c.name, want, got)
		}
	}
	got := fmt.Sprintf("probes: %d, same: %d\n%s", len(keys)*len(probeContexts), same, out.String())
	if *updateDifferences {
		require.NoError(t, os.WriteFile(differencesFile, []byte(got), 0o600))
		return
	}
	want, err := os.ReadFile(differencesFile)
	require.NoError(t, err)
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	require.Equal(t, string(want), got, "record the differences with -update-differences and update docs/relay/flagd-wasm.md")
}
