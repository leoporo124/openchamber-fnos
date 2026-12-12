package main

import "sync"

// An event invalidates a snapshot. A slow reader only needs one pending wakeup:
// it always reads the latest state after receiving, never a queued copy.
type events struct {
	mu        sync.Mutex
	listeners map[chan struct{}]struct{}
}

func (e *events) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	e.mu.Lock()
	if e.listeners == nil {
		e.listeners = make(map[chan struct{}]struct{})
	}
	e.listeners[ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		delete(e.listeners, ch)
		e.mu.Unlock()
	}
}

func (e *events) active() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.listeners) != 0
}

func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (e *events) notify() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for ch := range e.listeners {
		wake(ch)
	}
}
