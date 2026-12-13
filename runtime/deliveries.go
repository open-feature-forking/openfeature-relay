package runtime

import (
	"context"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
)

// deliveryBuffer is the capacity of the channel of each sync provider. A format that does not return holds the
// deliveries of its own provider back, as the shared channel did for all of them, and no other provider.
const deliveryBuffer = 1

// deliver hands the deliveries of one sync provider to the configuration formats, in the order the provider made
// them, until ctx ends. Each provider has its own channel and goroutine, so a slow or stuck format stalls only the
// provider whose source uses it.
func (r *Runtime) deliver(ctx context.Context, deliveries <-chan sync.DataSync) error {
	for {
		select {
		case data := <-deliveries:
			if data.Source == barrierSource {
				r.passBarrier(data.Version)
				continue
			}
			r.updateAndEmit(data)
		case <-ctx.Done():
			return nil
		}
	}
}
