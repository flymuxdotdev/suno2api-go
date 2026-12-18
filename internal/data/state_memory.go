package data

import (
	"hash/maphash"
	"sync"
	"time"
)

// Keys are independent. Values are immutable copies, except for sets, which
// may only be accessed inside the shard's critical section.
type memoryState struct {
	clock  func() time.Time
	shards [64]stateShard
	seed   maphash.Seed
}

type stateShard struct {
	sync.Mutex
	items map[string]stateEntry
}

type stateEntry struct {
	value any
	until time.Time
}

func newMemoryState(clock func() time.Time) *memoryState {
	return &memoryState{clock: clock, seed: maphash.MakeSeed()}
}

func (m *memoryState) change(key string, fn func(*stateEntry, time.Time)) {
	s := &m.shards[maphash.String(m.seed, key)%uint64(len(m.shards))]
	s.Lock()
	defer s.Unlock()
	now := m.clock()
	e := s.items[key]
	if !e.until.IsZero() && !now.Before(e.until) {
		e = stateEntry{}
	}
	fn(&e, now)
	if e.value == nil {
		delete(s.items, key)
		return
	}
	if s.items == nil {
		s.items = make(map[string]stateEntry)
	}
	s.items[key] = e
}

func (m *memoryState) sweep() {
	for i := range m.shards {
		s := &m.shards[i]
		s.Lock()
		now := m.clock()
		n := 0
		for k, e := range s.items {
			if !e.until.IsZero() && !now.Before(e.until) {
				delete(s.items, k)
			}
			n++
			if n >= 256 {
				break
			}
		}
		s.Unlock()
	}
}

func (m *memoryState) start() func() {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				m.sweep()
			}
		}
	}()
	return func() { close(stop); <-done }
}

func (m *memoryState) put(k string, v any, ttl time.Duration) error {
	m.change(k, func(e *stateEntry, now time.Time) {
		*e = stateEntry{value: v}
		if ttl > 0 {
			e.until = now.Add(ttl)
		}
	})
	return nil
}

func (m *memoryState) del(k string) error { return m.put(k, nil, 0) }
func readState[T any](m *memoryState, k string, take bool) (v T, ok bool) {
	m.change(k, func(e *stateEntry, _ time.Time) {
		v, ok = e.value.(T)
		if take {
			e.value = nil
		}
	})
	return
}

func (m *memoryState) increment(k string, window time.Duration) (n int) {
	m.change(k, func(e *stateEntry, now time.Time) {
		n, _ = e.value.(int)
		if n == 0 {
			e.until = now.Add(window)
		}
		n++
		e.value = n
	})
	return
}

func (m *memoryState) lock(k, owner string, ttl time.Duration, refresh bool) (ok bool) {
	m.change(k, func(e *stateEntry, now time.Time) {
		if (!refresh && e.value == nil) || (refresh && e.value == owner) {
			ok = true
			*e = stateEntry{value: owner}
			if ttl > 0 {
				e.until = now.Add(ttl)
			}
		}
	})
	return
}

func (m *memoryState) unlock(k, owner string) error {
	m.change(k, func(e *stateEntry, _ time.Time) {
		if e.value == owner {
			e.value = nil
		}
	})
	return nil
}
