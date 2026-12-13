package runtime

import (
	"context"
	"fmt"
	msync "sync"
	"sync/atomic"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"golang.org/x/sync/errgroup"
)

// dispatcher hands the deliveries of the sync providers to the configuration formats. Each source has a queue and
// at most one worker, so the deliveries of a source stay in order while a slow or stuck format stalls only the
// sources that use it.
type dispatcher struct {
	r       *Runtime
	g       *errgroup.Group
	ctx     context.Context
	running *members
	queues  map[string]*sourceQueue
}

// sourceQueue is the pending work of one source. An item is a delivery, or a barrier marker.
type sourceQueue struct {
	mu      msync.Mutex
	items   []queued
	working bool
}

type queued struct {
	data    sync.DataSync
	barrier *barrierCount
}

// barrierCount counts the queues that have yet to reach a barrier marker.
type barrierCount struct{ left atomic.Int32 }

// deliver reads dataSync until ctx ends. It returns at once; the sources' workers are members of g.
func (r *Runtime) deliver(ctx context.Context, g *errgroup.Group, running *members, dataSync <-chan sync.DataSync) error {
	d := &dispatcher{r: r, g: g, ctx: ctx, running: running, queues: map[string]*sourceQueue{}}
	for {
		select {
		case data := <-dataSync:
			if data.Source == barrierSource {
				d.barrier()
				continue
			}
			d.enqueue(data.Source, queued{data: data})
		case <-ctx.Done():
			return nil
		}
	}
}

func (d *dispatcher) queue(source string) *sourceQueue {
	q, ok := d.queues[source]
	if !ok {
		q = &sourceQueue{}
		d.queues[source] = q
	}
	return q
}

func (d *dispatcher) enqueue(source string, item queued) {
	q := d.queue(source)
	q.mu.Lock()
	q.items = append(q.items, item)
	start := !q.working
	q.working = true
	q.mu.Unlock()
	if start {
		d.running.Go(d.g, fmt.Sprintf("flag configuration deliveries of %q", secret.SourceName(source)), func() error {
			d.work(q)
			return nil
		})
	}
}

// barrier passes the marker Reset put on the deliveries once every delivery queued before it has been handled.
func (d *dispatcher) barrier() {
	var busy []*sourceQueue
	for _, q := range d.queues {
		q.mu.Lock()
		if q.working {
			busy = append(busy, q)
		}
		q.mu.Unlock()
	}
	if len(busy) == 0 {
		d.r.passBarrier()
		return
	}
	count := &barrierCount{}
	count.left.Store(int32(len(busy)))
	for _, q := range busy {
		q.mu.Lock()
		if q.working {
			q.items = append(q.items, queued{barrier: count})
			q.mu.Unlock()
			continue
		}
		q.mu.Unlock()
		// it finished in the meantime
		if count.left.Add(-1) == 0 {
			d.r.passBarrier()
		}
	}
}

// work handles the items of q in order until it is empty or the runtime stops.
func (d *dispatcher) work(q *sourceQueue) {
	for {
		q.mu.Lock()
		if len(q.items) == 0 || d.ctx.Err() != nil {
			q.items, q.working = nil, false
			q.mu.Unlock()
			return
		}
		item := q.items[0]
		q.items = q.items[1:]
		q.mu.Unlock()
		if item.barrier != nil {
			if item.barrier.left.Add(-1) == 0 {
				d.r.passBarrier()
			}
			continue
		}
		d.r.updateAndEmit(item.data)
	}
}
