package ofoperator

import (
	"context"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature/open-feature-operator/api/core/v1beta1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
)

// fetchedSync is a Sync whose fetch is served from the informer cache; fetched is closed at the first fetch.
func fetchedSync(t *testing.T) (*Sync, <-chan struct{}) {
	t.Helper()
	cfg := toUnstructured(t, v1beta1.FeatureFlag{
		TypeMeta:   Metadata,
		ObjectMeta: v1.ObjectMeta{Namespace: "ns", Name: "ff", ResourceVersion: "v1"},
	})
	fetched := make(chan struct{})
	var once bool
	k := &Sync{
		URI:    "ns/ff",
		logger: logger.NewLogger(nil, false),
		informer: &MockInformer{fakeStore: cache.FakeCustomStore{
			GetByKeyFunc: func(string) (interface{}, bool, error) {
				if !once {
					once = true
					close(fetched)
				}
				return cfg, true, nil
			},
		}},
	}
	return k, fetched
}

// returnsAfterCancel ends ctx once the fetch was served, while the delivery waits for a reader that is gone, as the
// runtime's is once flagd shuts down, and fails the test unless run returns (#360).
func returnsAfterCancel(t *testing.T, fetched <-chan struct{}, run func(ctx context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	select {
	case <-fetched:
	case <-time.After(5 * time.Second):
		t.Fatal("the fetch was never served")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the delivery blocked after the context ended")
	}
}

func TestSyncReturnsWhenShutdownInterruptsTheFirstDelivery(t *testing.T) {
	k, fetched := fetchedSync(t)
	returnsAfterCancel(t, fetched, func(ctx context.Context) {
		_ = k.Sync(ctx, make(chan sync.DataSync))
	})
}

func TestReSyncReturnsWhenShutdownInterruptsTheDelivery(t *testing.T) {
	k, fetched := fetchedSync(t)
	returnsAfterCancel(t, fetched, func(ctx context.Context) {
		_ = k.ReSync(ctx, make(chan sync.DataSync))
	})
}

func TestWatcherReturnsWhenShutdownInterruptsADelivery(t *testing.T) {
	for name, event := range map[string]DefaultEventType{"create": DefaultEventTypeCreate, "modify": DefaultEventTypeModify} {
		t.Run(name, func(t *testing.T) {
			k, fetched := fetchedSync(t)
			notifies := make(chan INotify, 1)
			notifies <- &Notifier{Event: Event[DefaultEventType]{EventType: event}}
			returnsAfterCancel(t, fetched, func(ctx context.Context) {
				k.watcher(ctx, notifies, make(chan sync.DataSync))
			})
		})
	}
}
