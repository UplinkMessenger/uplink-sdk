package uplink

import (
	"context"
	"sync"
)

// emitter is a listener list. Listeners are called in turn on the goroutine that emits, so they must not block.
type emitter[T any] struct {
	mu   sync.Mutex
	next int
	fns  map[int]func(T)
}

func (e *emitter[T]) on(fn func(T)) func() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fns == nil {
		e.fns = map[int]func(T){}
	}
	id := e.next
	e.next++
	e.fns[id] = fn
	return func() {
		e.mu.Lock()
		delete(e.fns, id)
		e.mu.Unlock()
	}
}

func (e *emitter[T]) emit(v T) {
	e.mu.Lock()
	fns := make([]func(T), 0, len(e.fns))
	for i := 0; i < e.next; i++ {
		if fn, ok := e.fns[i]; ok {
			fns = append(fns, fn)
		}
	}
	e.mu.Unlock()
	for _, fn := range fns {
		fn(v)
	}
}

// expect starts listening for the first value pick takes, and answers the function that waits for it (or ctx's
// error). Listening starts at once, so whatever is asked after expect is called can't be missed.
func expect[T, R any](e *emitter[T], pick func(T) (R, bool, error)) func(ctx context.Context) (R, error) {
	type result struct {
		r   R
		err error
	}
	ch := make(chan result, 1)
	var once sync.Once
	off := e.on(func(v T) {
		r, ok, err := pick(v)
		if ok || err != nil {
			once.Do(func() { ch <- result{r, err} })
		}
	})
	return func(ctx context.Context) (R, error) {
		defer off()
		select {
		case res := <-ch:
			return res.r, res.err
		case <-ctx.Done():
			var zero R
			return zero, ctx.Err()
		}
	}
}
