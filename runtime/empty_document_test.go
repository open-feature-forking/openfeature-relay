//go:build unix

package runtime

import (
	"context"
	"testing"

	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// TestEmptyDocumentsThroughTheRuntime pins what flagd's configuration format does with the documents an empty
// source can deliver, where the store is observed: only a document with an empty "flags" object removes flags.
// "{}" (what a deleted or empty file delivers) and "null" are rejected and the flags stay.
func TestEmptyDocumentsThroughTheRuntime(t *testing.T) {
	flagKeys := func(rt *Runtime) []string {
		flags, _, err := rt.store.GetAll(context.Background(), nil)
		require.NoError(t, err)
		keys := make([]string, 0, len(flags))
		for _, f := range flags {
			keys = append(keys, f.Key)
		}
		return keys
	}
	for _, tc := range []struct {
		name, document string
		removes        bool
	}{
		{"an empty object", `{}`, false},
		{"null", `null`, false},
		{"an empty flags object", `{"flags":{}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt, _, source, _ := acceptRuntime(t)
			rt.updateAndEmit(coresync.DataSync{Source: source, FlagData: changeFlags})
			require.Equal(t, []string{"a"}, flagKeys(rt))

			rt.updateAndEmit(coresync.DataSync{Source: source, FlagData: tc.document})
			if tc.removes {
				require.Empty(t, flagKeys(rt))
			} else {
				require.Equal(t, []string{"a"}, flagKeys(rt), "the document is rejected and the flags stay")
			}
		})
		t.Run(tc.name+" on the first load", func(t *testing.T) {
			rt, _, source, _ := acceptRuntime(t)
			rt.updateAndEmit(coresync.DataSync{Source: source, FlagData: tc.document})
			require.Equal(t, tc.removes, rt.sourceReadiness[source], "only an accepted delivery makes the source count towards readiness")
		})
	}

	t.Run("a source that delivers nothing leaves the runtime not ready", func(t *testing.T) {
		rt, _, _, _ := acceptRuntime(t)
		require.False(t, rt.isReady())
	})
}
