package flagdwasm

import (
	"sync"

	fe "github.com/open-feature/flagd-evaluator/go"
)

// memo maps a flag's fingerprint to its prepared form. Fingerprints are content addresses (the format computes one
// from the flag as the store keeps it, key included), so an entry is never stale; retain drops the ones the store no
// longer lists. A prepared flag that put does not keep still has a compiled form in flagd-evaluator's instances, which
// its compile cache limit bounds.
type memo struct {
	mu     sync.RWMutex
	byFP   map[string]fe.PreparedFlag
	failed map[string]error // fingerprints flagd-evaluator rejected, with the reason
	gen    uint64           // retain calls so far, under mu
	forget func(...fe.PreparedFlag)
}

func newMemo(forget func(...fe.PreparedFlag)) *memo {
	return &memo{byFP: map[string]fe.PreparedFlag{}, failed: map[string]error{}, forget: forget}
}

func (m *memo) get(fp string) (fe.PreparedFlag, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.byFP[fp]
	return p, ok
}

// generation returns the number of retain calls so far. An evaluation reads it before it takes its store view.
func (m *memo) generation() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.gen
}

// put stores p under fp and returns the entry the memo holds: p, or the one a concurrent caller stored first. gen is
// the generation read before the store view fp comes from: when a retain has run since, that view may be older than
// the sweep, and fp may be a fingerprint the sweep already dropped, so p is returned without being kept.
func (m *memo) put(fp string, p fe.PreparedFlag, gen uint64) fe.PreparedFlag {
	m.mu.Lock()
	defer m.mu.Unlock()
	if held, ok := m.byFP[fp]; ok {
		return held
	}
	if m.gen != gen {
		return p
	}
	m.byFP[fp] = p
	return p
}

// failure returns the reason flagd-evaluator rejected the definition with fingerprint fp, if it did.
func (m *memo) failure(fp string) (error, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	err, ok := m.failed[fp]
	return err, ok
}

// putFailure records that flagd-evaluator rejected the definition with fingerprint fp, under the rule of put.
func (m *memo) putFailure(fp string, err error, gen uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen == gen {
		m.failed[fp] = err
	}
}

// len returns the number of prepared flags the memo holds.
func (m *memo) len() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.byFP)
}

// retain drops the entries whose fingerprint is not live and forgets their compiled forms, except a form that a
// kept entry shares: forgetting it would evict the compiled entry the kept one uses.
func (m *memo) retain(live map[string]struct{}) {
	m.mu.Lock()
	m.gen++
	for fp := range m.failed {
		if _, ok := live[fp]; !ok {
			delete(m.failed, fp)
		}
	}
	var dropped []fe.PreparedFlag
	for fp, p := range m.byFP {
		if _, ok := live[fp]; !ok {
			dropped = append(dropped, p)
			delete(m.byFP, fp)
		}
	}
	if len(dropped) == 0 {
		m.mu.Unlock()
		return
	}
	kept := make(map[string][]fe.PreparedFlag, len(dropped))
	for _, p := range dropped {
		kept[p.Key()] = nil
	}
	for _, p := range m.byFP {
		if _, ok := kept[p.Key()]; ok {
			kept[p.Key()] = append(kept[p.Key()], p)
		}
	}
	m.mu.Unlock()

	forget := dropped[:0]
	for _, p := range dropped {
		shared := false
		for _, k := range kept[p.Key()] {
			if p.Same(k) {
				shared = true
				break
			}
		}
		if !shared {
			forget = append(forget, p)
		}
	}
	if len(forget) > 0 {
		m.forget(forget...)
	}
}
