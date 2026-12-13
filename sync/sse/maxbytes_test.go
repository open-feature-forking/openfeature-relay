package sse

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// An upstream that never ends an event fails Run at the limit of the source, which the fetching sync provider runs
// again after a backoff, and signals nothing.
func TestAnEventWithoutEndFailsTheStreamAtTheLimitOfTheSource(t *testing.T) {
	line := "data: " + strings.Repeat("x", 1018) + "\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for r.Context().Err() == nil {
			if _, err := fmt.Fprint(w, line); err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(server.Close)

	trigger, err := Factory{}.CreateTrigger(sync.Settings{
		Source: sync.SourceConfig{URI: "https://flags.example.test", MaxBytes: 16 << 10},
		Logger: logger.NewLogger(nil, false),
		Config: map[string]any{"url": server.URL},
	})
	require.NoError(t, err)

	var c counter
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = trigger.Run(ctx, c.signal)

	require.ErrorIs(t, err, sync.ErrPayloadTooLarge)
	require.ErrorContains(t, err, "16384 bytes (maxBytes)")
	require.Zero(t, c.n.Load())
}
