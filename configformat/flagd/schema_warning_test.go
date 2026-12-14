package flagd

import (
	"context"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// nonConforming is accepted, but breaks the schema: a flag without state.
const nonConforming = `{"flags":{"f":{"defaultVariant":"on","variants":{"on":true,"off":false}}}}`

func schemaWarnings(level zapcore.Level, inputs ...configformat.Input) int {
	core, logs := observer.New(level)
	v := NewValidator(logger.NewLogger(zap.New(core), false))
	for _, in := range inputs {
		if _, err := v.Validate(in); err != nil {
			panic(err)
		}
	}
	return logs.FilterMessageSnippet("does not conform to the schema").Len()
}

// #431: under --debug, a source that delivers the same document again (a recycled stream, a poll) logs the schema
// warning only when the document changed since its last delivery. Without --debug every delivery logs it, as released
// flagd does.
func TestSchemaWarningOncePerChangedDocumentUnderDebug(t *testing.T) {
	a := configformat.Input{Source: "a", Data: nonConforming}
	changed := configformat.Input{Source: "a", Data: `{"flags":{"g":{"defaultVariant":"on","variants":{"on":true}}}}`}
	conforming := configformat.Input{Source: "a", Data: `{"flags":{"f":{` + flagBody + `}}}`}
	b := configformat.Input{Source: "b", Data: nonConforming}
	selected := configformat.Input{Source: "a", Selector: "flagSetId=x", Data: nonConforming}

	tests := map[string]struct {
		inputs      []configformat.Input
		debug, info int
	}{
		"one delivery":                                 {[]configformat.Input{a}, 1, 1},
		"the same document again":                      {[]configformat.Input{a, a, a}, 1, 3},
		"a changed document":                           {[]configformat.Input{a, changed, changed}, 2, 3},
		"the document back after another":              {[]configformat.Input{a, conforming, a}, 2, 2},
		"the same document from another source":        {[]configformat.Input{a, b, a, b}, 2, 4},
		"the same document under another selector":     {[]configformat.Input{a, selected, selected}, 2, 3},
		"a conforming document logs no warning at all": {[]configformat.Input{conforming, conforming}, 0, 0},
		// with the parts joined by a separator, "a\x00b" without a selector and "a" with the selector "b\x00" would meet
		"a source and selector that join to the same text": {[]configformat.Input{
			{Source: "a\x00b", Data: nonConforming}, {Source: "a", Selector: "b\x00", Data: nonConforming},
		}, 2, 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tt.debug, schemaWarnings(zapcore.DebugLevel, tt.inputs...), "--debug")
			require.Equal(t, tt.info, schemaWarnings(zapcore.InfoLevel, tt.inputs...), "without --debug")
		})
	}
}

// #431: Reset empties the store and has every source deliver again, as at the start; under --debug the reload of an
// unchanged document logs the schema warning again, as the start did.
func TestSchemaWarningAgainAfterTheStoreIsCleared(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	log := logger.NewLogger(zap.New(core), false)
	st, err := store.NewStore(log, []string{"a"})
	require.NoError(t, err)
	format := NewFormat(st, log)
	in := configformat.Input{Source: "a", Data: nonConforming}
	accept := func() {
		_, err := format.Accept(context.Background(), in)
		require.NoError(t, err)
	}
	warnings := func() int { return logs.FilterMessageSnippet("does not conform to the schema").Len() }

	accept()
	accept()
	require.Equal(t, 1, warnings(), "an unchanged redelivery logs no new warning")
	st.Clear()
	accept()
	require.Equal(t, 2, warnings(), "the delivery after a clear logs it again")
	accept()
	require.Equal(t, 2, warnings(), "and the redelivery after it does not")
}
