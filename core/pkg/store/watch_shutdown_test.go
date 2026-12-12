package store

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// watchParkedOnSend reports whether a Watch goroutine waits to hand over a result, outside its wait for a change.
func watchParkedOnSend() bool {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, "(*Store).Watch.func1") && !strings.Contains(g, "WatchCtx") &&
			(strings.Contains(g, "[chan send") || strings.Contains(g, "[select")) {
			return true
		}
	}
	return false
}

// A reader that leaves while Watch holds a result for it, as a SyncFlags stream whose client disconnects while its
// Send is blocked, must not keep the Watch goroutine, and the memdb snapshot it holds, alive (#360).
func TestWatchEndsWhenItsReaderLeavesDuringASend(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	s, err := NewStore(logger.NewLogger(zap.New(core), false), []string{"a"})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// the first result fills the buffer; the reader never takes it
	watcher := make(chan FlagQueryResult, 1)
	s.Watch(ctx, nil, watcher)
	require.Eventually(t, func() bool { return len(watcher) == 1 }, 5*time.Second, time.Millisecond)

	s.Update("a", []model.Flag{{
		Key: "x", Source: "a", State: "ENABLED", DefaultVariant: "on", Variants: map[string]any{"on": true},
	}}, model.Metadata{}, false)
	require.Eventually(t, watchParkedOnSend, 5*time.Second, time.Millisecond,
		"the Watch goroutine waits to hand over the changed flags")

	cancel()
	require.Eventually(t, func() bool {
		return logs.FilterMessage("context cancellation while watching flags").Len() > 0
	}, 5*time.Second, time.Millisecond, "the Watch goroutine ends once its context ends")

	_, ok := <-watcher
	require.True(t, ok, "the result the reader left behind")
	_, ok = <-watcher
	require.False(t, ok, "the watcher is closed, not handed the change after its reader left")
}
