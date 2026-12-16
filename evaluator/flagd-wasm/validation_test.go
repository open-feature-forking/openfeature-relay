package flagdwasm

import (
	"context"
	"testing"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	fe "github.com/open-feature/flagd-evaluator/go"
	"github.com/stretchr/testify/require"
)

// validFlags is a configuration flagd's format accepts and the flagd flag schema accepts too.
const validFlags = `{"flags":{"t":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"off",` +
	`"targeting":{"if":[{"ends_with":[{"var":"email"},"@example.com"]},"on","off"]}}}}`

// schemaInvalid is a store record the flagd flag schema rejects (flag metadata values are strings, numbers or
// booleans) and flagd-evaluator's core still parses. flagd's format refuses such a flag, so the record is written
// to the store directly.
var schemaInvalid = model.Flag{
	Key: "invalid", State: "ENABLED", DefaultVariant: "on", Source: "raw",
	Variants:  map[string]any{"on": true, "off": false},
	Targeting: []byte(`{"if": [{"==": [{"var": "user"}, "alice"]}, "on", "off"]}`),
	Metadata:  model.Metadata{"nested": map[string]any{"a": "b"}},
}

// createInMode creates the evaluator through its factory with the given settings, over a store that holds validFlags
// and schemaInvalid, and returns its answers for both flags.
func createInMode(t *testing.T, config map[string]any) (valid, invalid evaluator.Result, ev *Evaluator) {
	t.Helper()
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"src", "raw"})
	require.NoError(t, err)
	_, err = flagdformat.NewFormat(st, log).Accept(context.Background(), configformat.Input{Source: "src", Data: validFlags})
	require.NoError(t, err)
	require.NoError(t, st.Apply(store.ApplyRequest{Format: "flagd", Source: "raw", Flags: []model.Flag{schemaInvalid}}))
	created, err := Factory{}.Create(evaluator.Settings{Store: st, Logger: log, Config: config})
	require.NoError(t, err)
	ev = created.(*Evaluator)
	t.Cleanup(func() { require.NoError(t, ev.Close()) })
	eval := func(key string, ctx map[string]any) evaluator.Result {
		res, _, err := ev.Evaluate(context.Background(), evaluator.Request{FlagKey: key, Context: ctx}, nil)
		require.NoError(t, err)
		require.Len(t, res, 1)
		return res[0]
	}
	return eval("t", map[string]any{"email": "a@example.com"}), eval("invalid", map[string]any{"user": "alice"}), ev
}

// Without the setting the evaluator runs in permissive mode, as before the setting existed.
func TestValidationModeDefaultsToPermissive(t *testing.T) {
	valid, invalid, ev := createInMode(t, nil)
	require.Equal(t, fe.ValidationPermissive, ev.mode)
	require.Equal(t, true, valid.Value)
	require.Equal(t, true, invalid.Value)
	require.Empty(t, invalid.ErrorCode)
}

func TestValidationModeStrictRejectsWhatTheSchemaRejects(t *testing.T) {
	valid, invalid, ev := createInMode(t, map[string]any{ValidationModeKey: ValidationStrict})
	require.Equal(t, fe.ValidationStrict, ev.mode)
	require.Equal(t, true, valid.Value)
	require.Equal(t, model.ErrorReason, invalid.Reason)
	require.Equal(t, model.ParseErrorCode, invalid.ErrorCode)
}

func TestValidationModePermissivePreparesWhatTheSchemaRejects(t *testing.T) {
	valid, invalid, ev := createInMode(t, map[string]any{ValidationModeKey: ValidationPermissive})
	require.Equal(t, fe.ValidationPermissive, ev.mode)
	require.Equal(t, true, valid.Value)
	require.Equal(t, true, invalid.Value)
	require.Empty(t, invalid.ErrorCode)
}

func TestValidationModeOffPreparesWhatTheSchemaRejects(t *testing.T) {
	valid, invalid, ev := createInMode(t, map[string]any{ValidationModeKey: ValidationOff})
	require.Equal(t, fe.ValidationOff, ev.mode)
	require.Equal(t, true, valid.Value)
	require.Equal(t, true, invalid.Value)
	require.Empty(t, invalid.ErrorCode)
}

func TestInvalidValidationModeStopsStartup(t *testing.T) {
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"src"})
	require.NoError(t, err)
	for _, value := range []any{"Strict", "lenient", "", 1, true, nil} {
		_, err := Factory{}.Create(evaluator.Settings{Store: st, Logger: log, Config: map[string]any{ValidationModeKey: value}})
		require.ErrorContains(t, err, "the flagd-wasm evaluator's validationMode must be one of strict, permissive or off",
			"value %v", value)
	}
}
