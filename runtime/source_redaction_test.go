package runtime

import (
	"strings"
	"testing"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// TestSourceCredentialsStayOutOfSpansAndLogs delivers flags from a source whose URI holds a password and a token:
// the runtime keys the source on the URI as it is, and shows it everywhere else without them.
func TestSourceCredentialsStayOutOfSpansAndLogs(t *testing.T) {
	const source = "https://user:pa55word@flags.example/f.json?token=tok3n&X-Amz-Signature=s1gnature"
	log, logs := observedLogger()
	flagStore, err := store.NewStore(log, []string{source})
	require.NoError(t, err)
	runtime := Runtime{
		DefaultFormat:   flagdformat.NewFormat(flagStore, log),
		Logger:          log,
		Bus:             events.NewBus(),
		Telemetry:       spanRecorder,
		sourceReadiness: map[string]bool{source: false},
	}
	spanRecorder.Reset()

	runtime.updateAndEmit(coresync.DataSync{FlagData: `{"flags":{}}`, Source: source})
	runtime.updateAndEmit(coresync.DataSync{FlagData: `{"flags": {"a": {"state": "ENABLED", "variants": {}, "defaultVariant": "on"}}`, Source: source})

	require.True(t, runtime.sourceReadiness[source], "the source is still keyed on its URI as configured")
	shown := renderSpans(spanRecorder.Ended())
	require.Contains(t, shown, "feature_flag.source=https://flags.example/f.json}")
	for _, entry := range logs.All() {
		shown += "\n" + entry.Message
		for _, field := range entry.Context {
			shown += " " + field.String
		}
	}
	require.Contains(t, shown, "https://flags.example/f.json", "the source is still named")
	for _, value := range []string{"pa55word", "tok3n", "s1gnature"} {
		require.False(t, strings.Contains(shown, value), "%q reached a span or a log line:\n%s", value, shown)
	}
}
