package flagd

import (
	"context"
	"math"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// per-eval failures driven by eval context must not log above debug (flagd#2018)
func TestHotPathLoggingIsDebugOnly(t *testing.T) {
	const source = "testSource"
	const flagKey = "flag"

	tests := map[string]struct {
		targeting string
		context   map[string]any
		// wantErr marks a rule whose result is no variant of the flag: the evaluation fails with an error code.
		wantErr bool
	}{
		"targeting result is no variant of the flag": {
			targeting: `{"var": "color"}`,
			context:   map[string]any{"color": "xyz"},
			wantErr:   true,
		},
		"targeting rule with an unknown operator": {
			targeting: `{"nosuchop": [1]}`,
			context:   map[string]any{},
			wantErr:   true,
		},
		"context holds a value that cannot be encoded": {
			targeting: `{"if": [{"==": [{"var": "email"}, "abc"]}, "on", "off"]}`,
			context:   map[string]any{"n": math.Inf(1)},
			wantErr:   true,
		},
		"rule result cannot be encoded": {
			targeting: `{"*": [{"var": "n"}, 10]}`,
			context:   map[string]any{"n": 1e308},
			wantErr:   true,
		},
		"resolve names no variant of the flag": {
			targeting: `{"resolve": ["xyz"]}`,
			context:   map[string]any{},
			wantErr:   true,
		},
		"starts_with absent property": {
			targeting: `{"if": [{"starts_with": [{"var": "email"}, "abc"]}, "on", "off"]}`,
			context:   map[string]any{},
		},
		"starts_with wrong type": {
			targeting: `{"if": [{"starts_with": [{"var": "email"}, "abc"]}, "on", "off"]}`,
			context:   map[string]any{"email": 42},
		},
		"ends_with absent property": {
			targeting: `{"if": [{"ends_with": [{"var": "email"}, "abc"]}, "on", "off"]}`,
			context:   map[string]any{},
		},
		"sem_ver absent property": {
			targeting: `{"if": [{"sem_ver": [{"var": "version"}, ">=", "1.0.0"]}, "on", "off"]}`,
			context:   map[string]any{},
		},
		"sem_ver invalid version": {
			targeting: `{"if": [{"sem_ver": [{"var": "version"}, ">=", "1.0.0"]}, "on", "off"]}`,
			context:   map[string]any{"version": "not-a-version"},
		},
		"fractional missing targetingKey": {
			targeting: `{"fractional": [["on", 50], ["off", 50]]}`,
			context:   map[string]any{},
		},
		"fractional empty targetingKey": {
			targeting: `{"fractional": [["on", 50], ["off", 50]]}`,
			context:   map[string]any{"targetingKey": ""},
		},
		"resolve absent variant property": {
			targeting: `{"resolve": [{"var": "variant"}]}`,
			context:   map[string]any{},
		},
		"resolve non-finite metadata": {
			targeting: `{"resolve": ["on", null, [["share", {"/": [{"var": "hits"}, 0]}]]]}`,
			context:   map[string]any{"hits": 1},
		},
		"$flagd in context": {
			targeting: `{"if": [{"==": [{"var": "email"}, "abc"]}, "on", "off"]}`,
			context:   map[string]any{"$flagd": map[string]any{"flagKey": "spoofed"}},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.DebugLevel)
			log := logger.NewLogger(zap.New(core), false)
			s, err := store.NewStore(log, []string{source})
			require.NoError(t, err)
			je := NewJSON(log, s)
			je.store.Update(source, []model.Flag{{
				Key:            flagKey,
				State:          "ENABLED",
				DefaultVariant: "off",
				Variants:       map[string]any{"on": "on", "off": "off"},
				Targeting:      []byte(tt.targeting),
			}}, model.Metadata{}, false)
			logs.TakeAll()

			value, _, _, _, err := je.ResolveStringValue(context.Background(), "default", flagKey, tt.context)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, "off", value)
			}

			for _, e := range logs.All() {
				assert.LessOrEqual(t, e.Level, zapcore.DebugLevel, "unexpected %s log: %s", e.Level, e.Message)
			}
		})
	}
}

// TestHotPathBulkLoggingIsDebugOnly pins that a bulk request does not log one line per flag it fails on: the
// failures are answered in the response, and only the debug level may tell them apart.
func TestHotPathBulkLoggingIsDebugOnly(t *testing.T) {
	const source = "testSource"
	core, logs := observer.New(zapcore.DebugLevel)
	log := logger.NewLogger(zap.New(core), false)
	s, err := store.NewStore(log, []string{source})
	require.NoError(t, err)
	je := NewJSON(log, s)
	je.store.Update(source, []model.Flag{
		{
			Key: "ok", State: "ENABLED", DefaultVariant: "off",
			Variants: map[string]any{"on": "on", "off": "off"},
		},
		{
			Key: "bad", State: "ENABLED", DefaultVariant: "off",
			Variants:  map[string]any{"on": "on", "off": "off"},
			Targeting: []byte(`{"var": "color"}`),
		},
		{
			Key: "bad2", State: "ENABLED", DefaultVariant: "off",
			Variants:  map[string]any{"on": "on", "off": "off"},
			Targeting: []byte(`{"resolve": ["xyz"]}`),
		},
	}, model.Metadata{}, false)
	logs.TakeAll()

	results, _, err := je.Evaluate(context.Background(), evaluator.Request{
		Bulk: true, Context: map[string]any{"color": "xyz"},
	}, nil)
	require.NoError(t, err)
	errored := 0
	for _, r := range results {
		if r.ErrorCode != "" {
			errored++
		}
	}
	require.Equal(t, 2, errored, "the bulk response still reports each failed flag")

	for _, e := range logs.All() {
		assert.LessOrEqual(t, e.Level, zapcore.DebugLevel, "unexpected %s log: %s", e.Level, e.Message)
	}
}
